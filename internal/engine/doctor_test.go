package engine

import (
	"strings"
	"testing"
)

func TestRateLimitCheck(t *testing.T) {
	cases := []struct {
		rem, lim, reset string
		status          string
		detail, fix     []string // substrings that must appear
	}{
		{"55", "60", "", "ok", []string{"55 of 60 anonymous"}, []string{"tuck auth login gh"}},
		{"10", "60", "", "ok", []string{"10 of 60"}, nil},
		{"9", "60", "1796498394", "warn", []string{"9 of 60", "resets at"}, []string{"tuck auth login gh"}},
		{"0", "60", "1796498394", "warn", []string{"0 of 60"}, []string{"will fail until the reset", "GH_TOKEN"}},
		{"4900", "5000", "", "ok", []string{"4900 of 5000 API"}, nil},
		{"499", "5000", "", "warn", []string{"499 of 5000"}, []string{"share this limit"}},
		{"0", "5000", "x", "warn", []string{"0 of 5000"}, nil},
		{"", "", "", "ok", []string{"github reachable"}, nil},
		{"abc", "60", "", "ok", []string{"github reachable"}, nil},
	}
	for _, c := range cases {
		status, detail, fix := rateLimitCheck(c.rem, c.lim, c.reset)
		if status != c.status {
			t.Errorf("rateLimitCheck(%q, %q) status = %q, want %q (%s)", c.rem, c.lim, status, c.status, detail)
		}
		for _, s := range c.detail {
			if !strings.Contains(detail, s) {
				t.Errorf("rateLimitCheck(%q, %q) detail %q lacks %q", c.rem, c.lim, detail, s)
			}
		}
		for _, s := range c.fix {
			if !strings.Contains(fix, s) {
				t.Errorf("rateLimitCheck(%q, %q) fix %q lacks %q", c.rem, c.lim, fix, s)
			}
		}
	}
}
