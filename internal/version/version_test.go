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

func TestInRange(t *testing.T) {
	cases := []struct {
		tag, rng string
		in, ok   bool
	}{
		{"v1.2.2", "< 1.2.3", true, true},
		{"v1.2.3", "< 1.2.3", false, true},
		{"1.0.4", ">= 1.0.0, < 1.0.5", true, true},
		{"0.9.0", ">= 1.0.0, < 1.0.5", false, true},
		{"2.0.0", "= 2.0.0", true, true},
		{"2.0.0", "2.0.0", true, true},
		{"v2.1.0-rc1", "< 2.1.0", true, true},
		{"tool@1.4.0", "<= 1.4.0", true, true},
		{"nightly", "< 1.0.0", false, false},
		{"1.0.0", "< banana", false, false},
		{"1.0.0", "", false, false},
	}
	for _, c := range cases {
		in, ok := InRange(c.tag, c.rng)
		if in != c.in || ok != c.ok {
			t.Errorf("InRange(%q, %q) = %v,%v want %v,%v", c.tag, c.rng, in, ok, c.in, c.ok)
		}
	}
}
