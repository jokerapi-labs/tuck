// Package spec parses Tuck package specs as defined in RFC-001.
//
// The parser is pure: it never touches the network or the config file. Whether
// a host prefix is a known alias, and what a path means for a given provider,
// is decided later by the resolver.
package spec

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Kind says which surface form a spec was written in.
type Kind int

const (
	// KindShort is a bare "owner/repo", resolved against the default host.
	KindShort Kind = iota
	// KindPrefixed is "prefix:path", where prefix is a built-in host or alias.
	KindPrefixed
	// KindURL is a full repository URL (https, http, ssh, git) or scp-like form.
	KindURL
)

// RefKind classifies the optional "@ref" suffix.
type RefKind int

const (
	RefNone   RefKind = iota // no ref given
	RefLatest                // "@latest"
	RefTag                   // a version or tag name, e.g. 1.2.0, v1.2.0, release/1.0
	RefCommit                // "@#abc1234", a commit prefix or full SHA
)

// Ref is the requested version, tag, or commit.
type Ref struct {
	Kind  RefKind
	Value string // tag text, or lowercase hex for commits; empty for None/Latest
}

// Spec is a parsed package spec.
type Spec struct {
	Raw  string
	Kind Kind
	// Host is the prefix ("gh", "work", ...) for KindPrefixed; empty otherwise.
	Host string
	// URL is the repository URL without ref or ".git" suffix, for KindURL.
	URL string
	// Path is the repository path segments, e.g. ["group","sub","repo"].
	Path []string
	Ref  Ref
}

// BuiltinHosts are prefixes with fixed meaning. Users cannot redefine them.
var BuiltinHosts = map[string]string{
	"gh":       "github",
	"gl":       "gitlab",
	"gitea":    "gitea",
	"codeberg": "gitea",
	"bb":       "bitbucket",
}

// reservedPrefixes may never be used as aliases. They are builtins plus names
// that look like URL schemes.
var reservedPrefixes = map[string]bool{
	"http": true, "https": true, "ssh": true, "git": true, "file": true, "ftp": true,
}

// IsReservedAlias reports whether name cannot be used as a user host alias.
func IsReservedAlias(name string) bool {
	if _, ok := BuiltinHosts[name]; ok {
		return true
	}
	return reservedPrefixes[name]
}

var (
	prefixRe  = regexp.MustCompile(`^[a-z][a-z0-9-]+$`) // 2+ chars: "c:" is a drive letter, not a host
	segmentRe = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	tagRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+/@-]*$`)
	commitRe  = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)
	scpRe     = regexp.MustCompile(`^([A-Za-z0-9._-]+)@([A-Za-z0-9.-]+):(.+)$`)
)

// Error is returned for every parse failure. Input is echoed for diagnostics.
type Error struct {
	Input  string
	Reason string
}

func (e *Error) Error() string { return fmt.Sprintf("invalid package spec %q: %s", e.Input, e.Reason) }

func fail(in, format string, args ...any) error {
	return &Error{Input: in, Reason: fmt.Sprintf(format, args...)}
}

// Parse parses s according to RFC-001.
func Parse(s string) (Spec, error) {
	in := s
	if s == "" {
		return Spec{}, fail(in, "empty")
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f {
			return Spec{}, fail(in, "contains whitespace or control characters")
		}
	}

	switch {
	case strings.Contains(s, "://"):
		return parseURL(in, s)
	case scpRe.MatchString(s):
		return parseSCP(in, s)
	case strings.Contains(s, ":"):
		return parsePrefixed(in, s)
	default:
		return parseShort(in, s)
	}
}

func parseShort(in, s string) (Spec, error) {
	pathPart, ref, err := splitRef(in, s)
	if err != nil {
		return Spec{}, err
	}
	segs, err := parsePath(in, pathPart)
	if err != nil {
		return Spec{}, err
	}
	if len(segs) != 2 {
		return Spec{}, fail(in, "bare form must be owner/repo; use a host prefix (e.g. gl:) for deeper paths")
	}
	return Spec{Raw: in, Kind: KindShort, Path: segs, Ref: ref}, nil
}

func parsePrefixed(in, s string) (Spec, error) {
	i := strings.Index(s, ":")
	prefix, rest := s[:i], s[i+1:]
	if !prefixRe.MatchString(prefix) {
		return Spec{}, fail(in, "invalid host prefix %q (lowercase letters, digits, '-'; at least 2 characters)", prefix)
	}
	if reservedPrefixes[prefix] {
		return Spec{}, fail(in, "%q looks like a URL scheme; write a full URL with \"://\"", prefix)
	}
	if rest == "" {
		return Spec{}, fail(in, "missing repository path after %q:", prefix)
	}
	pathPart, ref, err := splitRef(in, rest)
	if err != nil {
		return Spec{}, err
	}
	segs, err := parsePath(in, pathPart)
	if err != nil {
		return Spec{}, err
	}
	if len(segs) < 2 {
		return Spec{}, fail(in, "path must have at least owner/repo")
	}
	if prefix == "gh" && len(segs) != 2 {
		return Spec{}, fail(in, "gh: paths must be exactly owner/repo")
	}
	return Spec{Raw: in, Kind: KindPrefixed, Host: prefix, Path: segs, Ref: ref}, nil
}

func parseSCP(in, s string) (Spec, error) {
	m := scpRe.FindStringSubmatch(s)
	user, host, rest := m[1], m[2], m[3]
	pathPart, ref, err := splitRef(in, rest)
	if err != nil {
		return Spec{}, err
	}
	segs, err := parsePath(in, strings.TrimPrefix(pathPart, "/"))
	if err != nil {
		return Spec{}, err
	}
	if len(segs) < 2 {
		return Spec{}, fail(in, "path must have at least owner/repo")
	}
	u := user + "@" + host + ":" + strings.Join(segs, "/")
	return Spec{Raw: in, Kind: KindURL, URL: u, Path: segs, Ref: ref}, nil
}

func parseURL(in, s string) (Spec, error) {
	i := strings.Index(s, "://")
	scheme := strings.ToLower(s[:i])
	switch scheme {
	case "https", "http", "ssh", "git":
	default:
		return Spec{}, fail(in, "unsupported URL scheme %q", scheme)
	}
	afterScheme := s[i+3:]
	slash := strings.Index(afterScheme, "/")
	if slash < 0 {
		return Spec{}, fail(in, "URL has no repository path")
	}
	authority, rest := afterScheme[:slash], afterScheme[slash:]
	if authority == "" {
		return Spec{}, fail(in, "URL has no host")
	}
	// The ref separator is the first '@' after the authority, so userinfo
	// ("git@host") is never mistaken for a ref.
	pathPart, ref, err := splitRef(in, rest)
	if err != nil {
		return Spec{}, err
	}
	if strings.ContainsAny(pathPart, "?#") {
		return Spec{}, fail(in, "URL must not contain a query or fragment")
	}
	u, perr := url.Parse(scheme + "://" + authority + pathPart)
	if perr != nil || u.Hostname() == "" {
		return Spec{}, fail(in, "malformed URL")
	}
	if _, hasPW := u.User.Password(); hasPW {
		return Spec{}, fail(in, "credentials must not be embedded in the URL; use `tuck auth login`")
	}
	if scheme != "ssh" && u.User != nil {
		return Spec{}, fail(in, "credentials must not be embedded in the URL; use `tuck auth login`")
	}
	segs, err := parsePath(in, strings.Trim(pathPart, "/"))
	if err != nil {
		return Spec{}, err
	}
	if len(segs) < 2 {
		return Spec{}, fail(in, "path must have at least owner/repo")
	}
	clean := scheme + "://" + authority + "/" + strings.Join(segs, "/")
	return Spec{Raw: in, Kind: KindURL, URL: clean, Path: segs, Ref: ref}, nil
}

// splitRef splits "path@ref" at the FIRST '@'. Repository paths cannot contain
// '@', but tags can (monorepo tags like "pkg@1.2.0"), so everything after the
// first '@' belongs to the ref.
func splitRef(in, s string) (path string, ref Ref, err error) {
	i := strings.Index(s, "@")
	if i < 0 {
		return s, Ref{}, nil
	}
	path, raw := s[:i], s[i+1:]
	ref, err = parseRef(in, raw)
	return path, ref, err
}

func parseRef(in, raw string) (Ref, error) {
	switch {
	case raw == "":
		return Ref{}, fail(in, "empty ref after '@'")
	case raw == "latest":
		return Ref{Kind: RefLatest}, nil
	case strings.HasPrefix(raw, "#"):
		h := raw[1:]
		if !commitRe.MatchString(h) {
			return Ref{}, fail(in, "commit ref must be 7-40 hex digits after '#'")
		}
		return Ref{Kind: RefCommit, Value: strings.ToLower(h)}, nil
	}
	if !tagRe.MatchString(raw) || strings.Contains(raw, "..") || strings.Contains(raw, "//") ||
		strings.Contains(raw, "@{") || strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, ".") ||
		strings.HasSuffix(raw, ".lock") {
		return Ref{}, fail(in, "invalid version or tag %q", raw)
	}
	return Ref{Kind: RefTag, Value: raw}, nil
}

func parsePath(in, p string) ([]string, error) {
	if p == "" {
		return nil, fail(in, "missing repository path")
	}
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if i == len(segs)-1 && strings.HasSuffix(seg, ".git") && len(seg) > len(".git") {
			seg = strings.TrimSuffix(seg, ".git")
			segs[i] = seg
		}
		switch {
		case seg == "":
			return nil, fail(in, "empty path segment")
		case seg == "." || seg == "..":
			return nil, fail(in, "path segment %q not allowed", seg)
		case !segmentRe.MatchString(seg):
			return nil, fail(in, "invalid path segment %q", seg)
		}
	}
	return segs, nil
}

// String returns the normalized spec: ".git" stripped, commit lowercased, same
// surface form as the input.
func (s Spec) String() string {
	var b strings.Builder
	switch s.Kind {
	case KindURL:
		b.WriteString(s.URL)
	case KindPrefixed:
		b.WriteString(s.Host + ":" + strings.Join(s.Path, "/"))
	default:
		b.WriteString(strings.Join(s.Path, "/"))
	}
	switch s.Ref.Kind {
	case RefLatest:
		b.WriteString("@latest")
	case RefTag:
		b.WriteString("@" + s.Ref.Value)
	case RefCommit:
		b.WriteString("@#" + s.Ref.Value)
	}
	return b.String()
}
