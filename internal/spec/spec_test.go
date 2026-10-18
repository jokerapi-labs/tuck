package spec

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseValid(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want Spec
		norm string // expected String(); defaults to in
	}{
		// bare owner/repo
		{"short", "sharkdp/bat", Spec{Kind: KindShort, Path: []string{"sharkdp", "bat"}}, ""},
		{"short version", "sharkdp/bat@0.24.0", Spec{Kind: KindShort, Path: []string{"sharkdp", "bat"}, Ref: Ref{RefTag, "0.24.0"}}, ""},
		{"short v-prefixed", "BurntSushi/ripgrep@v14.1.0", Spec{Kind: KindShort, Path: []string{"BurntSushi", "ripgrep"}, Ref: Ref{RefTag, "v14.1.0"}}, ""},
		{"short latest", "sharkdp/fd@latest", Spec{Kind: KindShort, Path: []string{"sharkdp", "fd"}, Ref: Ref{Kind: RefLatest}}, ""},
		{"short commit", "owner/repo@#A1B2C3D", Spec{Kind: KindShort, Path: []string{"owner", "repo"}, Ref: Ref{RefCommit, "a1b2c3d"}}, "owner/repo@#a1b2c3d"},
		{"short full sha", "owner/repo@#0123456789abcdef0123456789abcdef01234567", Spec{Kind: KindShort, Path: []string{"owner", "repo"}, Ref: Ref{RefCommit, "0123456789abcdef0123456789abcdef01234567"}}, ""},
		{"short dots dashes underscores", "my-org/my_tool.rs", Spec{Kind: KindShort, Path: []string{"my-org", "my_tool.rs"}}, ""},
		{"short strips .git", "owner/repo.git", Spec{Kind: KindShort, Path: []string{"owner", "repo"}}, "owner/repo"},
		{"short leading underscore owner", "_owner/repo", Spec{Kind: KindShort, Path: []string{"_owner", "repo"}}, ""},
		{"prerelease", "o/r@1.0.0-rc.1", Spec{Kind: KindShort, Path: []string{"o", "r"}, Ref: Ref{RefTag, "1.0.0-rc.1"}}, ""},
		{"build metadata", "o/r@1.0.0+build.5", Spec{Kind: KindShort, Path: []string{"o", "r"}, Ref: Ref{RefTag, "1.0.0+build.5"}}, ""},
		{"slash in tag", "o/r@release/1.0", Spec{Kind: KindShort, Path: []string{"o", "r"}, Ref: Ref{RefTag, "release/1.0"}}, ""},
		{"monorepo tag with at", "o/r@pkg@1.2.0", Spec{Kind: KindShort, Path: []string{"o", "r"}, Ref: Ref{RefTag, "pkg@1.2.0"}}, ""},
		// prefixed
		{"gh", "gh:sharkdp/bat", Spec{Kind: KindPrefixed, Host: "gh", Path: []string{"sharkdp", "bat"}}, ""},
		{"gh version", "gh:sharkdp/bat@0.24.0", Spec{Kind: KindPrefixed, Host: "gh", Path: []string{"sharkdp", "bat"}, Ref: Ref{RefTag, "0.24.0"}}, ""},
		{"gl", "gl:group/repo", Spec{Kind: KindPrefixed, Host: "gl", Path: []string{"group", "repo"}}, ""},
		{"gl subgroups", "gl:group/sub/deeper/repo@1.2", Spec{Kind: KindPrefixed, Host: "gl", Path: []string{"group", "sub", "deeper", "repo"}, Ref: Ref{RefTag, "1.2"}}, ""},
		{"alias", "work:team/tool", Spec{Kind: KindPrefixed, Host: "work", Path: []string{"team", "tool"}}, ""},
		{"alias with dash and digit", "my-forge2:a/b", Spec{Kind: KindPrefixed, Host: "my-forge2", Path: []string{"a", "b"}}, ""},
		{"alias subgroup commit", "work:a/b/c@#abcdef1", Spec{Kind: KindPrefixed, Host: "work", Path: []string{"a", "b", "c"}, Ref: Ref{RefCommit, "abcdef1"}}, ""},
		{"codeberg", "codeberg:user/proj", Spec{Kind: KindPrefixed, Host: "codeberg", Path: []string{"user", "proj"}}, ""},
		{"prefixed strips .git", "gl:g/r.git", Spec{Kind: KindPrefixed, Host: "gl", Path: []string{"g", "r"}}, "gl:g/r"},
		// URLs
		{"https url", "https://git.example.com/team/tool.git", Spec{Kind: KindURL, URL: "https://git.example.com/team/tool", Path: []string{"team", "tool"}}, "https://git.example.com/team/tool"},
		{"https url ref", "https://git.example.com/team/tool.git@v2", Spec{Kind: KindURL, URL: "https://git.example.com/team/tool", Path: []string{"team", "tool"}, Ref: Ref{RefTag, "v2"}}, "https://git.example.com/team/tool@v2"},
		{"https url no .git", "https://github.com/sharkdp/bat", Spec{Kind: KindURL, URL: "https://github.com/sharkdp/bat", Path: []string{"sharkdp", "bat"}}, ""},
		{"https url trailing slash", "https://github.com/sharkdp/bat/", Spec{Kind: KindURL, URL: "https://github.com/sharkdp/bat", Path: []string{"sharkdp", "bat"}}, "https://github.com/sharkdp/bat"},
		{"https url port", "https://git.internal:8443/a/b@1.0", Spec{Kind: KindURL, URL: "https://git.internal:8443/a/b", Path: []string{"a", "b"}, Ref: Ref{RefTag, "1.0"}}, ""},
		{"https gitlab subgroups", "https://gitlab.com/g/s/r", Spec{Kind: KindURL, URL: "https://gitlab.com/g/s/r", Path: []string{"g", "s", "r"}}, ""},
		{"https url path prefix", "https://host/gitlab/g/r", Spec{Kind: KindURL, URL: "https://host/gitlab/g/r", Path: []string{"gitlab", "g", "r"}}, ""},
		{"http url parses (policy rejects later)", "http://git.internal/a/b", Spec{Kind: KindURL, URL: "http://git.internal/a/b", Path: []string{"a", "b"}}, ""},
		{"uppercase scheme", "HTTPS://github.com/a/b", Spec{Kind: KindURL, URL: "https://github.com/a/b", Path: []string{"a", "b"}}, "https://github.com/a/b"},
		{"ssh url", "ssh://git@github.com/a/b.git", Spec{Kind: KindURL, URL: "ssh://git@github.com/a/b", Path: []string{"a", "b"}}, "ssh://git@github.com/a/b"},
		{"ssh url ref (userinfo not a ref)", "ssh://git@github.com/a/b@v1", Spec{Kind: KindURL, URL: "ssh://git@github.com/a/b", Path: []string{"a", "b"}, Ref: Ref{RefTag, "v1"}}, ""},
		{"scp like", "git@github.com:a/b.git", Spec{Kind: KindURL, URL: "git@github.com:a/b", Path: []string{"a", "b"}}, "git@github.com:a/b"},
		{"scp like ref", "git@gitlab.com:g/s/r@v1.2", Spec{Kind: KindURL, URL: "git@gitlab.com:g/s/r", Path: []string{"g", "s", "r"}, Ref: Ref{RefTag, "v1.2"}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.in)
			if err != nil {
				t.Fatalf("Parse(%q) error: %v", tc.in, err)
			}
			tc.want.Raw = tc.in
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Parse(%q)\n got  %+v\n want %+v", tc.in, got, tc.want)
			}
			norm := tc.norm
			if norm == "" {
				norm = tc.in
			}
			if s := got.String(); s != norm {
				t.Errorf("String() = %q, want %q", s, norm)
			}
			// Normalized form must be a fixed point.
			again, err := Parse(got.String())
			if err != nil {
				t.Fatalf("re-parse of %q failed: %v", got.String(), err)
			}
			if again.String() != got.String() {
				t.Errorf("String not idempotent: %q -> %q", got.String(), again.String())
			}
		})
	}
}

func TestParseInvalid(t *testing.T) {
	tests := []struct {
		name, in, wantSub string
	}{
		{"empty", "", "empty"},
		{"whitespace", "owner/repo ", "whitespace"},
		{"inner space", "own er/repo", "whitespace"},
		{"newline", "owner/repo\n", "whitespace"},
		{"nul", "owner/repo\x00", "whitespace"},
		{"bare name", "ripgrep", "owner/repo"},
		{"bare three segments", "a/b/c", "owner/repo"},
		{"bare leading slash", "/a/b", "empty path segment"},
		{"bare trailing slash", "a/b/", "empty path segment"},
		{"double slash", "a//b", "empty path segment"},
		{"dot segment", "a/.", "not allowed"},
		{"dotdot segment", "../repo", "not allowed"},
		{"traversal", "a/../b", "not allowed"},
		{"leading dash segment", "-flag/repo", "invalid path segment"},
		{"option injection", "owner/--upload-pack=x", "invalid path segment"},
		{"bad char in segment", "own$er/repo", "invalid path segment"},
		{"backslash", `owner\repo`, "invalid path segment"},
		{"empty ref", "a/b@", "empty ref"},
		{"hash only commit", "a/b@#", "7-40 hex"},
		{"short commit", "a/b@#abc12", "7-40 hex"},
		{"non-hex commit", "a/b@#xyzxyzx", "7-40 hex"},
		{"long commit", "a/b@#" + strings.Repeat("a", 41), "7-40 hex"},
		{"ref with dotdot", "a/b@1..2", "invalid version"},
		{"ref leading dash", "a/b@-v", "invalid version"},
		{"ref leading at", "a/b@@scope/pkg@1", "invalid version"},
		{"ref reflog syntax", "a/b@x@{1}", "invalid version"},
		{"ref trailing slash", "a/b@rel/", "invalid version"},
		{"ref .lock suffix", "a/b@v1.lock", "invalid version"},
		{"ref bad chars", "a/b@v1~2", "invalid version"},
		{"missing path after prefix", "gh:", "missing repository path"},
		{"gh one segment", "gh:owner", "at least owner/repo"},
		{"gh three segments", "gh:a/b/c", "exactly owner/repo"},
		{"prefix uppercase", "GH:a/b", "invalid host prefix"},
		{"prefix single letter (drive letter)", "c:/users/a", "invalid host prefix"},
		{"prefix starts with digit", "1abc:a/b", "invalid host prefix"},
		{"scheme-like without slashes", "https:a/b", "URL scheme"},
		{"git without slashes", "git:a/b", "URL scheme"},
		{"unsupported scheme", "ftp://host/a/b", "unsupported URL scheme"},
		{"file scheme", "file:///etc/passwd", "unsupported URL scheme"},
		{"url no path", "https://github.com", "no repository path"},
		{"url no host", "https:///a/b", "no host"},
		{"url one segment", "https://github.com/onlyone", "at least owner/repo"},
		{"url with password", "https://user:pw@github.com/a/b", "credentials"},
		{"url with token user", "https://tok@github.com/a/b", "credentials"},
		{"ssh url with password", "ssh://git:hunter2@github.com/a/b", "credentials"},
		{"url query", "https://github.com/a/b?x=1", "query or fragment"},
		{"url fragment", "https://github.com/a/b#frag", "query or fragment"},
		{"url traversal", "https://github.com/a/../b", "not allowed"},
		{"scp one segment", "git@github.com:onlyone", "at least owner/repo"},
		{"scp traversal", "git@github.com:a/../b", "not allowed"},
		{"just colon", ":", "invalid host prefix"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Parse(tc.in)
			if err == nil {
				t.Fatalf("Parse(%q) = %+v, want error containing %q", tc.in, got, tc.wantSub)
			}
			if _, ok := err.(*Error); !ok {
				t.Errorf("error type = %T, want *Error", err)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("Parse(%q) error = %q, want substring %q", tc.in, err, tc.wantSub)
			}
		})
	}
}

func TestIsReservedAlias(t *testing.T) {
	for _, n := range []string{"gh", "gl", "bb", "gitea", "codeberg", "https", "ssh", "git", "file"} {
		if !IsReservedAlias(n) {
			t.Errorf("%q should be reserved", n)
		}
	}
	for _, n := range []string{"work", "forge", "acme"} {
		if IsReservedAlias(n) {
			t.Errorf("%q should not be reserved", n)
		}
	}
}

// FuzzParse checks that Parse never panics and that every accepted spec
// round-trips to a fixed point.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"a/b", "gh:a/b@1", "gl:g/s/r@#abcdef1", "https://h/a/b.git@v1", "git@h:a/b", "ssh://git@h/a/b@x@y",
		"", "@", ":", "//", "a/b@@", "x:y@z:w",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		sp, err := Parse(in)
		if err != nil {
			return
		}
		n := sp.String()
		sp2, err := Parse(n)
		if err != nil {
			t.Fatalf("accepted %q but normalized %q fails: %v", in, n, err)
		}
		if sp2.String() != n {
			t.Fatalf("not a fixed point: %q -> %q -> %q", in, n, sp2.String())
		}
		for _, seg := range sp.Path {
			if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, "-") {
				t.Fatalf("unsafe segment %q accepted from %q", seg, in)
			}
		}
	})
}
