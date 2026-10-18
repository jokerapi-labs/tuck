// Package auth stores and retrieves host credentials.
//
// A credential is only ever used for the host URL it is scoped to. Tokens are
// looked up most specific first:
//
//  1. the alias's own environment variable (tokenEnv in the user's config)
//  2. a token stored for the alias with `tuck auth login <alias>`
//  3. TUCK_TOKEN_<HOST>, e.g. TUCK_TOKEN_GITLAB_COMPANY_COM
//  4. the provider's well-known variables, for github.com and gitlab.com only
//  5. a token stored for the host URL with `tuck auth login <url>`
//
// Tokens are never written to config files, state, lockfiles or logs.
package auth

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
)

const service = "tuck"

// Source says where a token came from, for `tuck auth status`. It never
// contains the token.
type Source string

// SourceNone means no token was found.
const SourceNone Source = ""

// Store abstracts the keychain so tests can avoid the real one.
type Store interface {
	Get(account string) (string, error)
	Set(account, token string) error
	Delete(account string) error
}

// Keychain is the OS credential store (macOS Keychain, Windows Credential
// Manager, Secret Service on Linux).
type Keychain struct{}

func (Keychain) Get(account string) (string, error) {
	t, err := keyring.Get(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return t, err
}
func (Keychain) Set(account, token string) error { return keyring.Set(service, account, token) }
func (Keychain) Delete(account string) error {
	err := keyring.Delete(service, account)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// Ref identifies whose credentials to use: the host URL always, plus the
// alias and its token variable when the host was reached through an alias.
type Ref struct {
	URL      string
	Alias    string
	TokenEnv string
}

// Manager resolves tokens for hosts.
type Manager struct {
	Store Store
	Env   func(string) string
}

// New returns a Manager backed by the OS keychain and process environment.
func New() *Manager { return &Manager{Store: Keychain{}, Env: os.Getenv} }

// AliasAccount is the keychain account for an alias. It includes the URL,
// so re-pointing an alias at another host never reuses its old token.
func AliasAccount(alias, hostURL string) string { return hostURL + "#" + alias }

// HostEnvName is the TUCK_TOKEN_<HOST> variable for a host URL.
func HostEnvName(hostURL string) string {
	host := hostURL
	if u, err := url.Parse(hostURL); err == nil && u.Hostname() != "" {
		host = u.Hostname()
	}
	return "TUCK_TOKEN_" + strings.NewReplacer(".", "_", "-", "_").Replace(strings.ToUpper(host))
}

func hostname(hostURL string) string {
	if u, err := url.Parse(hostURL); err == nil {
		return strings.ToLower(u.Host)
	}
	return ""
}

// wellKnown lists provider variables, honored only for the public hosts
// they are meant for.
func wellKnown(hostURL string) []string {
	switch hostname(hostURL) {
	case "github.com":
		return []string{"GH_TOKEN", "GITHUB_TOKEN"}
	case "gitlab.com":
		return []string{"GITLAB_TOKEN"}
	case "codeberg.org":
		return []string{"CODEBERG_TOKEN"}
	}
	return nil
}

// Token returns the token for r and where it came from.
func (m *Manager) Token(r Ref) (string, Source) {
	env := func(n string) (string, bool) {
		if n == "" || m.Env == nil {
			return "", false
		}
		v := strings.TrimSpace(m.Env(n))
		return v, v != ""
	}
	kc := func(account string) (string, bool) {
		if m.Store == nil {
			return "", false
		}
		t, err := m.Store.Get(account)
		return t, err == nil && t != ""
	}
	if v, ok := env(r.TokenEnv); ok {
		return v, Source("env " + r.TokenEnv)
	}
	if r.Alias != "" {
		if t, ok := kc(AliasAccount(r.Alias, r.URL)); ok {
			return t, Source("keychain (" + r.Alias + ")")
		}
	}
	if n := HostEnvName(r.URL); n != "" {
		if v, ok := env(n); ok {
			return v, Source("env " + n)
		}
	}
	for _, n := range wellKnown(r.URL) {
		if v, ok := env(n); ok {
			return v, Source("env " + n)
		}
	}
	if t, ok := kc(r.URL); ok {
		return t, Source("keychain (" + r.URL + ")")
	}
	return "", SourceNone
}

// Save stores a token for an alias, or for the host URL when alias is empty.
func (m *Manager) Save(r Ref, token string) error {
	return m.Store.Set(account(r), strings.TrimSpace(token))
}

// Remove deletes the token stored for an alias (or for the URL when alias is
// empty). Missing entries are not an error.
func (m *Manager) Remove(r Ref) error { return m.Store.Delete(account(r)) }

// HasHostToken reports whether a URL-scoped token is stored.
func (m *Manager) HasHostToken(hostURL string) bool {
	if m.Store == nil {
		return false
	}
	t, err := m.Store.Get(hostURL)
	return err == nil && t != ""
}

func account(r Ref) string {
	if r.Alias != "" {
		return AliasAccount(r.Alias, r.URL)
	}
	return r.URL
}
