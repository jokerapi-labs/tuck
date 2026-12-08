package platform

import (
	"runtime"
	"testing"
)

func TestString(t *testing.T) {
	cases := map[Platform]string{
		{"darwin", "arm64"}:  "darwin-arm64",
		{"darwin", "amd64"}:  "darwin-x64",
		{"linux", "amd64"}:   "linux-x64",
		{"linux", "arm64"}:   "linux-arm64",
		{"linux", "386"}:     "linux-386",
		{"windows", "amd64"}: "windows-x64",
	}
	for p, want := range cases {
		if got := p.String(); got != want {
			t.Errorf("%+v.String() = %q, want %q", p, got, want)
		}
	}
}

func TestParse(t *testing.T) {
	ok := map[string]Platform{
		"darwin-arm64":   {"darwin", "arm64"},
		"darwin-aarch64": {"darwin", "arm64"},
		"darwin-x64":     {"darwin", "amd64"},
		"linux-amd64":    {"linux", "amd64"},
		"linux-x86":      {"linux", "386"},
		"linux-386":      {"linux", "386"},
		"windows-x64":    {"windows", "amd64"},
		"windows-arm64":  {"windows", "arm64"},
	}
	for key, want := range ok {
		got, valid := Parse(key)
		if !valid || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v, true", key, got, valid, want)
		}
	}
	for _, key := range []string{
		"", "darwin", "darwin-", "-arm64", "freebsd-x64", "linux-arm", "linux-riscv64",
		"Linux-x64", "linux-X64", "linux_x64", "linux-x64-musl", " linux-x64", "darwinx-arm64",
	} {
		if p, valid := Parse(key); valid {
			t.Errorf("Parse(%q) = %+v, true; want invalid", key, p)
		}
	}
}

// Every platform Tuck ships for must survive String → Parse, because the
// lockfile and manifest store platforms as keys.
func TestRoundTrip(t *testing.T) {
	for _, os := range []string{"darwin", "linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64", "386"} {
			p := Platform{os, arch}
			got, ok := Parse(p.String())
			if !ok || got != p {
				t.Errorf("Parse(%q) = %+v, %v; want %+v", p.String(), got, ok, p)
			}
		}
	}
}

func TestExeSuffix(t *testing.T) {
	if s := (Platform{"windows", "amd64"}).ExeSuffix(); s != ".exe" {
		t.Errorf("windows suffix = %q", s)
	}
	for _, os := range []string{"darwin", "linux"} {
		if s := (Platform{os, "arm64"}).ExeSuffix(); s != "" {
			t.Errorf("%s suffix = %q", os, s)
		}
	}
}

func TestCurrent(t *testing.T) {
	if p := Current(); p.OS != runtime.GOOS || p.Arch != runtime.GOARCH {
		t.Errorf("Current() = %+v, want %s/%s", p, runtime.GOOS, runtime.GOARCH)
	}
}
