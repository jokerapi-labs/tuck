package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/fetch"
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
	cmd := &cobra.Command{
		Use:     "peek <package>",
		Aliases: []string{"info"},
		Short:   "Show a package's source, versions and what would be installed",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			s, err := spec.Parse(args[0])
			if err != nil {
				return usagef("%v", err)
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
	return cmd
}

func (a *app) cmdAround() *cobra.Command {
	return &cobra.Command{
		Use:     "around <query>",
		Aliases: []string{"search"},
		Short:   "Search the catalog (not available yet)",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return errors.New("search needs the Tuck catalog, which does not exist yet. Install directly with `tuck in owner/repo`")
		},
	}
}
