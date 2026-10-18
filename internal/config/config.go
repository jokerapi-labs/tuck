// Package config holds Tuck's paths and host configuration.
//
// Everything lives under TUCK_HOME (default ~/.tuck):
//
//	bin/        symlinks to installed executables (put this on PATH)
//	store/      one directory per installed package version
//	cache/      downloaded artifacts, keyed by checksum
//	state.json  what is installed
//	config.json hosts and defaults (never contains secrets)
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/spec"
)

// Host describes a Git host Tuck can install from.
type Host struct {
	Type     string `json:"type"` // github | gitlab
	URL      string `json:"url"`
	Insecure bool   `json:"insecure,omitempty"` // allow http:// for a trusted internal host
}

// Config is the on-disk configuration. No secrets: credentials live in the
// OS keychain or environment, referenced by host URL.
type Config struct {
	Version     int             `json:"version"`
	DefaultHost string          `json:"defaultHost,omitempty"`
	Hosts       map[string]Host `json:"hosts,omitempty"` // user aliases only
}

// Paths are the resolved locations under TUCK_HOME.
type Paths struct {
	Home, Bin, Store, Cache, State, Config, Lock string
}

// ResolvePaths computes paths from the environment.
func ResolvePaths() (Paths, error) {
	home := os.Getenv("TUCK_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return Paths{}, fmt.Errorf("cannot determine home directory (set TUCK_HOME): %w", err)
		}
		home = filepath.Join(h, ".tuck")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return Paths{}, err
	}
	return Paths{
		Home:   home,
		Bin:    filepath.Join(home, "bin"),
		Store:  filepath.Join(home, "store"),
		Cache:  filepath.Join(home, "cache"),
		State:  filepath.Join(home, "state.json"),
		Config: configPath(home),
		Lock:   filepath.Join(home, "state.lock"),
	}, nil
}

func configPath(home string) string {
	if p := os.Getenv("TUCK_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(home, "config.json")
}

// EnsureDirs creates the directory layout.
func (p Paths) EnsureDirs() error {
	for _, d := range []string{p.Home, p.Bin, p.Store, p.Cache} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Builtin hosts, always available under their prefixes.
var builtin = map[string]Host{
	"gh": {Type: "github", URL: "https://github.com"},
	"gl": {Type: "gitlab", URL: "https://gitlab.com"},
}

var aliasRe = regexp.MustCompile(`^[a-z][a-z0-9-]+$`)

// Load reads config.json; a missing file yields defaults.
func Load(p Paths) (*Config, error) {
	c := &Config{Version: 1, Hosts: map[string]Host{}}
	b, err := os.ReadFile(p.Config)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON: %w", p.Config, err)
	}
	if c.Hosts == nil {
		c.Hosts = map[string]Host{}
	}
	return c, nil
}

// Save writes config.json atomically with private permissions.
func (c *Config) Save(p Paths) error {
	if err := os.MkdirAll(filepath.Dir(p.Config), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(p.Config, append(b, '\n'), 0o600)
}

// WriteFileAtomic writes via a temp file in the same directory and renames.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, mode); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

// Default returns the default host prefix.
func (c *Config) Default() string {
	if c.DefaultHost != "" {
		return c.DefaultHost
	}
	return "gh"
}

// Lookup returns the host for a prefix (builtin or alias).
func (c *Config) Lookup(prefix string) (Host, bool) {
	if h, ok := builtin[prefix]; ok {
		return h, true
	}
	h, ok := c.Hosts[prefix]
	return h, ok
}

// Aliases lists builtin and user hosts sorted by name; builtin marks builtins.
func (c *Config) Aliases() []struct {
	Name    string
	Host    Host
	Builtin bool
} {
	var out []struct {
		Name    string
		Host    Host
		Builtin bool
	}
	for n, h := range builtin {
		out = append(out, struct {
			Name    string
			Host    Host
			Builtin bool
		}{n, h, true})
	}
	for n, h := range c.Hosts {
		out = append(out, struct {
			Name    string
			Host    Host
			Builtin bool
		}{n, h, false})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FindByURL returns the configured host (alias or builtin) whose URL matches
// the given web host, so that direct URLs reuse credentials and type.
func (c *Config) FindByURL(hostname string) (Host, bool) {
	hostname = strings.ToLower(hostname)
	for _, a := range c.Aliases() {
		u, err := url.Parse(a.Host.URL)
		if err == nil && strings.ToLower(u.Host) == hostname {
			return a.Host, true
		}
	}
	return Host{}, false
}

// AddHost validates and records a user alias.
func (c *Config) AddHost(alias string, h Host) error {
	if !aliasRe.MatchString(alias) {
		return fmt.Errorf("invalid alias %q: use lowercase letters, digits and '-', starting with a letter, at least 2 characters", alias)
	}
	if spec.IsReservedAlias(alias) {
		return fmt.Errorf("%q is reserved and cannot be used as an alias", alias)
	}
	if h.Type != "github" && h.Type != "gitlab" {
		return fmt.Errorf("unsupported host type %q (supported: github, gitlab)", h.Type)
	}
	u, err := url.Parse(h.URL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("invalid host URL %q", h.URL)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("host URL must not contain credentials, a query, or a fragment")
	}
	if u.Scheme == "http" && !h.Insecure {
		return fmt.Errorf("refusing http:// host %q; use https, or pass --insecure to trust this internal host explicitly", h.URL)
	}
	h.URL = strings.TrimRight(h.URL, "/")
	if c.Hosts == nil {
		c.Hosts = map[string]Host{}
	}
	c.Hosts[alias] = h
	return nil
}

// RemoveHost deletes a user alias.
func (c *Config) RemoveHost(alias string) error {
	if _, ok := builtin[alias]; ok {
		return fmt.Errorf("%q is a builtin host and cannot be removed", alias)
	}
	if _, ok := c.Hosts[alias]; !ok {
		return fmt.Errorf("no such host alias %q", alias)
	}
	delete(c.Hosts, alias)
	return nil
}
