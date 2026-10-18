// Package auth stores and retrieves host credentials.
//
// Tokens are looked up in this order: a host-specific environment variable,
// a well-known provider variable, then the OS keychain. Tokens are never
// written to config files or logs.
package auth

import (
	"errors"
	"net/url"
	"os"
	"strings"

	"github.com/zalando/go-keyring"
)

const service = "tuck"

// Source says where a token came from, for `tuck auth status`.
type Source string

const (
	SourceNone     Source = ""
	SourceEnv      Source = "environment"
	SourceKeychain Source = "keychain"
)

// Store abstracts the keychain so tests can avoid the real one.
type Store interface {
	Get(host string) (string, error)
	Set(host, token string) error
	Delete(host string) error
}

// Keychain is the OS credential store.
type Keychain struct{}

func (Keychain) Get(host string) (string, error) {
	t, err := keyring.Get(service, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", nil
	}
	return t, err
}
func (Keychain) Set(host, token string) error { return keyring.Set(service, host, token) }
func (Keychain) Delete(host string) error {
	err := keyring.Delete(service, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// Manager resolves tokens for hosts.
type Manager struct {
	Store Store
	Env   func(string) string
}

// New returns a Manager backed by the OS keychain and process environment.
func New() *Manager { return &Manager{Store: Keychain{}, Env: os.Getenv} }

// envNames lists the environment variables consulted for a host URL, most
// specific first.
func envNames(hostURL, hostType string) []string {
	u, err := url.Parse(hostURL)
	host := hostURL
	if err == nil && u.Host != "" {
		host = u.Hostname()
	}
	key := strings.NewReplacer(".", "_", "-", "_", ":", "_").Replace(strings.ToUpper(host))
	names := []string{"TUCK_TOKEN_" + key}
	switch {
	case host == "github.com":
		names = append(names, "TUCK_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN")
	case host == "gitlab.com":
		names = append(names, "TUCK_GITLAB_TOKEN", "GITLAB_TOKEN")
	}
	return names
}

// Token returns the token for a host URL and where it came from.
func (m *Manager) Token(hostURL, hostType string) (string, Source) {
	for _, n := range envNames(hostURL, hostType) {
		if v := strings.TrimSpace(m.Env(n)); v != "" {
			return v, SourceEnv
		}
	}
	if m.Store != nil {
		if t, err := m.Store.Get(hostURL); err == nil && t != "" {
			return t, SourceKeychain
		}
	}
	return "", SourceNone
}

// Save stores a token in the keychain.
func (m *Manager) Save(hostURL, token string) error {
	return m.Store.Set(hostURL, strings.TrimSpace(token))
}

// Remove deletes a stored token.
func (m *Manager) Remove(hostURL string) error { return m.Store.Delete(hostURL) }
