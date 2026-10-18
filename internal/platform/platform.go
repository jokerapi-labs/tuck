// Package platform identifies the OS/architecture Tuck installs for.
package platform

import "runtime"

// Platform is an OS/arch pair using Go's GOOS/GOARCH vocabulary.
type Platform struct {
	OS   string // darwin, linux, windows
	Arch string // amd64, arm64, 386, arm
}

// Current returns the platform Tuck is running on.
func Current() Platform { return Platform{OS: runtime.GOOS, Arch: runtime.GOARCH} }

// String renders the manifest key form, e.g. "darwin-arm64", "linux-x64".
func (p Platform) String() string {
	a := p.Arch
	if a == "amd64" {
		a = "x64"
	}
	return p.OS + "-" + a
}

// ExeSuffix is ".exe" on Windows.
func (p Platform) ExeSuffix() string {
	if p.OS == "windows" {
		return ".exe"
	}
	return ""
}

// Parse converts a manifest key ("darwin-arm64", "linux-x64") into a Platform.
func Parse(key string) (Platform, bool) {
	for _, os := range []string{"darwin", "linux", "windows"} {
		if len(key) > len(os)+1 && key[:len(os)+1] == os+"-" {
			a := key[len(os)+1:]
			switch a {
			case "x64", "amd64":
				return Platform{os, "amd64"}, true
			case "arm64", "aarch64":
				return Platform{os, "arm64"}, true
			case "x86", "386":
				return Platform{os, "386"}, true
			}
		}
	}
	return Platform{}, false
}
