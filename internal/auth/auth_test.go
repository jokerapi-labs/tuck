package auth

import (
	"strings"
	"testing"
)

type mem map[string]string

func (m mem) Get(h string) (string, error) { return m[h], nil }
func (m mem) Set(h, t string) error        { m[h] = t; return nil }
func (m mem) Delete(h string) error        { delete(m, h); return nil }

func manager(env map[string]string, store mem) *Manager {
	return &Manager{Store: store, Env: func(k string) string { return env[k] }}
}

const gh = "https://github.com"

func TestPrecedenceAndSources(t *testing.T) {
	store := mem{gh: "host-keychain"}
	env := map[string]string{}
	m := manager(env, store)
	ref := Ref{URL: gh, Alias: "gh"}

	step := func(want, wantSrc string) {
		t.Helper()
		tok, src := m.Token(ref)
		if tok != want || !strings.Contains(string(src), wantSrc) {
			t.Errorf("got %q from %q, want %q from %q", tok, src, want, wantSrc)
		}
		if strings.Contains(string(src), tok) && tok != "" {
			t.Errorf("source %q leaks the token", src)
		}
	}
	step("host-keychain", "keychain (https://github.com)")
	env["GITHUB_TOKEN"] = "generic"
	step("generic", "env GITHUB_TOKEN")
	env["GH_TOKEN"] = "gh-cli"
	step("gh-cli", "env GH_TOKEN")
	env["TUCK_TOKEN_GITHUB_COM"] = "host-env"
	step("host-env", "env TUCK_TOKEN_GITHUB_COM")
	store[AliasAccount("gh", gh)] = "alias-keychain"
	step("alias-keychain", "keychain (gh)")
	env["WORK_TOKEN"] = "alias-env"
	ref.TokenEnv = "WORK_TOKEN"
	step("alias-env", "env WORK_TOKEN")

	if tok, src := m.Token(Ref{URL: "https://nowhere.example"}); tok != "" || src != SourceNone {
		t.Errorf("%q %q", tok, src)
	}
}

// Two aliases for github.com (personal and work accounts) keep separate tokens.
func TestAliasesOnSameHostAreIsolated(t *testing.T) {
	store := mem{}
	m := manager(map[string]string{}, store)
	if err := m.Save(Ref{URL: gh, Alias: "gh"}, "personal"); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(Ref{URL: gh, Alias: "work"}, "work-token"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := m.Token(Ref{URL: gh, Alias: "gh"}); tok != "personal" {
		t.Errorf("gh got %q", tok)
	}
	if tok, _ := m.Token(Ref{URL: gh, Alias: "work"}); tok != "work-token" {
		t.Errorf("work got %q", tok)
	}
	// A URL-only lookup (one-off host) gets neither alias's token.
	if tok, _ := m.Token(Ref{URL: gh}); tok != "" {
		t.Errorf("one-off lookup must not borrow an alias token: %q", tok)
	}
}

// Re-pointing an alias at another host must not carry its token along.
func TestAliasTokenBoundToURL(t *testing.T) {
	store := mem{}
	m := manager(nil, store)
	m.Save(Ref{URL: "https://gitlab.corp.example", Alias: "work"}, "corp-secret")
	if tok, _ := m.Token(Ref{URL: "https://evil.example", Alias: "work"}); tok != "" {
		t.Errorf("token followed the alias to another host: %q", tok)
	}
}

func TestEnvDoesNotCrossHosts(t *testing.T) {
	env := map[string]string{"GITHUB_TOKEN": "gh-secret", "GITLAB_TOKEN": "gl-secret", "GH_TOKEN": "x"}
	m := manager(env, mem{})
	for _, u := range []string{"https://gitlab.company.com", "https://ghe.company.com", "https://github.com.evil.example", "https://evil.example"} {
		if tok, _ := m.Token(Ref{URL: u, Alias: "work"}); tok != "" {
			t.Errorf("%s got a well-known token %q", u, tok)
		}
	}
	env["TUCK_TOKEN_GITLAB_COMPANY_COM"] = "corp"
	if tok, _ := m.Token(Ref{URL: "https://gitlab.company.com"}); tok != "corp" {
		t.Errorf("%q", tok)
	}
}

func TestSaveRemove(t *testing.T) {
	store := mem{}
	m := manager(nil, store)
	r := Ref{URL: "https://h.example", Alias: "h"}
	if err := m.Save(r, "  tok \n"); err != nil {
		t.Fatal(err)
	}
	if store[AliasAccount("h", "https://h.example")] != "tok" {
		t.Errorf("token not stored trimmed under the alias account: %v", store)
	}
	m.Remove(r)
	if len(store) != 0 {
		t.Errorf("not removed: %v", store)
	}
	m.Save(Ref{URL: "https://h.example"}, "hosttok")
	if !m.HasHostToken("https://h.example") {
		t.Error("URL-scoped token missing")
	}
}

func TestHostEnvName(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com":           "TUCK_TOKEN_GITHUB_COM",
		"https://git-lab.corp.io:8443": "TUCK_TOKEN_GIT_LAB_CORP_IO",
		"https://corp.example/gitlab":  "TUCK_TOKEN_CORP_EXAMPLE",
	} {
		if got := HostEnvName(in); got != want {
			t.Errorf("%s: %s want %s", in, got, want)
		}
	}
}
