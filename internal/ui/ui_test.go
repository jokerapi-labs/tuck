package ui

import (
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	secrets := []string{
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"github_pat_11ABCDEFG0abcdefghijklmnop_qrstuvwxyz",
		"glpat-abcdefghijklmnop",
		"gho_abcdefghijklmnopqrstuvwxyz012345",
	}
	for _, s := range secrets {
		out := Redact("failed with token " + s + " in request")
		if strings.Contains(out, s) {
			t.Errorf("secret leaked: %q", out)
		}
	}
	for _, in := range []string{
		"Authorization: Bearer abcdef0123456789abcdef",
		"PRIVATE-TOKEN: supersecretvalue123",
		"https://user:p4ssw0rd@github.com/a/b",
		"Bearer abcdefghijklmnop12345",
	} {
		out := Redact(in)
		for _, leak := range []string{"abcdef0123456789abcdef", "supersecretvalue123", "p4ssw0rd", "abcdefghijklmnop12345"} {
			if strings.Contains(out, leak) {
				t.Errorf("Redact(%q) leaked %q: %q", in, leak, out)
			}
		}
	}
	if got := Redact("plain message about owner/repo"); got != "plain message about owner/repo" {
		t.Errorf("clean text modified: %q", got)
	}
}
