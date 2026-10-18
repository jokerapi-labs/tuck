package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndFind(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "a", "b")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(root, ConfigName), []byte(`
platforms = ["linux-x64"]
[tools]
"sharkdp/bat" = "latest"
"gl:g/s/tool" = "1.2.3"
`), 0o644)
	p, err := Find(sub)
	if err != nil || p != filepath.Join(root, ConfigName) {
		t.Fatalf("Find: %q %v", p, err)
	}
	f, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if f.Dir != root || len(f.Platforms) != 1 || f.Tools["gl:g/s/tool"] != "1.2.3" {
		t.Errorf("%+v", f)
	}
	if names := f.ToolNames(); names[0] != "gl:g/s/tool" || names[1] != "sharkdp/bat" {
		t.Errorf("not sorted: %v", names)
	}
	if _, err := Find(t.TempDir()); err == nil {
		t.Error("Find should fail with no tuck.toml")
	}
}

func TestLoadRejects(t *testing.T) {
	d := t.TempDir()
	cases := map[string]string{
		"empty":         ``,
		"unknown field": "[tools]\n\"a/b\" = \"1\"\nbogus = 1\n",
		"bad toml":      "[tools",
	}
	for name, body := range cases {
		p := filepath.Join(d, name+".toml")
		os.WriteFile(p, []byte(body), 0o644)
		if _, err := Load(p); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestDefaultPlatforms(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, ConfigName)
	os.WriteFile(p, []byte("[tools]\n\"a/b\" = \"latest\"\n"), 0o644)
	f, err := Load(p)
	if err != nil || len(f.Platforms) != len(DefaultPlatforms) {
		t.Fatalf("%+v %v", f, err)
	}
}

func TestSaveRoundTrip(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, ConfigName)
	f := &File{Tools: map[string]string{"a/b": "1.0.0", "gl:c/d": "latest"}, Platforms: DefaultPlatforms, Dir: d}
	if err := f.Save(p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), "platforms") {
		t.Errorf("default platforms should not be written: %s", b)
	}
	g, err := Load(p)
	if err != nil || g.Tools["a/b"] != "1.0.0" || g.Tools["gl:c/d"] != "latest" {
		t.Fatalf("%+v %v", g, err)
	}
}

func TestLockRoundTripAndErrors(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, LockName)
	if _, err := LoadLock(p); !IsMissing(err) {
		t.Errorf("missing lock should be IsMissing: %v", err)
	}
	l := NewLock()
	l.Tools["github.com/a/b"] = ToolLock{Spec: "a/b", Ref: "latest", Tag: "v1", Commit: "abc", Platforms: map[string]PlatformLock{
		"linux-x64": {Asset: "x.tgz", Checksum: "sha256:00", Trust: 1},
	}}
	if err := l.Save(p); err != nil {
		t.Fatal(err)
	}
	g, err := LoadLock(p)
	if err != nil || g.Tools["github.com/a/b"].Platforms["linux-x64"].Asset != "x.tgz" {
		t.Fatalf("%+v %v", g, err)
	}
	// Deterministic output (diff-friendly).
	b1, _ := os.ReadFile(p)
	l.Save(p)
	b2, _ := os.ReadFile(p)
	if string(b1) != string(b2) {
		t.Error("lock output not deterministic")
	}
	os.WriteFile(p, []byte(`{"lockVersion": 7}`), 0o644)
	if _, err := LoadLock(p); err == nil {
		t.Error("future lockVersion must be rejected")
	}
	os.WriteFile(p, []byte(`nope`), 0o644)
	if _, err := LoadLock(p); err == nil || IsMissing(err) {
		t.Error("corrupt lock must be an error, not 'missing'")
	}
}
