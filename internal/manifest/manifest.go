// Package manifest loads and validates tuck.json (manifest v1).
//
// The manifest describes how to find and verify a package's artifacts. It never
// contains per-release hashes (a manifest committed at tag time cannot contain
// the hash of artifacts built after the tag) and never contains scripts.
package manifest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/version"
)

// FileName is the manifest's name at the repository root.
const FileName = "tuck.json"

// MaxSize bounds how much manifest we will read.
const MaxSize = 256 << 10

// Manifest is manifest v1.
type Manifest struct {
	Schema          string            `json:"$schema,omitempty"`
	ManifestVersion int               `json:"manifestVersion"`
	Name            string            `json:"name,omitempty"`
	Description     string            `json:"description,omitempty"`
	License         string            `json:"license,omitempty"`
	Homepage        string            `json:"homepage,omitempty"`
	Bin             []string          `json:"bin,omitempty"`
	Assets          map[string]string `json:"assets,omitempty"`
	Checksums       string            `json:"checksums,omitempty"`
	Provenance      *Provenance       `json:"provenance,omitempty"`
	Tags            []string          `json:"tags,omitempty"`
	MinTuck         string            `json:"minTuck,omitempty"`
	Notes           string            `json:"postInstallMessage,omitempty"` // displayed, never executed
}

// Provenance declares expected attestation type (not verified yet; reported as a warning).
type Provenance struct {
	Type string `json:"type"`
}

var (
	nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	tplRe  = regexp.MustCompile(`\{[a-z]+\}`)
)

var knownTemplateVars = map[string]bool{"{version}": true, "{tag}": true}

// Parse decodes and validates a manifest. Unknown fields are rejected so typos
// ("checksum" for "checksums") are caught by `tuck validate`.
func Parse(data []byte) (*Manifest, error) {
	if len(data) > MaxSize {
		return nil, fmt.Errorf("%s is larger than %d KiB", FileName, MaxSize>>10)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("invalid %s: %w", FileName, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate returns every problem it finds, joined.
func (m *Manifest) Validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }

	if m.ManifestVersion != 1 {
		add("manifestVersion must be 1 (got %d)", m.ManifestVersion)
	}
	if m.Name != "" && !nameRe.MatchString(m.Name) {
		add("name %q must be lowercase letters, digits, '.', '_' or '-'", m.Name)
	}
	for _, b := range m.Bin {
		if err := safeRel(b); err != nil {
			add("bin %q: %v", b, err)
		}
	}
	keys := make([]string, 0, len(m.Assets))
	for k := range m.Assets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := platform.Parse(k); !ok {
			add("assets: unknown platform %q (use e.g. darwin-arm64, linux-x64, windows-x64)", k)
		}
		if err := checkTemplate(m.Assets[k]); err != nil {
			add("assets[%s]: %v", k, err)
		}
	}
	if m.Checksums != "" {
		if err := checkTemplate(m.Checksums); err != nil {
			add("checksums: %v", err)
		}
	}
	if m.Provenance != nil && m.Provenance.Type != "github-attestation" && m.Provenance.Type != "sigstore" {
		add("provenance.type %q is not supported (github-attestation, sigstore)", m.Provenance.Type)
	}
	if m.MinTuck != "" && !version.Parse(m.MinTuck).Valid {
		add("minTuck %q is not a version", m.MinTuck)
	}
	return errors.Join(errs...)
}

func safeRel(p string) error {
	if p == "" {
		return errors.New("empty path")
	}
	p = strings.ReplaceAll(p, "\\", "/")
	if strings.HasPrefix(p, "/") {
		return errors.New("must be relative")
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "." || part == "" {
			return errors.New("must not contain '.', '..' or empty segments")
		}
	}
	return nil
}

func checkTemplate(t string) error {
	if t == "" {
		return errors.New("empty")
	}
	if strings.ContainsAny(t, "/\\") {
		return errors.New("must be a file name, not a path")
	}
	for _, v := range tplRe.FindAllString(t, -1) {
		if !knownTemplateVars[v] {
			return fmt.Errorf("unknown template variable %s (known: {version}, {tag})", v)
		}
	}
	return nil
}

// Expand substitutes template variables for a release tag.
func Expand(t, tag string) string {
	return strings.NewReplacer("{version}", version.Strip(tag), "{tag}", tag).Replace(t)
}

// AssetFor returns the asset name template for a platform.
func (m *Manifest) AssetFor(p platform.Platform) (string, bool) {
	for k, t := range m.Assets {
		if q, ok := platform.Parse(k); ok && q == p {
			return t, true
		}
	}
	return "", false
}
