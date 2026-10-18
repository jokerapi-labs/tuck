package manifest

import (
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/platform"
)

const good = `{
  "$schema": "https://tuck.jokerapi.com/schema/v1.json",
  "manifestVersion": 1, "name": "otter", "description": "editor", "license": "MIT",
  "bin": ["otter", "bin/otter-cli"],
  "assets": {"darwin-arm64": "otter_{version}_darwin_arm64.tar.gz", "linux-x64": "otter-{tag}-linux.tgz"},
  "checksums": "otter_{version}_checksums.txt",
  "provenance": {"type": "github-attestation"}, "minTuck": "0.3.0", "tags": ["editor"]
}`

func TestParseGood(t *testing.T) {
	m, err := Parse([]byte(good))
	if err != nil {
		t.Fatal(err)
	}
	if tpl, ok := m.AssetFor(platform.Platform{OS: "darwin", Arch: "arm64"}); !ok || Expand(tpl, "v1.2.0") != "otter_1.2.0_darwin_arm64.tar.gz" {
		t.Errorf("%q %v", tpl, ok)
	}
	if tpl, _ := m.AssetFor(platform.Platform{OS: "linux", Arch: "amd64"}); Expand(tpl, "v1.2.0") != "otter-v1.2.0-linux.tgz" {
		t.Errorf("{tag} expansion: %q", Expand(tpl, "v1.2.0"))
	}
	if _, ok := m.AssetFor(platform.Platform{OS: "windows", Arch: "amd64"}); ok {
		t.Error("windows should be absent")
	}
}

func TestParseRejects(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", ``, "invalid tuck.json"},
		{"not json", `{`, "invalid tuck.json"},
		{"wrong version", `{"manifestVersion": 2}`, "manifestVersion must be 1"},
		{"missing version", `{}`, "manifestVersion must be 1"},
		{"unknown field (typo)", `{"manifestVersion":1,"checksum":"x"}`, "unknown field"},
		{"bad name", `{"manifestVersion":1,"name":"Bad Name"}`, "name"},
		{"bin traversal", `{"manifestVersion":1,"bin":["../evil"]}`, "bin"},
		{"bin absolute", `{"manifestVersion":1,"bin":["/usr/bin/x"]}`, "must be relative"},
		{"bin empty", `{"manifestVersion":1,"bin":[""]}`, "empty path"},
		{"unknown platform", `{"manifestVersion":1,"assets":{"plan9-mips":"x"}}`, "unknown platform"},
		{"asset is a path", `{"manifestVersion":1,"assets":{"linux-x64":"dir/file.tgz"}}`, "file name"},
		{"unknown template var", `{"manifestVersion":1,"assets":{"linux-x64":"f-{os}.tgz"}}`, "unknown template variable {os}"},
		{"checksums path", `{"manifestVersion":1,"checksums":"../sums"}`, "file name"},
		{"bad provenance", `{"manifestVersion":1,"provenance":{"type":"magic"}}`, "provenance"},
		{"bad minTuck", `{"manifestVersion":1,"minTuck":"soon"}`, "minTuck"},
		{"too large", `{"manifestVersion":1,"description":"` + strings.Repeat("a", MaxSize) + `"}`, "larger than"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.in))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestAllProblemsReportedTogether(t *testing.T) {
	_, err := Parse([]byte(`{"manifestVersion":3,"name":"BAD","bin":["../x"]}`))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, want := range []string{"manifestVersion", "name", "bin"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}
