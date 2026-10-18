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
	"strings"

	"github.com/jokerapi-labs/tuck/internal/spec"
)

// Host describes a Git host Tuck can install from.
type Host struct {
	Type string `json:"type"` // github | gitlab | gitea
	URL  string `json:"url"`
	// Insecure allows http:// for a trusted internal host. Only the user's own
	// config may set it; project files never can.
	Insecure bool `json:"insecure,omitempty"`
	// TokenEnv names an environment variable holding this alias's token, so
	// two aliases for the same host (say, a personal and a work account on
	// github.com) can use different credentials. User config only.
	TokenEnv string `json:"tokenEnv,omitempty"`
}

// Config is the on-disk configuration. No secrets: credentials live in the
// OS keychain or environment, referenced by host URL and alias.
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
	"gh":       {Type: "github", URL: "https://github.com"},
	"gl":       {Type: "gitlab", URL: "https://gitlab.com"},
	"codeberg": {Type: "gitea", URL: "https://codeberg.org"},
	"gitea":    {Type: "gitea", URL: "https://gitea.com"},
}

// Builtin returns the builtin host for a prefix.
func Builtin(prefix string) (Host, bool) {
	h, ok := builtin[prefix]
	return h, ok
}

// Types are the supported host types.
var Types = []string{"github", "gitlab", "gitea"}

// ValidType reports whether t is a supported host type.
func ValidType(t string) bool {
	for _, v := range Types {
		if v == t {
			return true
		}
	}
	return false
}

var (
	aliasRe    = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	tokenEnvRe = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
)

// Load reads config.json; a missing file yields defaults. Hand edits are
// validated with the same rules as `tuck host add`.
func Load(p Paths) (*Config, error) {
	c := &Config{Version: 1, Hosts: map[string]Host{}}
	b, err := os.ReadFile(p.Config)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("%s is not valid: %w", p.Config, err)
	}
	if c.Version > 1 {
		return nil, fmt.Errorf("%s has version %d; this tuck understands 1 (upgrade tuck)", p.Config, c.Version)
	}
	if c.Hosts == nil {
		c.Hosts = map[string]Host{}
	}
	for alias, h := range c.Hosts {
		nh, err := ValidateHost(alias, h, true)
		if err != nil {
			return nil, fmt.Errorf("%s: host %q: %w", p.Config, alias, err)
		}
		c.Hosts[alias] = nh
	}
	if c.DefaultHost != "" {
		if _, ok := c.Lookup(c.DefaultHost); !ok {
			return nil, fmt.Errorf("%s: defaultHost %q is not a configured host", p.Config, c.DefaultHost)
		}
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
	if err := tmp.Sync(); err != nil {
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

// Default returns the configured default host prefix ("gh" if unset).
func (c *Config) Default() string {
	if c.DefaultHost != "" {
		return c.DefaultHost
	}
	return "gh"
}

// Lookup returns the host for a prefix (builtin or user alias).
func (c *Config) Lookup(prefix string) (Host, bool) {
	if h, ok := builtin[prefix]; ok {
		return h, true
	}
	h, ok := c.Hosts[prefix]
	return h, ok
}

// ValidateHost checks an alias and host definition and returns the host with
// its URL normalized. fromUser is false for hosts declared in a project file,
// which may not use insecure transport or name environment variables.
func ValidateHost(alias string, h Host, fromUser bool) (Host, error) {
	if !aliasRe.MatchString(alias) {
		return h, fmt.Errorf("invalid alias %q: use 2-40 lowercase letters, digits and '-', starting with a letter", alias)
	}
	if spec.IsReservedAlias(alias) {
		return h, fmt.Errorf("%q is reserved and cannot be used as an alias", alias)
	}
	if !ValidType(h.Type) {
		return h, fmt.Errorf("unsupported host type %q (supported: %s)", h.Type, strings.Join(Types, ", "))
	}
	norm, err := NormalizeURL(h.URL, h.Insecure)
	if err != nil {
		return h, err
	}
	h.URL = norm
	if !fromUser {
		if h.Insecure {
			return h, fmt.Errorf("project files cannot mark a host insecure; add it to your own config with `tuck host add --insecure`")
		}
		if h.TokenEnv != "" {
			return h, fmt.Errorf("project files cannot name a token variable (it could send any environment secret to that host)")
		}
	}
	if h.TokenEnv != "" && !tokenEnvRe.MatchString(h.TokenEnv) {
		return h, fmt.Errorf("invalid tokenEnv %q: use an environment variable name like WORK_GITHUB_TOKEN", h.TokenEnv)
	}
	return h, nil
}

// NormalizeURL validates a host base URL and returns it lowercased (scheme
// and host) without a trailing slash.
func NormalizeURL(raw string, insecure bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("invalid host URL %q (expected https://host[/path])", raw)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("host URL must not contain credentials, a query, or a fragment")
	}
	if u.Scheme == "http" && !insecure {
		return "", fmt.Errorf("refusing http:// host %q; use https, or pass --insecure to trust this internal host explicitly", raw)
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	for _, seg := range strings.Split(strings.Trim(path, "/"), "/") {
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("host URL path must not contain . or .. segments")
		}
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host) + path, nil
}

// AddHost validates and records a user alias.
func (c *Config) AddHost(alias string, h Host) error {
	h, err := ValidateHost(alias, h, true)
	if err != nil {
		return err
	}
	if c.Hosts == nil {
		c.Hosts = map[string]Host{}
	}
	c.Hosts[alias] = h
	return nil
}

// RemoveHost deletes a user alias. Removing the default resets it to gh.
func (c *Config) RemoveHost(alias string) error {
	if _, ok := builtin[alias]; ok {
		return fmt.Errorf("%q is a builtin host and cannot be removed", alias)
	}
	if _, ok := c.Hosts[alias]; !ok {
		return fmt.Errorf("no such host alias %q", alias)
	}
	delete(c.Hosts, alias)
	if c.DefaultHost == alias {
		c.DefaultHost = ""
	}
	return nil
}
