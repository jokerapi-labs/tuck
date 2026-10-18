package assets

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path"
	"path/filepath"
	"sort"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/platform"
)

var update = flag.Bool("update", false, "rewrite testdata/golden.json from the current selector")

// TestRealWorldCorpus runs the selector over the latest release asset names
// of popular tools (testdata/corpus.json, fetched from GitHub) and compares
// every pick with testdata/golden.json, which was reviewed by hand. A change
// in any pick is a behaviour change that needs review: run with -update and
// read the diff.
func TestRealWorldCorpus(t *testing.T) {
	var corpus map[string]struct {
		Tag    string   `json:"tag"`
		Assets []string `json:"assets"`
	}
	b, err := os.ReadFile(filepath.Join("testdata", "corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &corpus); err != nil {
		t.Fatal(err)
	}
	plats := []platform.Platform{darwinARM, darwinAMD, linuxAMD, linuxARM, winAMD}
	got := map[string]map[string]string{}
	repos := make([]string, 0, len(corpus))
	for r := range corpus {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, r := range repos {
		got[r] = map[string]string{}
		for _, p := range plats {
			sel, err := Select(mk(corpus[r].Assets...), p, Options{Name: path.Base(r)})
			var nm *NoMatchError
			var amb *AmbiguousError
			switch {
			case err == nil && sel.Rosetta:
				got[r][p.String()] = sel.Asset.Name + " (rosetta)"
			case err == nil:
				got[r][p.String()] = sel.Asset.Name
			case errors.As(err, &nm):
				got[r][p.String()] = "<no match>"
			case errors.As(err, &amb):
				got[r][p.String()] = "<ambiguous>"
			default:
				got[r][p.String()] = "<error: " + err.Error() + ">"
			}
		}
	}
	golden := filepath.Join("testdata", "golden.json")
	if *update {
		out, _ := json.MarshalIndent(got, "", " ")
		if err := os.WriteFile(golden, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	var want map[string]map[string]string
	b, err = os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	for _, r := range repos {
		for _, p := range plats {
			if g, w := got[r][p.String()], want[r][p.String()]; g != w {
				t.Errorf("%s on %s: picked %q, golden %q", r, p, g, w)
			}
		}
	}
}
