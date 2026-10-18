package main

import (
	"runtime"
	"strings"
)

func isWindows() bool { return runtime.GOOS == "windows" }

// pathLine is the shell line that puts dir on PATH.
func pathLine(dir string) string {
	if isWindows() {
		return `[Environment]::SetEnvironmentVariable("Path", "` + dir + `;" + [Environment]::GetEnvironmentVariable("Path", "User"), "User")`
	}
	return "export PATH=" + shellQuote(dir) + `:"$PATH"`
}

// shellQuote single-quotes s for POSIX shells.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
