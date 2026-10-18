// Package state records what Tuck has installed.
package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/jokerapi-labs/tuck/internal/config"
)

// Trust tier of an install; see RFC-002.
const (
	T0 = 0 // no integrity source beyond TLS
	T1 = 1 // checksum file from the same release
	T2 = 2 // checksum declared by a tuck.json manifest
	T3 = 3 // verified provenance attestation
)

// Install is one installed version of a package.
type Install struct {
	Tag       string    `json:"tag"`
	Commit    string    `json:"commit"`
	Asset     string    `json:"asset"`
	AssetURL  string    `json:"assetUrl"`
	Checksum  string    `json:"checksum,omitempty"` // "sha256:<hex>" of the downloaded asset
	Trust     int       `json:"trust"`
	StoreDir  string    `json:"storeDir"` // relative to the store root
	Bins      []Bin     `json:"bins"`
	Installed time.Time `json:"installed"`
}

// Bin is one executable exposed on PATH.
type Bin struct {
	Name string `json:"name"` // link name in bin/
	Path string `json:"path"` // path inside StoreDir
	// SHA256 of the executable as installed, so `tuck audit` can detect
	// later modification.
	SHA256 string `json:"sha256,omitempty"`
}

// Package is an installed package and its history.
type Package struct {
	Key     string `json:"key"`             // canonical identity, e.g. github.com/sharkdp/bat
	Spec    string `json:"spec"`            // how the user refers to it, e.g. gh:sharkdp/bat
	Alias   string `json:"alias,omitempty"` // host alias used for credentials; empty for one-off hosts
	HostURL string `json:"hostUrl"`         // web base URL
	Type    string `json:"type"`            // provider type
	Path    string `json:"path"`            // owner/repo
	RepoID  string `json:"repoId,omitempty"`
	Pinned  string `json:"pinned,omitempty"` // tag the user pinned to
	// Options remembered so upgrades behave like the original install.
	AssetGlob string    `json:"assetGlob,omitempty"`
	WantBins  []string  `json:"wantBins,omitempty"`
	Current   Install   `json:"current"`
	History   []Install `json:"history,omitempty"` // previous versions still in the store, newest first
}

// State is the whole file.
type State struct {
	Version  int                `json:"version"`
	Packages map[string]Package `json:"packages"`
}

// Key builds the canonical identity key. GitHub paths are case-insensitive.
func Key(hostURL, providerType, path string) string {
	h := strings.ToLower(strings.TrimPrefix(strings.TrimPrefix(hostURL, "https://"), "http://"))
	h = strings.TrimRight(h, "/")
	if providerType == "github" {
		path = strings.ToLower(path)
	}
	return h + "/" + path
}

// Load reads state.json; missing means empty.
func Load(p config.Paths) (*State, error) {
	s := &State{Version: 1, Packages: map[string]Package{}}
	b, err := os.ReadFile(p.State)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s is corrupt (%v); back it up and run `tuck doctor`", p.State, err)
	}
	if s.Version > 1 {
		return nil, fmt.Errorf("state file version %d is newer than this tuck; upgrade tuck", s.Version)
	}
	if s.Packages == nil {
		s.Packages = map[string]Package{}
	}
	return s, nil
}

// Save writes the state atomically.
func (s *State) Save(p config.Paths) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(p.State, append(b, '\n'), 0o644)
}

// Sorted returns packages ordered by key.
func (s *State) Sorted() []Package {
	out := make([]Package, 0, len(s.Packages))
	for _, p := range s.Packages {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// BinOwner returns the package that owns the bin link name, if any.
func (s *State) BinOwner(name string) (Package, bool) {
	for _, p := range s.Packages {
		for _, b := range p.Current.Bins {
			if b.Name == name {
				return p, true
			}
		}
	}
	return Package{}, false
}

// Find resolves a user-supplied name to an installed package. It accepts the
// key, "owner/repo", the spec, or a unique binary/repo name.
func (s *State) Find(q string) (Package, error) {
	q = strings.TrimSpace(q)
	ql := strings.ToLower(q)
	var hits []Package
	for _, p := range s.Packages {
		repo := p.Path[strings.LastIndex(p.Path, "/")+1:]
		switch {
		case strings.EqualFold(p.Key, q), strings.EqualFold(p.Spec, q), strings.EqualFold(p.Path, q):
			return p, nil
		case strings.ToLower(repo) == ql:
			hits = append(hits, p)
		default:
			for _, b := range p.Current.Bins {
				if strings.ToLower(b.Name) == ql {
					hits = append(hits, p)
					break
				}
			}
		}
	}
	switch len(hits) {
	case 0:
		return Package{}, fmt.Errorf("%q is not installed", q)
	case 1:
		return hits[0], nil
	}
	var names []string
	for _, h := range hits {
		names = append(names, h.Spec)
	}
	sort.Strings(names)
	return Package{}, fmt.Errorf("%q is ambiguous; use one of: %s", q, strings.Join(names, ", "))
}

// Lock serializes state-changing commands across processes. It is an OS
// advisory lock (flock, or LockFileEx on Windows) on a file that is never
// deleted, so the kernel releases it when its holder exits or crashes and
// there are no stale locks to break.
type Lock struct{ f *os.File }

// Acquire takes the lock, waiting up to timeout for another process.
func Acquire(p config.Paths, timeout time.Duration) (*Lock, error) {
	f, err := os.OpenFile(p.Lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("locking %s: %w", p.Lock, err)
		}
		if ok {
			return &Lock{f: f}, nil
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, errors.New("another tuck process is changing installs; try again when it finishes")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// Release frees the lock.
func (l *Lock) Release() {
	_ = unlock(l.f)
	_ = l.f.Close()
}

// Busy reports whether another process holds the lock right now.
func Busy(p config.Paths) bool {
	f, err := os.OpenFile(p.Lock, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	ok, err := tryLock(f)
	if ok {
		_ = unlock(f)
	}
	return err == nil && !ok
}
