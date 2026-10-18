package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	d := t.TempDir()
	return Paths{Home: d, Config: filepath.Join(d, "config.json")}
}

func TestResolvePaths(t *testing.T) {
	t.Setenv("TUCK_HOME", t.TempDir())
	t.Setenv("TUCK_CONFIG", "")
	p, err := ResolvePaths()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p.Bin) != "bin" || filepath.Dir(p.Bin) != p.Home || p.Config != filepath.Join(p.Home, "config.json") {
		t.Errorf("%+v", p)
	}
	t.Setenv("TUCK_CONFIG", "/etc/tuck.json")
	if p, _ = ResolvePaths(); p.Config != "/etc/tuck.json" {
		t.Errorf("TUCK_CONFIG ignored: %s", p.Config)
	}
}

func TestHostRoundTripAndPermissions(t *testing.T) {
	p := testPaths(t)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Default() != "gh" {
		t.Errorf("default %q", c.Default())
	}
	if err := c.AddHost("work", Host{Type: "gitlab", URL: "https://gitlab.company.com/"}); err != nil {
		t.Fatal(err)
	}
	c.DefaultHost = "work"
	if err := c.Save(p); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p.Config)
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("config perms %v", fi.Mode().Perm())
	}
	c2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	h, ok := c2.Lookup("work")
	if !ok || h.URL != "https://gitlab.company.com" || c2.Default() != "work" {
		t.Errorf("%+v %v", h, ok)
	}
	if _, ok := c2.Lookup("gh"); !ok {
		t.Error("builtin gh missing")
	}
	if e, rest, ok := c2.UserScope().ByURL("gitlab.company.com", "team/tool", ""); !ok || e.Host.Type != "gitlab" || rest != "team/tool" {
		t.Errorf("ByURL: %+v %q %v", e, rest, ok)
	}
	// Config must never hold secrets.
	b, _ := os.ReadFile(p.Config)
	if strings.Contains(strings.ToLower(string(b)), "token") {
		t.Errorf("config mentions tokens: %s", b)
	}
}

func TestAddHostValidation(t *testing.T) {
	c := &Config{}
	bad := []struct {
		alias string
		h     Host
		want  string
	}{
		{"gh", Host{Type: "github", URL: "https://x.example"}, "reserved"},
		{"https", Host{Type: "github", URL: "https://x.example"}, "reserved"},
		{"A", Host{Type: "github", URL: "https://x.example"}, "invalid alias"},
		{"x", Host{Type: "github", URL: "https://x.example"}, "invalid alias"},
		{"ok1", Host{Type: "svn", URL: "https://x.example"}, "unsupported host type"},
		{"ok2", Host{Type: "gitlab", URL: "ftp://x.example"}, "invalid host URL"},
		{"ok3", Host{Type: "gitlab", URL: "https://user:pw@x.example"}, "credentials"},
		{"ok4", Host{Type: "gitlab", URL: "https://x.example/?a=1"}, "query"},
		{"ok5", Host{Type: "gitlab", URL: "http://x.example"}, "http://"},
	}
	for _, b := range bad {
		err := c.AddHost(b.alias, b.h)
		if err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("AddHost(%q,%v) = %v, want %q", b.alias, b.h, err, b.want)
		}
	}
	if err := c.AddHost("internal", Host{Type: "gitlab", URL: "http://git.internal", Insecure: true}); err != nil {
		t.Errorf("explicit insecure should be accepted: %v", err)
	}
}

func TestRemoveHost(t *testing.T) {
	c := &Config{Hosts: map[string]Host{"work": {Type: "gitlab", URL: "https://w.example"}}}
	if err := c.RemoveHost("gh"); err == nil {
		t.Error("builtin removal must fail")
	}
	if err := c.RemoveHost("nope"); err == nil {
		t.Error("unknown alias must fail")
	}
	if err := c.RemoveHost("work"); err != nil {
		t.Error(err)
	}
}

func TestLoadCorruptConfig(t *testing.T) {
	p := testPaths(t)
	os.WriteFile(p.Config, []byte("{not json"), 0o600)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "not valid") {
		t.Errorf("%v", err)
	}
}

func TestWriteFileAtomicLeavesNoTemp(t *testing.T) {
	d := t.TempDir()
	if err := WriteFileAtomic(filepath.Join(d, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(d)
	if len(ents) != 1 {
		t.Errorf("%v", ents)
	}
}
