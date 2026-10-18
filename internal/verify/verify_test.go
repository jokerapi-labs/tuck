package verify

import (
	"errors"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/provider"
)

const h256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
const h512 = "cf83e1357eefb8bdf1542850d66d8007d620e4050b5715dc83f4a921d36ce9ce47d0d13c5d85f2b0ff8318d2877eec2f63b931bd47417a81a538327af927da3e"

func TestParse(t *testing.T) {
	tests := []struct {
		name, data, target string
		perFile            bool
		want               string
		wantErr            bool
	}{
		{"gnu two spaces", h256 + "  tool.tar.gz\n", "tool.tar.gz", false, h256, false},
		{"gnu star binary", h256 + " *tool.tar.gz\n", "tool.tar.gz", false, h256, false},
		{"gnu dot slash", h256 + "  ./dist/tool.tar.gz\n", "tool.tar.gz", false, h256, false},
		{"multi line", "aaaa  other\n" + h256 + "  tool.zip\n", "tool.zip", false, h256, false},
		{"crlf", h256 + "  tool.zip\r\n", "tool.zip", false, h256, false},
		{"uppercase hex", strings.ToUpper(h256) + "  t\n", "t", false, h256, false},
		{"bsd", "SHA256 (tool.zip) = " + h256 + "\n", "tool.zip", false, h256, false},
		{"bare per file", h256 + "\n", "tool.zip", true, h256, false},
		{"bare not per file", h256 + "\n", "tool.zip", false, "", true},
		{"sha512", h512 + "  t\n", "t", false, h512, false},
		{"missing name", h256 + "  other\n", "tool", false, "", true},
		{"comment lines", "# sums\n" + h256 + "  t\n", "t", false, h256, false},
		{"bad length", "abcd  t\n", "t", false, "", true},
		{"filename with space", h256 + "  my tool.zip\n", "my tool.zip", false, h256, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse([]byte(tc.data), tc.target, tc.perFile)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if err == nil && got.Hex != tc.want {
				t.Errorf("hex=%s want %s", got.Hex, tc.want)
			}
			if tc.wantErr && !errors.Is(err, ErrNoChecksum) && !strings.Contains(err.Error(), "malformed") && !strings.Contains(err.Error(), "unsupported") {
				t.Errorf("unexpected error kind: %v", err)
			}
		})
	}
}

func assets(names ...string) []provider.Asset {
	var out []provider.Asset
	for _, n := range names {
		out = append(out, provider.Asset{Name: n})
	}
	return out
}

func TestFindSource(t *testing.T) {
	tests := []struct {
		name    string
		assets  []provider.Asset
		target  string
		want    string
		perFile bool
		found   bool
	}{
		{"per-asset sha256", assets("t.tar.gz", "t.tar.gz.sha256", "checksums.txt"), "t.tar.gz", "t.tar.gz.sha256", true, true},
		{"checksums.txt", assets("t.tar.gz", "checksums.txt"), "t.tar.gz", "checksums.txt", false, true},
		{"goreleaser style", assets("t.tar.gz", "tool_1.0_checksums.txt"), "t.tar.gz", "tool_1.0_checksums.txt", false, true},
		{"SHA256SUMS", assets("t.tar.gz", "SHA256SUMS", "SHA256SUMS.sig"), "t.tar.gz", "SHA256SUMS", false, true},
		{"sha256sum.txt", assets("jq-linux-amd64", "sha256sum.txt"), "jq-linux-amd64", "sha256sum.txt", false, true},
		{"checksums.sha256", assets("t.zip", "checksums.sha256"), "t.zip", "checksums.sha256", false, true},
		{"prefers sha256 over sha512", assets("t.zip", "SHA512SUMS", "SHA256SUMS"), "t.zip", "SHA256SUMS", false, true},
		{"none", assets("t.zip", "t.zip.sig"), "t.zip", "", false, false},
		{"signature is not a checksum", assets("t.zip", "checksums.txt.sig"), "t.zip", "", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FindSource(tc.assets, tc.target)
			if ok != tc.found {
				t.Fatalf("found=%v want %v", ok, tc.found)
			}
			if ok && (got.Asset.Name != tc.want || got.PerFile != tc.perFile) {
				t.Errorf("got %q perFile=%v, want %q perFile=%v", got.Asset.Name, got.PerFile, tc.want, tc.perFile)
			}
		})
	}
}

func TestCheck(t *testing.T) {
	want := Checksum{Algo: SHA256, Hex: h256}
	if err := Check(strings.NewReader(""), "empty", want); err != nil {
		t.Fatalf("empty file hash should match: %v", err)
	}
	err := Check(strings.NewReader("x"), "x", want)
	var mm *MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("want MismatchError, got %v", err)
	}
}

func TestParseDigest(t *testing.T) {
	good := strings.Repeat("ab", 32)
	if c, err := ParseDigest("SHA256:" + good); err != nil || c.Algo != SHA256 || c.Hex != good {
		t.Fatalf("ParseDigest = %+v, %v", c, err)
	}
	for _, s := range []string{"", good, "sha256:", "sha256:../../x", "sha256:" + good[:62], "sha256:" + good + "00",
		"md5:" + good[:32], "sha256:" + strings.Repeat("zz", 32), "sha512:" + good} {
		if _, err := ParseDigest(s); err == nil {
			t.Errorf("ParseDigest(%q) accepted", s)
		}
	}
}
