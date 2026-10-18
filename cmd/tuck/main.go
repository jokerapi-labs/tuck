// Command tuck installs developer tools from any Git host.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"

	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/extract"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/ui"
	"github.com/jokerapi-labs/tuck/internal/verify"
)

// Set by goreleaser via -ldflags.
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

// Exit codes (documented in docs/cli.md).
const (
	exitOK       = 0
	exitError    = 1
	exitUsage    = 2
	exitSecurity = 3 // checksum mismatch, unsafe archive, tag moved, unverified
	exitAuth     = 4 // missing/invalid credentials, rate limit
)

func main() {
	engine.Version = buildVersion()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	p := ui.New()
	root := newRoot(p)
	root.SetContext(ctx)
	if err := root.ExecuteContext(ctx); err != nil {
		var ue *usageError
		code := exitCode(err)
		if errors.As(err, &ue) {
			code = exitUsage
		}
		var se *silentError
		if !errors.Is(err, errSilent) && !errors.As(err, &se) {
			p.Errorf(err.Error())
		}
		os.Exit(code)
	}
}

func buildVersion() string {
	v := strings.TrimPrefix(version, "v")
	if v != "dev" {
		return v
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "dev"
}

// errSilent marks a cancellation that needs no message.
var errSilent = errors.New("silent")

// silentError carries an error that was already printed, so main exits with
// the right code without printing it again.
type silentError struct{ cause error }

func (e *silentError) Error() string { return e.cause.Error() }
func (e *silentError) Unwrap() error { return e.cause }

// silent wraps cause (nil becomes a generic failure).
func silent(cause error) error {
	if cause == nil {
		cause = errors.New("failed")
	}
	return &silentError{cause: cause}
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{fmt.Sprintf(format, a...)} }

func exitCode(err error) int {
	var mm *verify.MismatchError
	var uv *engine.UnverifiedError
	var rl *provider.RateLimitError
	var ae *auditError
	switch {
	case errors.As(err, &ae):
		return exitSecurity
	case errors.As(err, &mm), errors.As(err, &uv), errors.Is(err, extract.ErrUnsafe),
		strings.Contains(err.Error(), "tag was moved"), strings.Contains(err.Error(), "repository ID"):
		return exitSecurity
	case errors.Is(err, provider.ErrUnauthorized), errors.As(err, &rl):
		return exitAuth
	}
	return exitError
}
