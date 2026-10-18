package main

import (
	"errors"
	"os"
	"runtime"
	"strings"
)

func isWindows() bool { return runtime.GOOS == "windows" }

// pathLine is the shell line that puts dir on PATH.
func pathLine(dir string) string {
	if isWindows() {
		return `[Environment]::SetEnvironmentVariable("Path", ` + psQuote(dir+";") + ` + [Environment]::GetEnvironmentVariable("Path", "User"), "User")`
	}
	return "export PATH=" + shellQuote(dir) + `:"$PATH"`
}

// shellQuote single-quotes s for POSIX shells.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// psQuote single-quotes s for PowerShell, where nothing inside is expanded.
func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// replaceExe atomically puts staged in place of exe. Windows cannot replace
// a running executable but can rename it, so there the old one is moved
// aside to exe+".old" first (and restored if the swap fails); the leftover
// is removed by the next update.
func replaceExe(staged, exe string) error {
	if !isWindows() {
		return os.Rename(staged, exe)
	}
	old := exe + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(staged, exe); err != nil {
		_ = os.Rename(old, exe)
		return err
	}
	return nil
}
