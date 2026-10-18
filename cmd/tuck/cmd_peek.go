package main

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/fetch"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
)

type peekJSON struct {
	Package   string   `json:"package"`
	Source    string   `json:"source"`
	RepoID    string   `json:"repoId,omitempty"`
	Tag       string   `json:"tag"`
	Commit    string   `json:"commit"`
	Platform  string   `json:"platform"`
	Asset     string   `json:"asset,omitempty"`
	Size      int64    `json:"size,omitempty"`
	Checksum  string   `json:"checksum,omitempty"`
	Trust     int      `json:"trust"`
	Manifest  bool     `json:"manifest"`
	Versions  []string `json:"versions"`
	Installed string   `json:"installed,omitempty"`
	Problem   string   `json:"problem,omitempty"`
	Warnings  []string `json:"warnings,omitempty"`
}

func (a *app) cmdPeek() *cobra.Command {
	var asset string
	var hf hostFlags
	cmd := &cobra.Command{
		Use:     "peek <package>",
		Aliases: []string{"info"},
		Short:   "Show a package's source, versions and what would be installed",
		Example: `  tuck peek BurntSushi/ripgrep
  tuck peek gl:gitlab-org/cli --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			if err := hf.apply(a); err != nil {
				return err
			}
			s, err := a.parseSpec(args[0])
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			plan, err := a.eng.BuildPlan(ctx, s, engine.PlanOpts{AssetGlob: asset, AllowUnverified: true})
			if err != nil {
				return err
			}
			out := peekJSON{Package: plan.Target.Label, Source: plan.Target.Repo.String(), RepoID: plan.RepoID,
				Tag: plan.Tag, Commit: plan.Commit, Platform: plan.Platform.String(), Asset: plan.Asset.Name,
				Size: plan.Asset.Size, Trust: plan.Trust, Manifest: plan.Manifest != nil, Warnings: plan.Warnings}
			if plan.Checksum != nil {
				out.Checksum = plan.Checksum.String()
			}
			if rels, err := a.eng.Releases(ctx, plan.Target, 10); err == nil {
				for _, r := range rels {
					v := r.Tag
					if r.Prerelease {
						v += " (pre-release)"
					}
					out.Versions = append(out.Versions, v)
				}
			}
			if st, err := state.Load(a.paths); err == nil {
				if cur, ok := st.Packages[plan.Target.Key]; ok {
					out.Installed = cur.Current.Tag
				}
			}
			if a.p.JSON {
				return a.p.PrintJSON(out)
			}
			p := a.p
			row := func(k, v string) { p.Printf("  %-10s %s\n", k, v) }
			p.Println(p.Bold(plan.Target.Label))
			if m := plan.Manifest; m != nil {
				if m.Description != "" {
					row("about", m.Description)
				}
				if m.License != "" {
					row("license", m.License)
				}
				if m.Homepage != "" {
					row("homepage", m.Homepage)
				}
			}
			row("source", out.Source)
			row("version", fmt.Sprintf("%s (commit %s)", plan.Tag, short(plan.Commit)))
			if out.Installed != "" {
				row("installed", out.Installed)
			}
			a := plan.Asset.Name
			if plan.Asset.Size > 0 {
				a += " (" + fetch.HumanBytes(plan.Asset.Size) + ")"
			}
			row("for "+out.Platform, a)
			if plan.Checksum != nil {
				row("checksum", fmt.Sprintf("%s (from %s)", plan.Checksum.String(), plan.ChecksumFrom))
			} else {
				row("checksum", p.Red("none published"))
			}
			row("trust", engine.TrustLabel(plan.Trust))
			if plan.Manifest != nil {
				row("manifest", "tuck.json")
			}
			if len(out.Versions) > 0 {
				row("versions", strings.Join(out.Versions, ", "))
			}
			for _, w := range plan.Warnings {
				p.Warnf("%s", w)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&asset, "asset", "", "show the result of choosing this asset glob")
	hf.register(cmd)
	return cmd
}

func (a *app) cmdSearch() *cobra.Command {
	var hf hostFlags
	var limit int
	cmd := &cobra.Command{
		Use:     "search <query>",
		Aliases: []string{"around"},
		Short:   "Search a host for repositories to install",
		Long: `Search the default host (or --host) for repositories by name and description,
most starred first. Tuck has no central registry: any repository with release
artifacts can be installed, and this is a convenient way to find its owner/repo.`,
		Example: `  tuck search ripgrep
  tuck search kubectl plugin --host gl`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			if err := hf.apply(a); err != nil {
				return err
			}
			q := strings.Join(args, " ")
			// Resolve the host through a placeholder bare spec so --host,
			// TUCK_DEFAULT_HOST and the configured default all apply.
			t, err := a.eng.ResolveTarget(cmd.Context(), spec.Spec{Kind: spec.KindShort, Path: []string{"search", "search"}})
			if err != nil {
				return err
			}
			sr, ok := t.Provider.(provider.Searcher)
			if !ok {
				return fmt.Errorf("%s does not support search", t.Host.URL)
			}
			if limit < 1 || limit > 50 {
				return usagef("--limit must be between 1 and 50")
			}
			res, err := sr.Search(cmd.Context(), q, limit)
			if err != nil {
				return err
			}
			prefix := ""
			if t.Alias != "" {
				if def, _ := a.eng.Scope.Default(); t.Alias != def || a.eng.Override != nil {
					prefix = t.Alias + ":"
				}
			} else {
				prefix = t.Host.URL + "/"
			}
			type row struct {
				Package     string `json:"package"`
				Stars       int    `json:"stars"`
				Description string `json:"description,omitempty"`
				Archived    bool   `json:"archived,omitempty"`
			}
			var rows []row
			var trs [][]string
			for _, r := range res {
				desc := r.Description
				if len([]rune(desc)) > 70 {
					desc = string([]rune(desc)[:69]) + "…"
				}
				if r.Archived {
					desc = "(archived) " + desc
				}
				rows = append(rows, row{prefix + r.Path, r.Stars, r.Description, r.Archived})
				trs = append(trs, []string{prefix + r.Path, fmt.Sprintf("★ %d", r.Stars), desc})
			}
			if a.p.JSON {
				if rows == nil {
					rows = []row{}
				}
				return a.p.PrintJSON(rows)
			}
			if len(rows) == 0 {
				a.p.Infof("no repositories match %q on %s", q, t.Host.URL)
				return nil
			}
			a.p.Table([]string{"PACKAGE", "STARS", "DESCRIPTION"}, trs)
			a.p.Infof("\ninstall with: tuck in %s   (preview first with tuck peek)", rows[0].Package)
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 10, "number of results")
	hf.register(cmd)
	return cmd
}
