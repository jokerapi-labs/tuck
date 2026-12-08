package assets

import (
	"errors"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/provider"
)

func mk(names ...string) []provider.Asset {
	var out []provider.Asset
	for _, n := range names {
		out = append(out, provider.Asset{Name: n})
	}
	return out
}

var (
	darwinARM = platform.Platform{OS: "darwin", Arch: "arm64"}
	darwinAMD = platform.Platform{OS: "darwin", Arch: "amd64"}
	linuxAMD  = platform.Platform{OS: "linux", Arch: "amd64"}
	linuxARM  = platform.Platform{OS: "linux", Arch: "arm64"}
	winAMD    = platform.Platform{OS: "windows", Arch: "amd64"}
)

// Release asset lists modelled on real projects' naming conventions.
var corpus = map[string][]string{
	"bat": {
		"bat-v0.24.0-aarch64-apple-darwin.tar.gz", "bat-v0.24.0-aarch64-unknown-linux-gnu.tar.gz",
		"bat-v0.24.0-arm-unknown-linux-gnueabihf.tar.gz", "bat-v0.24.0-i686-pc-windows-msvc.zip",
		"bat-v0.24.0-i686-unknown-linux-gnu.tar.gz", "bat-v0.24.0-x86_64-apple-darwin.tar.gz",
		"bat-v0.24.0-x86_64-pc-windows-gnu.zip", "bat-v0.24.0-x86_64-pc-windows-msvc.zip",
		"bat-v0.24.0-x86_64-unknown-linux-gnu.tar.gz", "bat-v0.24.0-x86_64-unknown-linux-musl.tar.gz",
		"bat_0.24.0_amd64.deb", "bat-musl_0.24.0_amd64.deb", "bat_0.24.0_arm64.deb",
	},
	"ripgrep": {
		"ripgrep-14.1.0-aarch64-apple-darwin.tar.gz", "ripgrep-14.1.0-aarch64-apple-darwin.tar.gz.sha256",
		"ripgrep-14.1.0-armv7-unknown-linux-gnueabihf.tar.gz", "ripgrep-14.1.0-i686-pc-windows-msvc.zip",
		"ripgrep-14.1.0-x86_64-apple-darwin.tar.gz", "ripgrep-14.1.0-x86_64-pc-windows-gnu.zip",
		"ripgrep-14.1.0-x86_64-pc-windows-msvc.zip", "ripgrep-14.1.0-x86_64-unknown-linux-musl.tar.gz",
		"ripgrep_14.1.0-1_amd64.deb",
	},
	"gh": {
		"gh_2.40.0_checksums.txt", "gh_2.40.0_linux_amd64.deb", "gh_2.40.0_linux_amd64.rpm",
		"gh_2.40.0_linux_amd64.tar.gz", "gh_2.40.0_linux_arm64.tar.gz", "gh_2.40.0_macOS_amd64.zip",
		"gh_2.40.0_macOS_arm64.zip", "gh_2.40.0_windows_amd64.msi", "gh_2.40.0_windows_amd64.zip",
	},
	"lazygit": {
		"checksums.txt", "lazygit_0.40.2_Darwin_arm64.tar.gz", "lazygit_0.40.2_Darwin_x86_64.tar.gz",
		"lazygit_0.40.2_Linux_arm64.tar.gz", "lazygit_0.40.2_Linux_x86_64.tar.gz", "lazygit_0.40.2_Windows_x86_64.zip",
	},
	"jq": {
		"jq-1.7.1.tar.gz", "jq-1.7.1.zip", "jq-linux-amd64", "jq-linux-arm64", "jq-macos-amd64", "jq-macos-arm64",
		"jq-windows-amd64.exe", "jq-linux-i386", "sha256sum.txt",
	},
	"k9s": {
		"checksums.sha256", "k9s_Darwin_amd64.tar.gz", "k9s_Darwin_arm64.tar.gz", "k9s_Linux_amd64.tar.gz",
		"k9s_Linux_arm64.tar.gz", "k9s_Windows_amd64.zip", "k9s_linux_amd64.deb",
	},
	"goreleaser": {
		"checksums.txt", "goreleaser_Darwin_all.tar.gz", "goreleaser_Linux_arm64.tar.gz",
		"goreleaser_Linux_x86_64.tar.gz", "goreleaser_Windows_x86_64.zip", "goreleaser-1.0.0.sbom.json",
	},
	"fd": {
		"fd-v9.0.0-aarch64-apple-darwin.tar.gz", "fd-v9.0.0-x86_64-apple-darwin.tar.gz",
		"fd-v9.0.0-x86_64-unknown-linux-musl.tar.gz", "fd-v9.0.0-x86_64-unknown-linux-gnu.tar.gz",
		"fd-v9.0.0-x86_64-pc-windows-msvc.zip", "fd_9.0.0_amd64.deb",
	},
	"onlyintel-mac": { // only an x86_64 mac build: arm Macs run it under Rosetta
		"tool-darwin-x86_64.tar.gz", "tool-linux-x86_64.tar.gz",
	},
	"universal-mac": {
		"tool_1.0_darwin_universal.tar.gz", "tool_1.0_linux_amd64.tar.gz",
	},
	"zst-only": {
		"tool-1.0-linux-x86_64.tar.zst", "tool-1.0-darwin-arm64.tar.gz",
	},
}

func TestSelectCorpus(t *testing.T) {
	tests := []struct {
		repo string
		p    platform.Platform
		want string
	}{
		{"bat", darwinARM, "bat-v0.24.0-aarch64-apple-darwin.tar.gz"},
		{"bat", darwinAMD, "bat-v0.24.0-x86_64-apple-darwin.tar.gz"},
		{"bat", linuxAMD, "bat-v0.24.0-x86_64-unknown-linux-musl.tar.gz"},
		{"bat", linuxARM, "bat-v0.24.0-aarch64-unknown-linux-gnu.tar.gz"},
		{"bat", winAMD, "bat-v0.24.0-x86_64-pc-windows-msvc.zip"},
		{"ripgrep", darwinARM, "ripgrep-14.1.0-aarch64-apple-darwin.tar.gz"},
		{"ripgrep", linuxAMD, "ripgrep-14.1.0-x86_64-unknown-linux-musl.tar.gz"},
		{"ripgrep", winAMD, "ripgrep-14.1.0-x86_64-pc-windows-msvc.zip"},
		{"gh", darwinARM, "gh_2.40.0_macOS_arm64.zip"},
		{"gh", linuxAMD, "gh_2.40.0_linux_amd64.tar.gz"},
		{"gh", linuxARM, "gh_2.40.0_linux_arm64.tar.gz"},
		{"gh", winAMD, "gh_2.40.0_windows_amd64.zip"},
		{"lazygit", darwinARM, "lazygit_0.40.2_Darwin_arm64.tar.gz"},
		{"lazygit", linuxAMD, "lazygit_0.40.2_Linux_x86_64.tar.gz"},
		{"lazygit", winAMD, "lazygit_0.40.2_Windows_x86_64.zip"},
		{"jq", darwinARM, "jq-macos-arm64"},
		{"jq", linuxAMD, "jq-linux-amd64"},
		{"jq", linuxARM, "jq-linux-arm64"},
		{"jq", winAMD, "jq-windows-amd64.exe"},
		{"k9s", darwinARM, "k9s_Darwin_arm64.tar.gz"},
		{"k9s", linuxAMD, "k9s_Linux_amd64.tar.gz"},
		{"goreleaser", darwinARM, "goreleaser_Darwin_all.tar.gz"},
		{"goreleaser", darwinAMD, "goreleaser_Darwin_all.tar.gz"},
		{"goreleaser", linuxAMD, "goreleaser_Linux_x86_64.tar.gz"},
		{"fd", linuxAMD, "fd-v9.0.0-x86_64-unknown-linux-musl.tar.gz"},
		{"fd", darwinARM, "fd-v9.0.0-aarch64-apple-darwin.tar.gz"},
		{"onlyintel-mac", darwinARM, "tool-darwin-x86_64.tar.gz"},
		{"universal-mac", darwinARM, "tool_1.0_darwin_universal.tar.gz"},
		{"universal-mac", darwinAMD, "tool_1.0_darwin_universal.tar.gz"},
	}
	for _, tc := range tests {
		t.Run(tc.repo+"/"+tc.p.String(), func(t *testing.T) {
			got, err := Select(mk(corpus[tc.repo]...), tc.p, Options{})
			if err != nil {
				t.Fatalf("error: %v", err)
			}
			if got.Asset.Name != tc.want {
				t.Errorf("got %q, want %q", got.Asset.Name, tc.want)
			}
		})
	}
}

func TestRosettaFlag(t *testing.T) {
	got, err := Select(mk(corpus["onlyintel-mac"]...), darwinARM, Options{})
	if err != nil || !got.Rosetta {
		t.Fatalf("expected Rosetta selection, got %+v err=%v", got, err)
	}
	got, _ = Select(mk(corpus["bat"]...), darwinARM, Options{})
	if got.Rosetta {
		t.Error("native arm64 asset must not be flagged as Rosetta")
	}
}

func TestSelectErrors(t *testing.T) {
	t.Run("no match for platform", func(t *testing.T) {
		_, err := Select(mk(corpus["lazygit"]...), platform.Platform{OS: "freebsd", Arch: "amd64"}, Options{})
		var nm *NoMatchError
		if !errors.As(err, &nm) {
			t.Fatalf("want NoMatchError, got %v", err)
		}
	})
	t.Run("arch missing on linux", func(t *testing.T) {
		_, err := Select(mk("tool-linux-amd64.tar.gz"), linuxARM, Options{})
		var nm *NoMatchError
		if !errors.As(err, &nm) {
			t.Fatalf("want NoMatchError, got %v", err)
		}
	})
	t.Run("source tarball is not a fallback", func(t *testing.T) {
		_, err := Select(mk("tool-1.0.tar.gz", "tool-linux-amd64.tar.gz"), darwinARM, Options{})
		var nm *NoMatchError
		if !errors.As(err, &nm) {
			t.Fatalf("source archive must not be picked, got %v", err)
		}
	})
	t.Run("unsupported format reported", func(t *testing.T) {
		_, err := Select(mk(corpus["zst-only"]...), linuxAMD, Options{})
		var nm *NoMatchError
		if !errors.As(err, &nm) || len(nm.Unsupported) != 1 {
			t.Fatalf("want NoMatchError listing the .tar.zst, got %v", err)
		}
	})
	t.Run("ambiguous tie", func(t *testing.T) {
		_, err := Select(mk("tool-linux-amd64.tar.gz", "other-linux-amd64.tar.gz"), linuxAMD, Options{})
		var am *AmbiguousError
		if !errors.As(err, &am) || len(am.Candidates) != 2 {
			t.Fatalf("want AmbiguousError with 2 candidates, got %v", err)
		}
	})
	t.Run("only ancillary files", func(t *testing.T) {
		_, err := Select(mk("checksums.txt", "tool.sbom.json", "tool_1.0_amd64.deb"), linuxAMD, Options{})
		if err == nil {
			t.Fatal("expected error")
		}
	})
}

func TestSingleOSlessAsset(t *testing.T) {
	got, err := Select(mk("install-tool", "checksums.txt"), linuxAMD, Options{})
	if err != nil || got.Asset.Name != "install-tool" {
		t.Fatalf("got %+v err=%v", got, err)
	}
}

func TestInstallerScriptNotSelected(t *testing.T) {
	_, err := Select(mk("install.sh", "tool-linux-arm64.tar.gz"), linuxAMD, Options{})
	if err == nil {
		t.Fatal("scripts and other-arch assets must not be selected")
	}
}

func TestNameAndFormatBreakTies(t *testing.T) {
	both := mk("tool-linux-amd64.tar.gz", "tool-linux-amd64.zip", "tool-windows-amd64.tar.gz", "tool-windows-amd64.zip")
	if got, _ := Select(both, linuxAMD, Options{}); got.Asset.Name != "tool-linux-amd64.tar.gz" {
		t.Errorf("unix prefers tar.gz: %s", got.Asset.Name)
	}
	if got, _ := Select(both, winAMD, Options{}); got.Asset.Name != "tool-windows-amd64.zip" {
		t.Errorf("windows prefers zip: %s", got.Asset.Name)
	}
	sib := mk("kubectx_v1_linux_x86_64.tar.gz", "kubens_v1_linux_x86_64.tar.gz")
	if got, _ := Select(sib, linuxAMD, Options{Name: "kubectx"}); got.Asset.Name != "kubectx_v1_linux_x86_64.tar.gz" {
		t.Errorf("tool name breaks the tie: %s", got.Asset.Name)
	}
	if _, err := Select(sib, linuxAMD, Options{}); err == nil {
		t.Error("without a name, siblings are ambiguous")
	}
	// A checksum or patch next to an archive Tuck cannot unpack is never
	// taken for the binary.
	for _, n := range []string{"tool-darwin-arm64.tar.zst.b3", "tool-darwin-arm64.from-1.0.bsdiff", "B3SUMS", "tool-darwin-arm64.dll"} {
		if got, err := Select(mk(n, "tool-darwin-arm64.tar.zst"), darwinARM, Options{}); err == nil {
			t.Errorf("%s was selected: %s", n, got.Asset.Name)
		}
	}
	if got, _ := Select(mk("bun-linux-x64.zip", "bun-linux-x64-musl.zip", "bun-linux-x64-baseline.zip"), linuxAMD, Options{Name: "bun"}); got.Asset.Name != "bun-linux-x64.zip" {
		t.Errorf("non-static musl and variant builds rank below the plain one: %s", got.Asset.Name)
	}
	if _, err := Select(mk("bun-linux-aarch64-android.zip"), linuxARM, Options{}); err == nil {
		t.Error("an Android build is not a Linux build")
	}
}

func TestGlobOverride(t *testing.T) {
	got, err := Select(mk(corpus["bat"]...), linuxAMD, Options{Glob: "*gnu.tar.gz"})
	var am *AmbiguousError
	if !errors.As(err, &am) {
		t.Fatalf("glob matching several should be ambiguous, got %+v %v", got, err)
	}
	got, err = Select(mk(corpus["bat"]...), linuxAMD, Options{Glob: "bat-v0.24.0-x86_64-unknown-linux-gnu.tar.gz"})
	if err != nil || got.Asset.Name != "bat-v0.24.0-x86_64-unknown-linux-gnu.tar.gz" {
		t.Fatalf("exact glob failed: %+v %v", got, err)
	}
	if _, err = Select(mk(corpus["bat"]...), linuxAMD, Options{Glob: "nothing*"}); err == nil {
		t.Fatal("expected no match")
	}
	if _, err = Select(mk("a"), linuxAMD, Options{Glob: "["}); err == nil {
		t.Fatal("expected bad pattern error")
	}
}

// FuzzSelect: any set of asset names must not panic, and the selector must
// never pick a checksum, signature or package file.
func FuzzSelect(f *testing.F) {
	f.Add("tool_1.0_linux_amd64.tar.gz\ntool_1.0_checksums.txt\ntool_1.0_linux_amd64.tar.gz.sha256", "tool")
	f.Add("kubectx_v1_linux_x86_64.tar.gz\nkubens_v1_linux_x86_64.tar.gz", "kubectx")
	f.Add("x.tar.xz.b3\nx-linux-amd64\nSHA256SUMS", "x")
	f.Fuzz(func(t *testing.T, list, name string) {
		names := strings.Split(list, "\n")
		if len(names) > 200 {
			return
		}
		for _, p := range []platform.Platform{darwinARM, linuxAMD, winAMD} {
			sel, err := Select(mk(names...), p, Options{Name: name})
			if err != nil {
				continue
			}
			f := classify(sel.Asset.Name, name)
			if f.ancillary || f.nonPortable || !f.supported {
				t.Fatalf("selected a non-installable asset %q (%+v)", sel.Asset.Name, f)
			}
		}
	})
}

// A build published both bare and with single-file compression is one build;
// the smallest download wins instead of failing as ambiguous.
func TestSameBuildCompressedCopies(t *testing.T) {
	forgejo := mk(
		"forgejo-17.0.2-linux-amd64", "forgejo-17.0.2-linux-amd64.sha256", "forgejo-17.0.2-linux-amd64.asc",
		"forgejo-17.0.2-linux-amd64.xz", "forgejo-17.0.2-linux-amd64.xz.sha256",
		"forgejo-17.0.2-linux-arm64", "forgejo-17.0.2-linux-arm64.xz",
		"forgejo-src-17.0.2.tar.gz",
	)
	for p, want := range map[platform.Platform]string{
		linuxAMD: "forgejo-17.0.2-linux-amd64.xz",
		linuxARM: "forgejo-17.0.2-linux-arm64.xz",
	} {
		sel, err := Select(forgejo, p, Options{Name: "forgejo"})
		if err != nil || sel.Asset.Name != want {
			t.Errorf("%s: got %q, %v; want %q", p, sel.Asset.Name, err, want)
		}
	}
	if _, err := Select(forgejo, darwinARM, Options{Name: "forgejo"}); err == nil {
		t.Error("darwin has no build and must not match")
	}

	for _, set := range [][]string{
		{"tool-linux-amd64", "tool-linux-amd64.gz", "tool-linux-amd64.bz2"},
		{"tool-linux-amd64.bz2", "tool-linux-amd64.gz"},
	} {
		sel, err := Select(mk(set...), linuxAMD, Options{Name: "tool"})
		want := map[int]string{3: "tool-linux-amd64.gz", 2: "tool-linux-amd64.gz"}[len(set)]
		if err != nil || sel.Asset.Name != want {
			t.Errorf("%v: got %q, %v; want %q", set, sel.Asset.Name, err, want)
		}
	}

	// Names that differ only in spelling or version text are one build too.
	for _, c := range []struct {
		name string
		set  []string
		p    platform.Platform
		want string
	}{
		{"lefthook", []string{"lefthook_2.3.1_Linux_aarch64", "lefthook_2.3.1_Linux_aarch64.gz", "lefthook_2.3.1_Linux_arm64", "lefthook_2.3.1_Linux_arm64.gz"}, linuxARM, "lefthook_2.3.1_Linux_aarch64.gz"},
		{"lefthook", []string{"lefthook_2.3.1_Windows_x86_64.exe", "lefthook_2.3.1_Windows_x86_64.gz"}, winAMD, "lefthook_2.3.1_Windows_x86_64.gz"},
		{"step", []string{"step_darwin_0.31.0_arm64.tar.gz", "step_darwin_arm64.tar.gz"}, darwinARM, "step_darwin_0.31.0_arm64.tar.gz"},
		{"hugo", []string{"hugo_0.171.1_Linux-64bit.tar.gz", "hugo_0.171.1_linux-amd64.tar.gz"}, linuxAMD, "hugo_0.171.1_Linux-64bit.tar.gz"},
		{"tool", []string{"tool-linux-amd64.xz", "Tool-Linux-AMD64.xz"}, linuxAMD, "Tool-Linux-AMD64.xz"},
	} {
		sel, err := Select(mk(c.set...), c.p, Options{Name: c.name})
		if err != nil || sel.Asset.Name != c.want {
			t.Errorf("%v on %s: got %q, %v; want %q", c.set, c.p, sel.Asset.Name, err, c.want)
		}
	}

	// Different builds that happen to tie stay ambiguous: another variant
	// named by a lone token (a CPU level such as amd64-v3 needs AVX2), or a
	// different tool.
	for _, set := range [][]string{
		{"tool-linux-amd64", "tool-linux-amd64-v2.xz"},
		{"tool-linux-amd64.tar.gz", "tool-linux-amd64-v3.tar.gz"},
		{"tool-a-linux-amd64.xz", "tool-b-linux-amd64"},
	} {
		var amb *AmbiguousError
		if _, err := Select(mk(set...), linuxAMD, Options{Name: "tool"}); !errors.As(err, &amb) {
			t.Errorf("%v: want ambiguous, got %v", set, err)
		}
	}
}

// On Linux and Windows, an asset that names no architecture next to ones
// that do is the x86-64 build: it must not be installed on arm64.
func TestArchlessAssetIsNotAFallbackForOtherArches(t *testing.T) {
	volta := mk("volta-2.0.2-linux.tar.gz", "volta-2.0.2-linux-arm.tar.gz", "volta-2.0.2-macos.tar.gz",
		"volta-2.0.2-windows.zip", "volta-2.0.2-windows-arm64.zip")
	var nm *NoMatchError
	if _, err := Select(volta, linuxARM, Options{Name: "volta"}); !errors.As(err, &nm) {
		t.Errorf("linux-arm64: want no match, got %v", err)
	}
	for p, want := range map[platform.Platform]string{
		linuxAMD:                       "volta-2.0.2-linux.tar.gz",
		winAMD:                         "volta-2.0.2-windows.zip",
		darwinARM:                      "volta-2.0.2-macos.tar.gz", // unnamed macOS builds are often universal
		darwinAMD:                      "volta-2.0.2-macos.tar.gz",
		{OS: "windows", Arch: "arm64"}: "volta-2.0.2-windows-arm64.zip",
	} {
		sel, err := Select(volta, p, Options{Name: "volta"})
		if err != nil || sel.Asset.Name != want {
			t.Errorf("%s: got %q, %v; want %q", p, sel.Asset.Name, err, want)
		}
	}
	// With no architecture named anywhere, the unnamed asset is still used.
	if sel, err := Select(mk("tool-linux.tar.gz"), linuxARM, Options{Name: "tool"}); err != nil || sel.Asset.Name != "tool-linux.tar.gz" {
		t.Errorf("lone unnamed asset: got %q, %v", sel.Asset.Name, err)
	}
}
