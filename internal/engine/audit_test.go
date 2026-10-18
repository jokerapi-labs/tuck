package engine

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/provider"
)

// advisoryHost is a fakeHost that publishes security advisories.
type advisoryHost struct {
	*fakeHost
	advs []provider.Advisory
}

func (a advisoryHost) Advisories(context.Context, provider.Repo) ([]provider.Advisory, error) {
	return a.advs, nil
}

func kinds(fs []Finding) map[string]Finding {
	m := map[string]Finding{}
	for _, f := range fs {
		m[f.Kind] = f
	}
	return m
}

func TestAuditAdvisoriesAndTampering(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	h := advisoryHost{fakeHost: f}
	e := newTestEngine(t, f)
	e.NewProvider = func(_ config.Host, _ string) (provider.Provider, error) { return h, nil }
	if _, err := installSpec(t, e, "owner/tool", PlanOpts{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	fs, err := e.Audit(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range fs {
		if x.Failing() {
			t.Fatalf("clean install fails audit: %+v", x)
		}
	}

	// An advisory whose range covers the installed version is high; one
	// that excludes it is not reported; an unparseable range is a warning.
	h.advs = []provider.Advisory{
		{ID: "GHSA-in", Severity: "high", Summary: "bad", Vulnerable: []string{">= 0.9.0, < 1.1.0"}, Patched: []string{"1.1.0"}},
		{ID: "GHSA-out", Severity: "critical", Summary: "old", Vulnerable: []string{"< 0.5.0"}},
	}
	fs, _ = e.Audit(ctx, nil, false)
	adv := kinds(fs)["advisory"]
	if !adv.Failing() || !strings.Contains(adv.Detail, "GHSA-in") || !strings.Contains(adv.Hint, "fixed in 1.1.0") {
		t.Fatalf("covering advisory: %+v", fs)
	}
	for _, x := range fs {
		if strings.Contains(x.Detail, "GHSA-out") {
			t.Errorf("advisory for other versions reported: %+v", x)
		}
	}
	h.advs = []provider.Advisory{{ID: "GHSA-odd", Severity: "critical", Vulnerable: []string{"some day"}}}
	fs, _ = e.Audit(ctx, nil, false)
	if a := kinds(fs)["advisory"]; a.Severity != SevWarn {
		t.Errorf("unknown range should warn, not fail: %+v", fs)
	}

	// Offline audit skips the host but still checks the links.
	bin := binFile(e, "tool")
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	fs, _ = e.Audit(ctx, nil, true)
	if l := kinds(fs)["link"]; !l.Failing() {
		t.Errorf("missing link not reported: %+v", fs)
	}
	if _, ok := kinds(fs)["advisory"]; ok {
		t.Error("offline audit contacted the host")
	}
}
