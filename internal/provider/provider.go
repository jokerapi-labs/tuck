// Package provider defines the interface Tuck uses to talk to a Git host.
// Provider response types never leave their sub-packages; everything the rest
// of Tuck sees is defined here.
package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

// Repo identifies a repository on a host.
type Repo struct {
	Host string // web base URL, e.g. https://github.com
	Path string // owner/repo or group/sub/repo
}

func (r Repo) String() string { return r.Host + "/" + r.Path }

// Asset is a downloadable file attached to a release.
type Asset struct {
	Name string
	URL  string // public download URL
	API  string // authenticated API URL, if the host needs one for private repos
	Size int64
	// Digest is a host-computed content hash ("sha256:<hex>") when the host
	// reports one (GitHub does). Empty otherwise.
	Digest string
}

// Release is a tagged release and its assets.
type Release struct {
	Tag        string
	Name       string
	Prerelease bool
	Published  time.Time
	Commit     string // may be empty; use ResolveCommit for an authoritative value
	Assets     []Asset
}

// Provider is implemented per Git host. Capabilities that a host lacks return
// ErrUnsupported.
type Provider interface {
	// Type is "github", "gitlab", ...
	Type() string
	// Releases lists releases newest first (drafts excluded).
	Releases(ctx context.Context, r Repo) ([]Release, error)
	ReleaseByTag(ctx context.Context, r Repo, tag string) (Release, error)
	// Latest returns the newest stable (non-prerelease) release.
	Latest(ctx context.Context, r Repo) (Release, error)
	// ResolveCommit resolves a tag, branch or SHA prefix to a full commit SHA.
	ResolveCommit(ctx context.Context, r Repo, ref string) (string, error)
	// ReadFile reads a file at a ref.
	ReadFile(ctx context.Context, r Repo, ref, path string) ([]byte, error)
	// RepoID returns a stable repository identifier (e.g. GitHub's numeric ID)
	// used to detect repository transfer/takeover between installs.
	RepoID(ctx context.Context, r Repo) (string, error)
	// Open downloads an asset, authenticating when required.
	Open(ctx context.Context, r Repo, a Asset) (io.ReadCloser, error)
}

var (
	ErrNotFound     = errors.New("not found")
	ErrUnauthorized = errors.New("unauthorized")
	ErrUnsupported  = errors.New("not supported by this host")
)

// RateLimitError carries when the limit resets.
type RateLimitError struct{ Reset time.Time }

func (e *RateLimitError) Error() string {
	if e.Reset.IsZero() {
		return "rate limited by host; authenticate with `tuck auth login` or set a token"
	}
	return fmt.Sprintf("rate limited by host until %s; authenticate with `tuck auth login` or set a token", e.Reset.Local().Format(time.Kitchen))
}

// Identity is who a token belongs to and what it may do.
type Identity struct {
	Login string
	// Scopes the host reports for the token (classic GitHub tokens, GitLab
	// tokens). Empty when the host does not say (fine-grained GitHub tokens).
	Scopes  []string
	Expires time.Time // zero if unknown or never
}

// Identifier is implemented by providers that can check a token.
type Identifier interface {
	Whoami(ctx context.Context) (Identity, error)
}

// RepoInfo is a search result.
type RepoInfo struct {
	Path        string
	Description string
	Stars       int
	Archived    bool
	Updated     time.Time
}

// Searcher is implemented by providers that can search repositories.
type Searcher interface {
	Search(ctx context.Context, query string, limit int) ([]RepoInfo, error)
}

// Advisory is a published security advisory for a repository.
type Advisory struct {
	ID       string // GHSA-... or CVE
	Summary  string
	Severity string // low | medium | high | critical
	URL      string
	// Vulnerable lists version ranges (e.g. "< 1.2.3"); Patched the fixed versions.
	Vulnerable []string
	Patched    []string
}

// AdvisoryLister is implemented by hosts with a repository advisory feed.
type AdvisoryLister interface {
	Advisories(ctx context.Context, r Repo) ([]Advisory, error)
}
