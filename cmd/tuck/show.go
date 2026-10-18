package main

import (
	"fmt"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/fetch"
)

// showPlan prints what is about to be installed.
func (a *app) showPlan(verb string, pl *engine.Plan) {
	p := a.p
	if p.JSON || p.Quiet {
		return
	}
	row := func(k, v string) { fmt.Fprintf(p.Err, "  %-9s %s\n", k, v) }
	fmt.Fprintf(p.Err, "%s %s\n", p.Bold(verb), p.Bold(pl.Target.Label))
	row("version", fmt.Sprintf("%s  (commit %s)", pl.Tag, short(pl.Commit)))
	row("source", pl.Target.Repo.String())
	asset := pl.Asset.Name
	if pl.Asset.Size > 0 {
		asset += " (" + fetch.HumanBytes(pl.Asset.Size) + ")"
	}
	row("asset", asset)
	if pl.Checksum != nil {
		c := pl.Checksum.String()
		if len(c) > 24 {
			c = c[:24] + "…"
		}
		row("checksum", fmt.Sprintf("%s  (from %s)", c, pl.ChecksumFrom))
	} else {
		row("checksum", p.Red("none"))
	}
	trust := engine.TrustLabel(pl.Trust)
	if pl.Trust == 0 {
		trust = p.Red(trust)
	}
	row("trust", trust)
	if pl.Manifest != nil {
		row("manifest", "tuck.json found")
	}
	for _, w := range pl.Warnings {
		p.Warnf("%s", w)
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func trustShort(t int) string {
	switch t {
	case 1:
		return "T1"
	case 2:
		return "T2"
	case 3:
		return "T3"
	}
	return "T0!"
}

func joinBins(names []string) string { return strings.Join(names, ", ") }
