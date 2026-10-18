package main

import (
	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/engine"
)

func (a *app) cmdAudit() *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use:   "audit [package]...",
		Short: "Check installed tools for tampering, advisories and identity changes",
		Example: `  tuck audit                 everything, including online checks
  tuck audit --offline       local checks only
  tuck audit ripgrep --json  one package, machine-readable (exit code 3 on failure)`,
		Long: `Audit installed packages:

  modified    an executable no longer matches the hash recorded at install
  link        a bin entry no longer points at the installed file
  unverified  installed without a checksum (trust tier 0)
  identity    the repository was transferred, or deleted and recreated
  advisory    a published security advisory covers the installed version
              (GitHub repository advisories)
  outdated    a newer release exists

Exits with code 3 when anything critical or high is found, so it can gate CI.
--offline runs only the local checks.`,
		ValidArgsFunction: completeInstalled,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			fs, err := a.eng.Audit(cmd.Context(), args, offline)
			if err != nil {
				return err
			}
			failing := 0
			for _, f := range fs {
				if f.Failing() {
					failing++
				}
			}
			if a.p.JSON {
				if fs == nil {
					fs = []engine.Finding{}
				}
				if err := a.p.PrintJSON(fs); err != nil {
					return err
				}
			} else if len(fs) == 0 {
				a.p.Successf("no problems found")
			} else {
				var rows [][]string
				for _, f := range fs {
					sev := f.Severity
					switch f.Severity {
					case engine.SevCritical, engine.SevHigh:
						sev = a.p.Red(sev)
					case engine.SevWarn:
						sev = a.p.Yellow(sev)
					default:
						sev = a.p.Dim(sev)
					}
					rows = append(rows, []string{f.Package, f.Version, sev, f.Kind, f.Detail})
					if f.Hint != "" {
						rows = append(rows, []string{"", "", "", "", a.p.Dim("→ " + f.Hint)})
					}
				}
				a.p.Table([]string{"PACKAGE", "VERSION", "SEVERITY", "KIND", "DETAIL"}, rows)
			}
			if failing > 0 {
				return silent(&auditError{failing})
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "only run local checks")
	return cmd
}

type auditError struct{ n int }

func (e *auditError) Error() string { return "audit found problems" }
