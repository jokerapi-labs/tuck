package provider

import (
	"net/http"
	"net/url"
	"testing"
)

func req(t *testing.T, raw string) *http.Request {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Request{URL: u, Header: http.Header{"Authorization": {"Bearer x"}, "Private-Token": {"y"}}}
}

func TestRedirectPolicy(t *testing.T) {
	first := req(t, "https://api.example.com/a")
	// Same host:port keeps credentials.
	same := req(t, "https://api.example.com/b")
	if err := RedirectPolicy(same, []*http.Request{first}); err != nil || same.Header.Get("Authorization") == "" {
		t.Errorf("same host should keep credentials: %v %v", err, same.Header)
	}
	// Different host strips them.
	other := req(t, "https://cdn.example.net/b")
	if err := RedirectPolicy(other, []*http.Request{first}); err != nil || other.Header.Get("Authorization") != "" || other.Header.Get("Private-Token") != "" {
		t.Errorf("other host must lose credentials: %v %v", err, other.Header)
	}
	// Same hostname, different port strips them too.
	port := req(t, "https://api.example.com:8443/b")
	RedirectPolicy(port, []*http.Request{first})
	if port.Header.Get("Authorization") != "" {
		t.Error("different port must lose credentials")
	}
	// https -> http is refused.
	if err := RedirectPolicy(req(t, "http://api.example.com/b"), []*http.Request{first}); err == nil {
		t.Error("downgrade must be refused")
	}
	// Redirect loops are capped.
	via := make([]*http.Request, 10)
	for i := range via {
		via[i] = first
	}
	if err := RedirectPolicy(req(t, "https://api.example.com/c"), via); err == nil {
		t.Error("too many redirects must fail")
	}
}

func TestStripQueryAndRedact(t *testing.T) {
	if got := StripQuery("https://h/p?token=abc#frag"); got != "https://h/p" {
		t.Errorf("%q", got)
	}
	e := Redact(&url2err{`Get "https://h/p?access_token=SECRET": dial tcp: refused`})
	if contains(e.Error(), "SECRET") {
		t.Errorf("query leaked: %v", e)
	}
}

type url2err struct{ s string }

func (e *url2err) Error() string { return e.s }

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
