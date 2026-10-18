package auth

import "testing"

type mem map[string]string

func (m mem) Get(h string) (string, error) { return m[h], nil }
func (m mem) Set(h, t string) error        { m[h] = t; return nil }
func (m mem) Delete(h string) error        { delete(m, h); return nil }

func manager(env map[string]string, store mem) *Manager {
	return &Manager{Store: store, Env: func(k string) string { return env[k] }}
}

func TestPrecedenceAndSources(t *testing.T) {
	store := mem{"https://github.com": "from-keychain"}
	env := map[string]string{}
	m := manager(env, store)

	if tok, src := m.Token("https://github.com", "github"); tok != "from-keychain" || src != SourceKeychain {
		t.Errorf("%q %q", tok, src)
	}
	env["GITHUB_TOKEN"] = "generic"
	if tok, src := m.Token("https://github.com", "github"); tok != "generic" || src != SourceEnv {
		t.Errorf("env should beat keychain: %q %q", tok, src)
	}
	env["GH_TOKEN"] = "gh-cli"
	if tok, _ := m.Token("https://github.com", "github"); tok != "gh-cli" {
		t.Errorf("GH_TOKEN should beat GITHUB_TOKEN: %q", tok)
	}
	env["TUCK_TOKEN_GITHUB_COM"] = "specific"
	if tok, _ := m.Token("https://github.com", "github"); tok != "specific" {
		t.Errorf("host-specific variable should win: %q", tok)
	}
	if tok, src := m.Token("https://nowhere.example", "gitlab"); tok != "" || src != SourceNone {
		t.Errorf("%q %q", tok, src)
	}
}

func TestEnvDoesNotCrossHosts(t *testing.T) {
	env := map[string]string{"GITHUB_TOKEN": "gh-secret", "GITLAB_TOKEN": "gl-secret"}
	m := manager(env, mem{})
	if tok, _ := m.Token("https://gitlab.company.com", "gitlab"); tok != "" {
		t.Errorf("GITLAB_TOKEN must only apply to gitlab.com, not a self-hosted instance: %q", tok)
	}
	if tok, _ := m.Token("https://ghe.company.com", "github"); tok != "" {
		t.Errorf("GITHUB_TOKEN must only apply to github.com: %q", tok)
	}
	env["TUCK_TOKEN_GITLAB_COMPANY_COM"] = "corp"
	if tok, _ := m.Token("https://gitlab.company.com", "gitlab"); tok != "corp" {
		t.Errorf("%q", tok)
	}
}

func TestSaveRemove(t *testing.T) {
	store := mem{}
	m := manager(nil, store)
	if err := m.Save("https://h.example", "  tok \n"); err != nil {
		t.Fatal(err)
	}
	if store["https://h.example"] != "tok" {
		t.Errorf("token not trimmed: %q", store["https://h.example"])
	}
	m.Remove("https://h.example")
	if _, ok := store["https://h.example"]; ok {
		t.Error("not removed")
	}
}
