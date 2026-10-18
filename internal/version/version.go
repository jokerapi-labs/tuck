// Package version compares release tags. Tags that are not semver are
// ordered after nothing: they never compare as newer than a semver tag.
package version

import (
	"strconv"
	"strings"
)

// V is a parsed version tag.
type V struct {
	Raw   string
	Major int
	Minor int
	Patch int
	Pre   string
	Valid bool // false when the tag is not semver-like
}

// Parse accepts "1.2.3", "v1.2.3", "1.2", "1.2.3-rc.1", "1.2.3+build".
func Parse(tag string) V {
	v := V{Raw: tag}
	s := strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	if i := strings.Index(s, "+"); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "-"); i >= 0 {
		v.Pre = s[i+1:]
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 1 || len(parts) > 3 {
		return v
	}
	nums := [3]int{}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v
		}
		nums[i] = n
	}
	v.Major, v.Minor, v.Patch, v.Valid = nums[0], nums[1], nums[2], true
	return v
}

// Compare returns -1, 0, 1. Invalid versions sort below valid ones; two
// invalid versions compare equal (callers fall back to publish order).
func Compare(a, b V) int {
	switch {
	case !a.Valid && !b.Valid:
		return 0
	case !a.Valid:
		return -1
	case !b.Valid:
		return 1
	}
	for _, d := range [][2]int{{a.Major, b.Major}, {a.Minor, b.Minor}, {a.Patch, b.Patch}} {
		if d[0] != d[1] {
			if d[0] < d[1] {
				return -1
			}
			return 1
		}
	}
	switch {
	case a.Pre == b.Pre:
		return 0
	case a.Pre == "":
		return 1
	case b.Pre == "":
		return -1
	}
	return comparePre(a.Pre, b.Pre)
}

func comparePre(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		an, aerr := strconv.Atoi(as[i])
		bn, berr := strconv.Atoi(bs[i])
		switch {
		case aerr == nil && berr == nil:
			if an != bn {
				if an < bn {
					return -1
				}
				return 1
			}
		case aerr == nil:
			return -1
		case berr == nil:
			return 1
		default:
			if c := strings.Compare(as[i], bs[i]); c != 0 {
				return c
			}
		}
	}
	switch {
	case len(as) < len(bs):
		return -1
	case len(as) > len(bs):
		return 1
	}
	return 0
}

// Strip returns the tag without a leading "v" for display and templating.
func Strip(tag string) string { return strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V") }

// InRange reports whether tag satisfies a range such as "< 1.2.3",
// ">= 1.0.0, < 1.0.5" or "= 2.0.0" (the syntax of GitHub security
// advisories). ok is false when the tag or range cannot be interpreted, so
// callers can report "may be affected" instead of guessing.
func InRange(tag, rng string) (in, ok bool) {
	v := Parse(tag)
	if !v.Valid {
		if i := strings.LastIndexAny(tag, "@/"); i >= 0 { // monorepo tags: pkg@1.2.3
			v = Parse(tag[i+1:])
		}
	}
	if !v.Valid || strings.TrimSpace(rng) == "" {
		return false, false
	}
	for _, part := range strings.Split(rng, ",") {
		part = strings.TrimSpace(part)
		op := ""
		for _, o := range []string{">=", "<=", "!=", ">", "<", "="} {
			if strings.HasPrefix(part, o) {
				op = o
				break
			}
		}
		if op == "" {
			op = "="
		}
		w := Parse(strings.TrimSpace(strings.TrimPrefix(part, op)))
		if !w.Valid {
			return false, false
		}
		c := Compare(v, w)
		var sat bool
		switch op {
		case ">=":
			sat = c >= 0
		case "<=":
			sat = c <= 0
		case ">":
			sat = c > 0
		case "<":
			sat = c < 0
		case "!=":
			sat = c != 0
		default:
			sat = c == 0
		}
		if !sat {
			return false, true
		}
	}
	return true, true
}
