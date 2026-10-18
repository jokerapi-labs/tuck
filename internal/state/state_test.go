package state

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jokerapi-labs/tuck/internal/config"
)

func paths(t *testing.T) config.Paths {
	d := t.TempDir()
	return config.Paths{Home: d, State: filepath.Join(d, "state.json"), Lock: filepath.Join(d, "state.lock")}
}

func pkg(key, spec, repoPath string, bins ...string) Package {
	p := Package{Key: key, Spec: spec, Path: repoPath, Current: Install{Tag: "v1"}}
	for _, b := range bins {
		p.Current.Bins = append(p.Current.Bins, Bin{Name: b, Path: b})
	}
	return p
}

func TestKey(t *testing.T) {
	cases := []struct{ host, typ, path, want string }{
		{"https://github.com", "github", "Owner/Repo", "github.com/owner/repo"},
		{"https://gitlab.com", "gitlab", "Group/Repo", "gitlab.com/Group/Repo"},
		{"https://git.corp.example/gl/", "gitlab", "a/b", "git.corp.example/gl/a/b"},
		{"http://internal:8080", "gitlab", "a/b", "internal:8080/a/b"},
	}
	for _, c := range cases {
		if got := Key(c.host, c.typ, c.path); got != c.want {
			t.Errorf("Key(%q,%q,%q)=%q want %q", c.host, c.typ, c.path, got, c.want)
		}
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	p := paths(t)
	s, err := Load(p)
	if err != nil || len(s.Packages) != 0 {
		t.Fatalf("empty load: %v %v", s, err)
	}
	s.Packages["k"] = Package{Key: "k", Spec: "gh:a/b", Current: Install{Tag: "v1", Installed: time.Unix(1, 0).UTC()}}
	if err := s.Save(p); err != nil {
		t.Fatal(err)
	}
	s2, err := Load(p)
	if err != nil || s2.Packages["k"].Current.Tag != "v1" {
		t.Fatalf("%v %v", s2, err)
	}
}

func TestLoadCorruptAndFuture(t *testing.T) {
	p := paths(t)
	os.WriteFile(p.State, []byte("{oops"), 0o644)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "corrupt") {
		t.Errorf("%v", err)
	}
	os.WriteFile(p.State, []byte(`{"version": 99, "packages": {}}`), 0o644)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "newer") {
		t.Errorf("%v", err)
	}
}

func TestFind(t *testing.T) {
	s := &State{Packages: map[string]Package{
		"github.com/sharkdp/bat":        pkg("github.com/sharkdp/bat", "gh:sharkdp/bat", "sharkdp/bat", "bat"),
		"github.com/burntsushi/ripgrep": pkg("github.com/burntsushi/ripgrep", "gh:BurntSushi/ripgrep", "BurntSushi/ripgrep", "rg"),
		"github.com/alice/tool":         pkg("github.com/alice/tool", "gh:alice/tool", "alice/tool", "tool"),
		"gitlab.com/bob/tool":           pkg("gitlab.com/bob/tool", "gl:bob/tool", "bob/tool", "tool2"),
	}}
	ok := []struct{ q, key string }{
		{"bat", "github.com/sharkdp/bat"},
		{"BAT", "github.com/sharkdp/bat"},
		{"sharkdp/bat", "github.com/sharkdp/bat"},
		{"gh:sharkdp/bat", "github.com/sharkdp/bat"},
		{"rg", "github.com/burntsushi/ripgrep"},
		{"ripgrep", "github.com/burntsushi/ripgrep"},
		{"gh:alice/tool", "github.com/alice/tool"},
		{"tool2", "gitlab.com/bob/tool"},
	}
	for _, c := range ok {
		p, err := s.Find(c.q)
		if err != nil || p.Key != c.key {
			t.Errorf("Find(%q) = %v, %v; want %s", c.q, p.Key, err, c.key)
		}
	}
	if _, err := s.Find("tool"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Errorf("ambiguous: %v", err)
	}
	if _, err := s.Find("missing"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("missing: %v", err)
	}
}

func TestBinOwner(t *testing.T) {
	s := &State{Packages: map[string]Package{"k": pkg("k", "gh:a/b", "a/b", "foo")}}
	if o, ok := s.BinOwner("foo"); !ok || o.Key != "k" {
		t.Error("owner not found")
	}
	if _, ok := s.BinOwner("bar"); ok {
		t.Error("unexpected owner")
	}
}

func TestLock(t *testing.T) {
	p := paths(t)
	l1, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(p, 250*time.Millisecond); err == nil {
		t.Fatal("second acquire must time out while held")
	}
	l1.Release()
	l2, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	l2.Release()

	// A leftover lock file (say, from a crash) is not a held lock.
	os.WriteFile(p.Lock, []byte("999999\n"), 0o600)
	if Busy(p) {
		t.Error("an unlocked file reported busy")
	}
	l3, err := Acquire(p, time.Second)
	if err != nil {
		t.Fatalf("leftover lock file must not block: %v", err)
	}
	if !Busy(p) {
		t.Error("held lock not reported busy")
	}
	l3.Release()
}
