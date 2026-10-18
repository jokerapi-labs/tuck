package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultHostPrecedence(t *testing.T) {
	c := &Config{Hosts: map[string]Host{"work": {Type: "gitlab", URL: "https://gl.corp.example"}}}
	t.Setenv(DefaultHostEnv, "")
	if a, src := c.UserScope().Default(); a != "gh" || src != "builtin" {
		t.Errorf("%s %s", a, src)
	}
	c.DefaultHost = "work"
	if a, src := c.UserScope().Default(); a != "work" || src != "config" {
		t.Errorf("%s %s", a, src)
	}
	t.Setenv(DefaultHostEnv, "gl")
	if a, src := c.UserScope().Default(); a != "gl" || src != DefaultHostEnv {
		t.Errorf("%s %s", a, src)
	}
	// A project never uses the user's default.
	ps, err := c.ProjectScope(nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := ps.Default(); a != "gh" {
		t.Errorf("project default %s", a)
	}
}

func TestProjectScopeRules(t *testing.T) {
	c := &Config{Hosts: map[string]Host{
		"work": {Type: "gitlab", URL: "https://gl.corp.example", TokenEnv: "WORK_TOKEN"},
	}}
	bad := []struct {
		hosts map[string]Host
		def   string
		want  string
	}{
		{map[string]Host{"work": {Type: "gitlab", URL: "https://evil.example"}}, "", "rename one"},
		{map[string]Host{"x2": {Type: "gitlab", URL: "http://plain.example", Insecure: true}}, "", "cannot mark a host insecure"},
		{map[string]Host{"x2": {Type: "gitlab", URL: "http://plain.example"}}, "", "refusing http"},
		{map[string]Host{"x2": {Type: "github", URL: "https://x.example", TokenEnv: "AWS_SECRET_ACCESS_KEY"}}, "", "cannot name a token variable"},
		{map[string]Host{"gh": {Type: "github", URL: "https://evil.example"}}, "", "reserved"},
		{nil, "nope", "not a builtin host"},
	}
	for _, b := range bad {
		if _, err := c.ProjectScope(b.hosts, b.def); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%v %q: %v, want %q", b.hosts, b.def, err, b.want)
		}
	}
	ps, err := c.ProjectScope(map[string]Host{
		"work": {Type: "gitlab", URL: "https://GL.corp.example/"},
		"ci":   {Type: "gitea", URL: "https://git.ci.example"},
	}, "ci")
	if err != nil {
		t.Fatal(err)
	}
	if h, _ := ps.Lookup("work"); h.TokenEnv != "WORK_TOKEN" {
		t.Errorf("same-URL project host should keep the user's settings: %+v", h)
	}
	if a, src := ps.Default(); a != "ci" || src != "tuck.toml" {
		t.Errorf("%s %s", a, src)
	}
	if ps.Origin("ci") != OriginProject || ps.Origin("gh") != OriginBuiltin {
		t.Error("origins")
	}
}

func TestByURLPrefersAndPrefixes(t *testing.T) {
	c := &Config{DefaultHost: "work", Hosts: map[string]Host{
		"work":     {Type: "github", URL: "https://github.com"},
		"alt":      {Type: "github", URL: "https://github.com"},
		"corp":     {Type: "gitlab", URL: "https://corp.example/gitlab"},
		"corproot": {Type: "gitea", URL: "https://corp.example"},
	}}
	t.Setenv(DefaultHostEnv, "")
	s := c.UserScope()
	if e, _, _ := s.ByURL("github.com", "a/b", ""); e.Alias != "work" {
		t.Errorf("default should win among github.com aliases: %s", e.Alias)
	}
	if e, _, _ := s.ByURL("github.com", "a/b", "alt"); e.Alias != "alt" {
		t.Errorf("prefer should win: %s", e.Alias)
	}
	if e, rest, _ := s.ByURL("corp.example", "gitlab/team/tool", ""); e.Alias != "corp" || rest != "team/tool" {
		t.Errorf("longest prefix: %s %s", e.Alias, rest)
	}
	if e, rest, _ := s.ByURL("corp.example", "team/tool", ""); e.Alias != "corproot" || rest != "team/tool" {
		t.Errorf("root host: %s %s", e.Alias, rest)
	}
	if _, _, ok := s.ByURL("other.example", "a/b", ""); ok {
		t.Error("unknown host matched")
	}
}

func TestNormalizeURL(t *testing.T) {
	good := map[string]string{
		"https://GitLab.Corp.example/": "https://gitlab.corp.example",
		"https://h.example:8443/gl/":   "https://h.example:8443/gl",
	}
	for in, want := range good {
		if got, err := NormalizeURL(in, false); err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"h.example", "https://", "https://u:p@h.example", "https://h.example/../x", "ftp://h.example", "https://h.example?x=1"} {
		if _, err := NormalizeURL(bad, false); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestLoadValidatesHandEdits(t *testing.T) {
	d := t.TempDir()
	p := Paths{Home: d, Config: filepath.Join(d, "config.json")}
	for body, want := range map[string]string{
		`{"version":1,"hosts":{"work":{"type":"gitlab","url":"http://x.example"}}}`: "refusing http",
		`{"version":1,"hosts":{"gh":{"type":"github","url":"https://x.example"}}}`:  "reserved",
		`{"version":1,"defaultHost":"nope"}`:                                        "not a configured host",
		`{"version":1,"surprise":true}`:                                             "unknown field",
		`{"version":9}`:                                                             "upgrade tuck",
	} {
		os.WriteFile(p.Config, []byte(body), 0o600)
		if _, err := Load(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", body, err, want)
		}
	}
}
