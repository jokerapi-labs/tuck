package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxJSON bounds API responses so a hostile server can't exhaust memory.
const maxJSON = 32 << 20

// HTTP is a small helper shared by provider implementations.
type HTTP struct {
	Client *http.Client
	Auth   func(req *http.Request) // adds credentials; must only act on trusted hosts
	Agent  string
	Accept string
}

// Do issues a GET and returns the response for 2xx; otherwise a typed error.
// Error messages never contain request headers or tokens.
func (h *HTTP) Do(ctx context.Context, url, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if accept == "" {
		accept = h.Accept
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	req.Header.Set("User-Agent", h.Agent)
	if h.Auth != nil {
		h.Auth(req)
	}
	resp, err := h.Client.Do(req)
	if err != nil {
		return nil, Redact(err)
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return nil, StatusError(resp, url)
}

// JSON GETs url and decodes the body into v.
func (h *HTTP) JSON(ctx context.Context, url string, v any) error {
	resp, err := h.Do(ctx, url, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(io.LimitReader(resp.Body, maxJSON)).Decode(v)
}

// Bytes GETs url and returns the (bounded) body.
func (h *HTTP) Bytes(ctx context.Context, url, accept string) ([]byte, error) {
	resp, err := h.Do(ctx, url, accept)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, maxJSON))
}

// StatusError maps an HTTP status to a typed error.
func StatusError(resp *http.Response, url string) error {
	switch resp.StatusCode {
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, StripQuery(url))
	case http.StatusUnauthorized:
		return fmt.Errorf("%w (HTTP 401): credentials missing or invalid", ErrUnauthorized)
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.StatusCode == http.StatusTooManyRequests {
			return &RateLimitError{Reset: parseReset(resp.Header.Get("X-RateLimit-Reset"))}
		}
		return fmt.Errorf("%w (HTTP 403): token lacks access or the resource is restricted", ErrUnauthorized)
	}
	return fmt.Errorf("unexpected HTTP %d from %s", resp.StatusCode, StripQuery(url))
}

// StripQuery drops the query string so tokens in URLs never reach error text.
func StripQuery(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		return u[:i]
	}
	return u
}

// Redact removes URL query strings from transport errors.
func Redact(err error) error {
	msg := err.Error()
	if i := strings.Index(msg, "?"); i >= 0 {
		if j := strings.IndexAny(msg[i:], "\" "); j >= 0 {
			msg = msg[:i] + msg[i+j:]
		} else {
			msg = msg[:i]
		}
	}
	return fmt.Errorf("%s", msg)
}

// RedirectPolicy is the http.Client CheckRedirect used for all Tuck traffic. It
// caps redirects, refuses an https to http downgrade, and strips credentials
// whenever the redirect leaves the original host:port (Go's default compares
// hostnames only, so a different port on the same host would keep them).
func RedirectPolicy(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("too many redirects")
	}
	first := via[0]
	if first.URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("refusing redirect from https to http")
	}
	if req.URL.Host != first.URL.Host {
		req.Header.Del("Authorization")
		req.Header.Del("Private-Token")
		req.Header.Del("PRIVATE-TOKEN")
	}
	return nil
}
