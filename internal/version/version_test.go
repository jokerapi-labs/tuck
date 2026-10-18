package version

import "testing"

func TestCompare(t *testing.T) {
	tests := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0},
		{"v1.2.3", "1.2.3", 0},
		{"1.2.3", "1.2.4", -1},
		{"1.10.0", "1.9.0", 1},
		{"2.0.0", "1.99.99", 1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0", "1.0.0-rc.1", 1},
		{"1.0.0-rc.2", "1.0.0-rc.10", -1},
		{"1.0.0-alpha", "1.0.0-beta", -1},
		{"1.0.0-1", "1.0.0-alpha", -1},
		{"1.0.0-alpha", "1.0.0-alpha.1", -1},
		{"1.2", "1.2.0", 0},
		{"1.0.0+build.1", "1.0.0+build.2", 0},
		{"nightly", "1.0.0", -1},
		{"1.0.0", "nightly", 1},
		{"nightly", "weekly", 0},
	}
	for _, tc := range tests {
		if got := Compare(Parse(tc.a), Parse(tc.b)); got != tc.want {
			t.Errorf("Compare(%q,%q)=%d want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestParseValidity(t *testing.T) {
	for _, s := range []string{"1", "1.2", "v1.2.3", "1.2.3-rc.1+b"} {
		if !Parse(s).Valid {
			t.Errorf("%q should be valid", s)
		}
	}
	for _, s := range []string{"", "latest", "1.2.3.4", "a.b.c", "v", "release-1"} {
		if Parse(s).Valid {
			t.Errorf("%q should be invalid", s)
		}
	}
}
