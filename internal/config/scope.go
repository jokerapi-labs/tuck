package config

import (
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
)

// Origin says where a host definition came from.
type Origin string

const (
	OriginBuiltin Origin = "builtin"
	OriginUser    Origin = "user"
	OriginProject Origin = "project"
)

// Entry is one visible host.
type Entry struct {
	Alias  string
	Host   Host
	Origin Origin
}

// Scope is the set of hosts one command can resolve against. A user scope
// sees builtins and the user's aliases; a project scope also sees hosts
// declared in tuck.toml and uses the project's default host, never the
// user's, so a project resolves the same way on every machine.
type Scope struct {
	cfg            *Config
	project        map[string]Host
	projectDefault string
	isProject      bool
}

// DefaultHostEnv overrides the default host for one shell or CI job.
const DefaultHostEnv = "TUCK_DEFAULT_HOST"

// UserScope returns the scope for commands outside a project.
func (c *Config) UserScope() *Scope { return &Scope{cfg: c} }

// ProjectScope returns the scope for tuck.toml. Project hosts are validated
// with project rules, and an alias that the user also defines must point to
// the same URL, so a project can never silently redirect a user's alias.
func (c *Config) ProjectScope(hosts map[string]Host, defaultHost string) (*Scope, error) {
	s := &Scope{cfg: c, project: map[string]Host{}, projectDefault: defaultHost, isProject: true}
	for alias, h := range hosts {
		nh, err := ValidateHost(alias, h, false)
		if err != nil {
			return nil, fmt.Errorf("tuck.toml host %q: %w", alias, err)
		}
		if uh, ok := c.Hosts[alias]; ok {
			if uh.URL != nh.URL {
				return nil, fmt.Errorf("tuck.toml defines host %q as %s, but your config has %q as %s; rename one of them", alias, nh.URL, alias, uh.URL)
			}
			nh = uh // same host: keep the user's own settings (token variable, transport)
		}
		s.project[alias] = nh
	}
	if defaultHost != "" {
		if _, ok := s.Lookup(defaultHost); !ok {
			return nil, fmt.Errorf("tuck.toml defaultHost %q is not a builtin host or declared under [hosts]", defaultHost)
		}
	}
	return s, nil
}

// IsProject reports whether this is a project scope.
func (s *Scope) IsProject() bool { return s.isProject }

// Lookup returns the host for an alias.
func (s *Scope) Lookup(alias string) (Host, bool) {
	if h, ok := builtin[alias]; ok {
		return h, true
	}
	if h, ok := s.project[alias]; ok {
		return h, true
	}
	// User aliases stay visible in a project scope so `tuck add work:x` can
	// copy the definition into tuck.toml; `tuck lock` refuses tools that rely
	// on an undeclared user alias, since teammates would not have it.
	h, ok := s.cfg.Hosts[alias]
	return h, ok
}

// Origin reports where an alias is defined.
func (s *Scope) Origin(alias string) Origin {
	if _, ok := builtin[alias]; ok {
		return OriginBuiltin
	}
	if _, ok := s.project[alias]; ok {
		return OriginProject
	}
	return OriginUser
}

// Default returns the alias bare owner/repo specs resolve to and why.
// Project scope: tuck.toml defaultHost, else gh. User scope:
// TUCK_DEFAULT_HOST, then config defaultHost, then gh.
func (s *Scope) Default() (alias, source string) {
	if s.isProject {
		if s.projectDefault != "" {
			return s.projectDefault, "tuck.toml"
		}
		return "gh", "builtin (tuck.toml sets no defaultHost)"
	}
	if v := strings.TrimSpace(os.Getenv(DefaultHostEnv)); v != "" {
		return v, DefaultHostEnv
	}
	if s.cfg.DefaultHost != "" {
		return s.cfg.DefaultHost, "config"
	}
	return "gh", "builtin"
}

// Entries lists every visible host, sorted by alias.
func (s *Scope) Entries() []Entry {
	seen := map[string]bool{}
	var out []Entry
	add := func(a string, h Host, o Origin) {
		if !seen[a] {
			seen[a] = true
			out = append(out, Entry{a, h, o})
		}
	}
	for a, h := range builtin {
		add(a, h, OriginBuiltin)
	}
	for a, h := range s.project {
		add(a, h, OriginProject)
	}
	for a, h := range s.cfg.Hosts {
		add(a, h, OriginUser)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alias < out[j].Alias })
	return out
}

// ByURL finds the visible host serving a repository URL. host is
// "hostname[:port]" (lowercase) and path the repository path. A host whose
// URL has a path prefix (GitLab at https://corp/gitlab) matches only paths
// under that prefix; the longest prefix wins. When several aliases share the
// URL, prefer is chosen if it matches, then the default host, then builtins,
// then the alphabetically first alias. It returns the path with the prefix
// removed.
func (s *Scope) ByURL(host, path, prefer string) (Entry, string, bool) {
	host = strings.ToLower(host)
	def, _ := s.Default()
	var best []Entry
	bestLen := -1
	for _, e := range s.Entries() {
		u, err := url.Parse(e.Host.URL)
		if err != nil || strings.ToLower(u.Host) != host {
			continue
		}
		prefix := strings.Trim(u.Path, "/")
		if prefix != "" && !strings.HasPrefix(path+"/", prefix+"/") {
			continue
		}
		switch {
		case len(prefix) > bestLen:
			best, bestLen = []Entry{e}, len(prefix)
		case len(prefix) == bestLen:
			best = append(best, e)
		}
	}
	if len(best) == 0 {
		return Entry{}, "", false
	}
	pick := best[0]
	rank := func(e Entry) int {
		switch {
		case prefer != "" && e.Alias == prefer:
			return 0
		case e.Alias == def:
			return 1
		case e.Origin == OriginBuiltin:
			return 2
		}
		return 3
	}
	for _, e := range best[1:] {
		if rank(e) < rank(pick) {
			pick = e
		}
	}
	rest := path
	if bestLen > 0 {
		rest = strings.TrimPrefix(path, strings.Trim(mustPath(pick.Host.URL), "/")+"/")
	}
	return pick, rest, true
}

func mustPath(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Path
}
