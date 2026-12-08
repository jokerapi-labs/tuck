package engine

import (
	"testing"

	"github.com/jokerapi-labs/tuck/internal/assets"
	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/verify"
)

// Tuck's own releases (.goreleaser.yaml) must install with Tuck: self-update
// and `tuck in jokerapi-labs/tuck` select from exactly this layout, which
// also carries the two installer scripts.
func TestOwnReleaseLayoutSelects(t *testing.T) {
	names := []string{
		"tuck_0.1.0_darwin_amd64.tar.gz", "tuck_0.1.0_darwin_arm64.tar.gz",
		"tuck_0.1.0_linux_amd64.tar.gz", "tuck_0.1.0_linux_arm64.tar.gz",
		"tuck_0.1.0_windows_amd64.zip", "tuck_0.1.0_windows_arm64.zip",
		"tuck_0.1.0_checksums.txt", "install.sh", "install.ps1",
	}
	var all []provider.Asset
	for _, n := range names {
		all = append(all, provider.Asset{Name: n})
	}
	for _, p := range []platform.Platform{
		{OS: "darwin", Arch: "amd64"}, {OS: "darwin", Arch: "arm64"},
		{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"},
		{OS: "windows", Arch: "amd64"}, {OS: "windows", Arch: "arm64"},
	} {
		ext := ".tar.gz"
		if p.OS == "windows" {
			ext = ".zip"
		}
		want := "tuck_0.1.0_" + p.OS + "_" + p.Arch + ext
		sel, err := assets.Select(all, p, assets.Options{Name: "tuck"})
		if err != nil || sel.Asset.Name != want || sel.Rosetta {
			t.Errorf("%s: got %q (rosetta %v), %v; want %q", p, sel.Asset.Name, sel.Rosetta, err, want)
			continue
		}
		src, ok := verify.FindSource(all, sel.Asset.Name)
		if !ok || src.Asset.Name != "tuck_0.1.0_checksums.txt" || src.PerFile {
			t.Errorf("%s: checksum source %+v, %v", p, src, ok)
		}
	}
}
