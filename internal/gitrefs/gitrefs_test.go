package gitrefs

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const (
	shaA = "979ba22628bc9d8171f2cffca2bd5c90c9fc0a9e"
	shaB = "1111111111111111111111111111111111111111"
	shaC = "2222222222222222222222222222222222222222"
)

func server(t *testing.T, reply string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, ".git/git-upload-pack") {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Git-Protocol") != "version=2" {
			t.Errorf("missing Git-Protocol header")
		}
		if r.Header.Get("Authorization") != "" {
			t.Errorf("credentials must not be sent")
		}
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "ref-prefix refs/tags/v1") || !strings.Contains(string(b), "peel") {
			t.Errorf("request body missing prefix or peel: %q", b)
		}
		w.WriteHeader(status)
		io.WriteString(w, reply)
	}))
}

func line(s string) string { return pkt(s + "\n") }

func TestResolve(t *testing.T) {
	tests := []struct {
		name, reply string
		want        string
		wantErr     bool
	}{
		{"lightweight tag", line(shaA+" refs/tags/v1") + "0000", shaA, false},
		{"annotated tag peels to commit", line(shaB+" refs/tags/v1 peeled:"+shaC) + "0000", shaC, false},
		{"tag beats branch", line(shaB+" refs/heads/v1") + line(shaA+" refs/tags/v1") + "0000", shaA, false},
		{"branch fallback", line(shaB+" refs/heads/v1") + "0000", shaB, false},
		{"not found", "0000", "", true},
		{"other refs ignored", line(shaA+" refs/tags/v10") + "0000", "", true},
		{"server error line", pkt("ERR no such repo\n"), "", true},
		{"garbage", "zzzz", "", true},
		{"truncated", "0040abc", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := server(t, tc.reply, 200)
			defer srv.Close()
			got, err := Resolve(context.Background(), srv.Client(), srv.URL+"/o/r", "v1", "tuck-test")
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestResolveHTTPError(t *testing.T) {
	srv := server(t, "nope", 404)
	defer srv.Close()
	if _, err := Resolve(context.Background(), srv.Client(), srv.URL+"/o/r", "v1", "t"); err == nil {
		t.Fatal("expected error for HTTP 404")
	}
}

func TestResolveRejectsBadRef(t *testing.T) {
	if _, err := Resolve(context.Background(), http.DefaultClient, "http://x/o/r", "a b", "t"); err == nil {
		t.Fatal("whitespace ref must be rejected")
	}
}
