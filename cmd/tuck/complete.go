package main

import (
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/state"
)

// Completions read local files only and never touch the network.

func completionApp() *app {
	paths, err := config.ResolvePaths()
	if err != nil {
		return nil
	}
	cfg, err := config.Load(paths)
	if err != nil {
		return nil
	}
	return &app{paths: paths, cfg: cfg}
}

func completeAliases() ([]string, cobra.ShellCompDirective) {
	a := completionApp()
	if a == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, e := range a.cfg.UserScope().Entries() {
		out = append(out, e.Alias+"\t"+e.Host.URL)
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completeAliasesArg(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return completeAliases()
}

func completeUserAliases(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	a := completionApp()
	if a == nil || len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for n, h := range a.cfg.Hosts {
		out = append(out, n+"\t"+h.URL)
	}
	sort.Strings(out)
	return out, cobra.ShellCompDirectiveNoFileComp
}

// completeInstalled offers installed package names (the repository name,
// or the full spec when two packages share it).
func completeInstalled(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	a := completionApp()
	if a == nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	st, err := state.Load(a.paths)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	count := map[string]int{}
	for _, p := range st.Packages {
		count[p.Path[strings.LastIndex(p.Path, "/")+1:]]++
	}
	done := map[string]bool{}
	for _, x := range args {
		done[x] = true
	}
	var out []string
	for _, p := range st.Sorted() {
		name := p.Path[strings.LastIndex(p.Path, "/")+1:]
		if count[name] > 1 {
			name = p.Spec
		}
		if !done[name] {
			out = append(out, name+"\t"+p.Current.Tag)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}
