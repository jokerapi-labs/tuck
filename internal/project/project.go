// Package project reads tuck.toml (the tools a project wants) and reads and
// writes tuck.lock (exactly what was resolved, per platform).
package project

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/BurntSushi/toml"

	"github.com/jokerapi-labs/tuck/internal/config"
)

// File names.
const (
	ConfigName = "tuck.toml"
	LockName   = "tuck.lock"
)

// DefaultPlatforms are locked unless tuck.toml says otherwise.
var DefaultPlatforms = []string{"darwin-arm64", "darwin-x64", "linux-x64", "linux-arm64", "windows-x64"}

// File is tuck.toml.
type File struct {
	// DefaultHost is the host bare owner/repo specs resolve to in this
	// project (a builtin or a [hosts] alias). Default: gh. The user's own
	// default host never applies to a project, so it resolves the same way on
	// every machine.
	DefaultHost string `toml:"defaultHost,omitempty"`
	// Hosts declares the hosts this project uses beyond the builtins.
	Hosts map[string]HostDef `toml:"hosts,omitempty"`
	// Tools maps a package spec (no @ref) to a version: "latest" or a tag.
	Tools     map[string]string `toml:"tools"`
	Platforms []string          `toml:"platforms,omitempty"`
	Dir       string            `toml:"-"` // directory containing the file
}

// HostDef is a host declared by a project. It deliberately has no fields for
// insecure transport or token variables: only a user's own config may set
// those.
type HostDef struct {
	Type string `toml:"type"`
	URL  string `toml:"url"`
}

// ConfigHosts converts the project hosts for config.ProjectScope.
func (f *File) ConfigHosts() map[string]config.Host {
	out := map[string]config.Host{}
	for a, h := range f.Hosts {
		out[a] = config.Host{Type: h.Type, URL: h.URL}
	}
	return out
}

// Find searches dir and its parents for tuck.toml.
func Find(dir string) (string, error) {
	d, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		p := filepath.Join(d, ConfigName)
		switch _, err := os.Stat(p); {
		case err == nil:
			return p, nil
		case !errors.Is(err, os.ErrNotExist):
			// Never skip past a project file we cannot read to a parent one.
			return "", fmt.Errorf("cannot read %s: %w", p, err)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("%w in %s or any parent directory; create one with `tuck add` or by hand", ErrNoProject, dir)
		}
		d = parent
	}
}

// ErrNoProject means no tuck.toml was found.
var ErrNoProject = errors.New("no " + ConfigName + " found")

// Load reads tuck.toml at path.
func Load(path string) (*File, error) {
	var f File
	md, err := toml.DecodeFile(path, &f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return nil, fmt.Errorf("%s: unknown field %q", path, u[0].String())
	}
	f.Dir = filepath.Dir(path)
	if len(f.Platforms) == 0 {
		f.Platforms = DefaultPlatforms
	}
	if len(f.Tools) == 0 {
		return nil, fmt.Errorf("%s lists no tools; add a [tools] table, e.g.\n  [tools]\n  \"sharkdp/bat\" = \"latest\"", path)
	}
	return &f, nil
}

// Save writes tuck.toml (used by `tuck add`).
func (f *File) Save(path string) error {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(struct {
		DefaultHost string             `toml:"defaultHost,omitempty"`
		Platforms   []string           `toml:"platforms,omitempty"`
		Hosts       map[string]HostDef `toml:"hosts,omitempty"`
		Tools       map[string]string  `toml:"tools"`
	}{DefaultHost: f.DefaultHost, Platforms: onlyIfCustom(f.Platforms), Hosts: f.Hosts, Tools: f.Tools}); err != nil {
		return err
	}
	return config.WriteFileAtomic(path, buf.Bytes(), 0o644)
}

func onlyIfCustom(p []string) []string {
	if len(p) == len(DefaultPlatforms) {
		same := true
		for i := range p {
			if p[i] != DefaultPlatforms[i] {
				same = false
			}
		}
		if same {
			return nil
		}
	}
	return p
}

// ToolNames returns the tool specs sorted.
func (f *File) ToolNames() []string {
	var n []string
	for k := range f.Tools {
		n = append(n, k)
	}
	sort.Strings(n)
	return n
}

// PlatformLock is one platform's pinned artifact.
type PlatformLock struct {
	Asset    string `json:"asset"`
	URL      string `json:"url,omitempty"`
	Checksum string `json:"checksum"`
	Trust    int    `json:"trust"`
	Size     int64  `json:"size,omitempty"`
}

// ToolLock is one resolved tool.
type ToolLock struct {
	Spec string `json:"spec"` // as written in tuck.toml
	Ref  string `json:"ref"`  // requested version
	// Host, Type and Path say exactly where the tool comes from, so sync never
	// depends on how aliases are configured on the machine running it.
	Host      string                  `json:"host"`
	Type      string                  `json:"type"`
	Path      string                  `json:"path"`
	Tag       string                  `json:"tag"`
	Commit    string                  `json:"commit"`
	RepoID    string                  `json:"repoId,omitempty"`
	Bins      []string                `json:"bins,omitempty"`
	Platforms map[string]PlatformLock `json:"platforms"`
}

// Lock is tuck.lock.
type Lock struct {
	LockVersion int                 `json:"lockVersion"`
	Tools       map[string]ToolLock `json:"tools"` // keyed by canonical identity
}

// NewLock returns an empty lock.
func NewLock() *Lock { return &Lock{LockVersion: 1, Tools: map[string]ToolLock{}} }

// LoadLock reads tuck.lock; os.ErrNotExist is returned (wrapped) if missing.
func LoadLock(path string) (*Lock, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l Lock
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", path, err)
	}
	if l.LockVersion != 1 {
		return nil, fmt.Errorf("%s has lockVersion %d; this tuck understands 1", path, l.LockVersion)
	}
	if l.Tools == nil {
		l.Tools = map[string]ToolLock{}
	}
	return &l, nil
}

// Save writes the lock deterministically (sorted keys via encoding/json).
func (l *Lock) Save(path string) error {
	b, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(path, append(b, '\n'), 0o644)
}

// IsMissing reports whether err means the lockfile does not exist.
func IsMissing(err error) bool { return errors.Is(err, os.ErrNotExist) }
