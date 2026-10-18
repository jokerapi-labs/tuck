// Package assets picks the release asset that matches a platform, using
// deterministic name heuristics. It never guesses silently: when two assets tie
// it returns an AmbiguousError listing the candidates.
package assets

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/provider"
)

// Selection is the chosen asset plus how it was chosen.
type Selection struct {
	Asset   provider.Asset
	Score   int
	Rosetta bool // an amd64 macOS build chosen for an arm64 Mac
}

// NoMatchError means no asset fits the platform.
type NoMatchError struct {
	Platform    platform.Platform
	Available   []string
	Unsupported []string // matching assets in formats Tuck cannot extract
}

func (e *NoMatchError) Error() string {
	msg := fmt.Sprintf("no release asset matches %s", e.Platform)
	if len(e.Unsupported) > 0 {
		msg += fmt.Sprintf(" (found only unsupported formats: %s)", strings.Join(e.Unsupported, ", "))
	}
	if len(e.Available) > 0 {
		msg += "; available: " + strings.Join(e.Available, ", ")
	}
	return msg + "; use --asset <glob> to choose one"
}

// AmbiguousError means several assets tie for best.
type AmbiguousError struct{ Candidates []string }

func (e *AmbiguousError) Error() string {
	return "several release assets match equally well: " + strings.Join(e.Candidates, ", ") + "; use --asset <glob> to choose one"
}

// Select chooses the best asset for p. glob, if non-empty, restricts the
// candidates to names matching it (path.Match syntax) and skips heuristics
// that reject assets as non-binaries.
func Select(all []provider.Asset, p platform.Platform, glob string) (Selection, error) {
	if glob != "" {
		return selectGlob(all, p, glob)
	}
	var cands []scored
	var unsupported, names []string
	for _, a := range all {
		names = append(names, a.Name)
		f := classify(a.Name)
		if f.ancillary || f.nonPortable {
			continue
		}
		if !f.supported {
			if f.osFit(p) && f.archFit(p) > 0 {
				unsupported = append(unsupported, a.Name)
			}
			continue
		}
		cands = append(cands, scored{a: a, f: f})
	}

	// Prefer assets that name the target OS. Fall back to OS-less assets only
	// if no asset names any OS at all.
	var withOS, noOS []scored
	for _, c := range cands {
		switch {
		case len(c.f.oses) == 0:
			noOS = append(noOS, c)
		case c.f.osFit(p):
			withOS = append(withOS, c)
		}
	}
	pool := withOS
	if len(pool) == 0 && len(cands) == len(noOS) {
		// No asset names any OS at all (e.g. a single script); accept those.
		pool = noOS
	}

	var best []scored
	for _, c := range pool {
		s := c.f.archFit(p)
		if s == 0 {
			continue // names another architecture
		}
		c.score = s + c.f.bonus(p)
		best = append(best, c)
	}
	if len(best) == 0 {
		return Selection{}, &NoMatchError{Platform: p, Available: names, Unsupported: unsupported}
	}
	sort.SliceStable(best, func(i, j int) bool { return best[i].score > best[j].score })
	if len(best) > 1 && best[0].score == best[1].score {
		var tied []string
		for _, b := range best {
			if b.score == best[0].score {
				tied = append(tied, b.a.Name)
			}
		}
		return Selection{}, &AmbiguousError{Candidates: tied}
	}
	top := best[0]
	return Selection{Asset: top.a, Score: top.score, Rosetta: top.f.rosettaFor(p)}, nil
}

func selectGlob(all []provider.Asset, p platform.Platform, glob string) (Selection, error) {
	var hits []provider.Asset
	for _, a := range all {
		ok, err := path.Match(glob, a.Name)
		if err != nil {
			return Selection{}, fmt.Errorf("invalid --asset pattern %q: %w", glob, err)
		}
		if ok {
			hits = append(hits, a)
		}
	}
	switch len(hits) {
	case 0:
		var names []string
		for _, a := range all {
			names = append(names, a.Name)
		}
		return Selection{}, &NoMatchError{Platform: p, Available: names}
	case 1:
		return Selection{Asset: hits[0]}, nil
	}
	var names []string
	for _, a := range hits {
		names = append(names, a.Name)
	}
	return Selection{}, &AmbiguousError{Candidates: names}
}

type scored struct {
	a     provider.Asset
	f     facts
	score int
}

// facts are the properties inferred from an asset name.
type facts struct {
	oses, arches map[string]bool
	libc         string // musl, gnu, msvc, ""
	ext          string
	supported    bool // Tuck can extract it
	ancillary    bool // checksum/signature/sbom/etc
	nonPortable  bool // deb/rpm/dmg/msi/...
}

var ancillarySuffixes = []string{
	".sha256", ".sha256sum", ".sha512", ".sha1", ".md5", ".sig", ".asc", ".pem", ".crt", ".pub",
	".sbom", ".spdx", ".spdx.json", ".cdx.json", ".intoto.jsonl", ".sigstore", ".sigstore.json", ".bundle",
	".minisig", ".json", ".txt", ".md", ".sum", ".yml", ".yaml", ".toml", ".html", ".pdf", ".sh.sig",
}

var nonPortableSuffixes = []string{".deb", ".rpm", ".apk", ".msi", ".pkg", ".dmg", ".appimage", ".snap", ".nupkg", ".flatpak", ".msix"}

// archive formats Tuck can unpack, longest first.
var supportedExts = []string{".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar", ".zip", ".gz", ".exe"}

var unsupportedExts = []string{".tar.xz", ".txz", ".tar.zst", ".tzst", ".7z", ".xz", ".zst", ".rar"}

var tokenMap = map[string][]string{
	"darwin": {"darwin"}, "macos": {"darwin"}, "osx": {"darwin"}, "mac": {"darwin"}, "macosx": {"darwin"},
	"linux": {"linux"}, "windows": {"windows"}, "win": {"windows"},
	"freebsd": {"freebsd"}, "openbsd": {"openbsd"}, "netbsd": {"netbsd"}, "android": {"android"},
	"solaris": {"solaris"}, "illumos": {"illumos"},
	"linux64": {"linux", "amd64"}, "linux32": {"linux", "386"},
	"win64": {"windows", "amd64"}, "win32": {"windows", "386"},
	"macos64": {"darwin", "amd64"}, "osx64": {"darwin", "amd64"},
	"amd64": {"amd64"}, "x64": {"amd64"}, "x8664": {"amd64"},
	"arm64": {"arm64"}, "aarch64": {"arm64"}, "armv8": {"arm64"}, "armv8l": {"arm64"},
	"386": {"386"}, "i386": {"386"}, "i686": {"386"}, "x86": {"386"}, "ia32": {"386"},
	"arm": {"armhf"}, "armv7": {"armhf"}, "armv7l": {"armhf"}, "armv6": {"armhf"}, "armhf": {"armhf"},
	"armv5": {"armhf"}, "gnueabihf": {"armhf", "gnu"}, "musleabihf": {"armhf", "musl"}, "gnueabi": {"armhf", "gnu"},
	"universal": {"universal"}, "universal2": {"universal"}, "all": {"universal"},
	"ppc64le": {"ppc64le"}, "ppc64": {"ppc64"}, "s390x": {"s390x"}, "riscv64": {"riscv64"},
	"mips": {"mips"}, "mipsle": {"mipsle"}, "mips64": {"mips64"}, "mips64le": {"mips64le"}, "loong64": {"loong64"},
	"musl": {"musl"}, "gnu": {"gnu"}, "msvc": {"msvc"},
}

func classify(name string) facts {
	f := facts{oses: map[string]bool{}, arches: map[string]bool{}}
	lower := strings.ToLower(name)

	for _, s := range nonPortableSuffixes {
		if strings.HasSuffix(lower, s) {
			f.nonPortable = true
			return f
		}
	}
	for _, s := range ancillarySuffixes {
		if strings.HasSuffix(lower, s) {
			f.ancillary = true
			return f
		}
	}
	if strings.Contains(lower, "checksum") || strings.Contains(lower, "sha256sum") || strings.Contains(lower, "sbom") {
		f.ancillary = true
		return f
	}

	base := lower
	for _, e := range supportedExts {
		if strings.HasSuffix(lower, e) {
			f.supported, f.ext = true, e
			base = strings.TrimSuffix(lower, e)
			break
		}
	}
	if !f.supported {
		for _, e := range unsupportedExts {
			if strings.HasSuffix(lower, e) {
				f.ext = e
				base = strings.TrimSuffix(lower, e)
				break
			}
		}
		// A name with no recognizable archive extension is treated as a bare
		// executable (jq-linux-amd64) unless its last "extension" looks like a
		// version number or a known non-binary.
		if f.ext == "" && !looksLikeFileWithExt(lower) {
			f.supported = true
		}
	}

	// Normalize multi-part arch spellings before tokenizing.
	norm := strings.NewReplacer("x86_64", "x8664", "x86-64", "x8664", "apple-darwin", "darwin",
		"pc-windows", "windows", "unknown-linux", "linux", "unknown-freebsd", "freebsd").Replace(base)
	tokens := strings.FieldsFunc(norm, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	for _, t := range tokens {
		for _, m := range tokenMap[t] {
			switch m {
			case "darwin", "linux", "windows", "freebsd", "openbsd", "netbsd", "android", "solaris", "illumos":
				f.oses[m] = true
			case "musl", "gnu", "msvc":
				f.libc = m
			default:
				f.arches[m] = true
			}
		}
	}
	if f.ext == ".exe" && len(f.oses) == 0 {
		f.oses["windows"] = true
	}
	return f
}

// looksLikeFileWithExt reports whether the name ends in something that is
// clearly not an executable: a dotted suffix of letters (".dll", ".so"), as
// opposed to a version fragment like "1.7.1" or no dot at all.
func looksLikeFileWithExt(lower string) bool {
	i := strings.LastIndex(lower, ".")
	if i < 0 {
		return false
	}
	ext := lower[i+1:]
	if ext == "" {
		return false
	}
	for _, r := range ext {
		if r >= '0' && r <= '9' {
			return false // version-ish: jq-1.7.1, tool-v2
		}
	}
	return len(ext) <= 5
}

func (f facts) osFit(p platform.Platform) bool {
	if len(f.oses) == 0 {
		return true
	}
	return f.oses[p.OS]
}

// archFit returns 0 when the asset names another architecture, otherwise a
// score: exact match beats universal beats Rosetta beats unspecified.
func (f facts) archFit(p platform.Platform) int {
	if len(f.arches) == 0 {
		return 1 // unspecified: acceptable, lowest priority
	}
	if f.arches[p.Arch] {
		return 50
	}
	if p.OS == "darwin" && f.arches["universal"] {
		return 40
	}
	if p.OS == "darwin" && p.Arch == "arm64" && f.arches["amd64"] {
		return 10 // runs under Rosetta 2
	}
	return 0
}

func (f facts) rosettaFor(p platform.Platform) bool {
	return p.OS == "darwin" && p.Arch == "arm64" && f.arches["amd64"] && !f.arches["arm64"] && !f.arches["universal"]
}

func (f facts) bonus(p platform.Platform) int {
	b := 0
	switch f.ext {
	case ".tar.gz", ".tgz", ".zip", ".tar.bz2", ".tbz2":
		b += 5
	}
	if len(f.oses) > 0 {
		b += 3 // naming the OS explicitly beats not naming it
	}
	switch p.OS {
	case "linux":
		switch f.libc {
		case "musl":
			b += 4 // static, runs on any distro
		case "gnu":
			b += 2
		}
	case "windows":
		if f.libc == "msvc" {
			b += 2
		}
	}
	return b
}
