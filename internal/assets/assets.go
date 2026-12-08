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

// Options tune Select.
type Options struct {
	// Glob, if set, restricts the candidates to names matching it
	// (path.Match syntax) and skips the heuristics that reject assets as
	// non-binaries.
	Glob string
	// Name is the tool's name (usually the repository name). Among
	// otherwise equal assets, ones that name only this tool win, so a
	// release that ships "kubectx" and "kubens" archives installs kubectx.
	Name string
}

// Select chooses the best asset for p.
func Select(all []provider.Asset, p platform.Platform, o Options) (Selection, error) {
	if o.Glob != "" {
		return selectGlob(all, p, o.Glob)
	}
	var cands []scored
	var unsupported, names []string
	for _, a := range all {
		names = append(names, a.Name)
		f := classify(a.Name, o.Name)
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

	// On Linux and Windows, a release that names architectures for some
	// assets and not for one ("volta-linux" next to "volta-linux-arm") means
	// the unnamed one is the x86-64 build, so it is no fallback for others.
	// (Unnamed macOS builds are often universal, so macOS keeps the fallback.)
	namesArch := false
	for _, c := range pool {
		if len(c.f.arches) > 0 {
			namesArch = true
			break
		}
	}
	var best []scored
	for _, c := range pool {
		s := c.f.archFit(p)
		if s == 0 {
			continue // names another architecture
		}
		if len(c.f.arches) == 0 && namesArch && p.OS != "darwin" && p.Arch != "amd64" {
			continue
		}
		c.score = s*10 + c.f.bonus(p)
		best = append(best, c)
	}
	if len(best) == 0 {
		return Selection{}, &NoMatchError{Platform: p, Available: names, Unsupported: unsupported}
	}
	sort.SliceStable(best, func(i, j int) bool { return best[i].score > best[j].score })
	top := best[0]
	if len(best) > 1 && best[0].score == best[1].score {
		var tied []scored
		var names []string
		for _, b := range best {
			if b.score == best[0].score {
				tied = append(tied, b)
				names = append(names, b.a.Name)
			}
		}
		pick, ok := sameBuild(tied)
		if !ok {
			return Selection{}, &AmbiguousError{Candidates: names}
		}
		top = pick
	}
	return Selection{Asset: top.a, Score: top.score, Rosetta: top.f.rosettaFor(p)}, nil
}

// compressionRank orders copies of one build: xz is usually the smallest
// download, then gz, then bz2, then an uncompressed file.
func compressionRank(ext string) int {
	switch ext {
	case ".xz":
		return 0
	case ".gz":
		return 1
	case ".bz2":
		return 2
	}
	return 3
}

// sameBuild resolves a tie between assets whose names say the same thing
// about the build and differ only in spelling, version text or single-file
// compression: forgejo-linux-amd64 and forgejo-linux-amd64.xz;
// lefthook_Linux_aarch64 and lefthook_Linux_arm64; step_darwin_arm64 and
// step_darwin_0.31.0_arm64. They claim the same platform, and the checksum
// is still verified, so the smallest download is taken (then the first name,
// so the choice is stable). Any other tie stays ambiguous.
func sameBuild(tied []scored) (scored, bool) {
	best := 0
	for i, c := range tied {
		if c.f.key != tied[0].f.key {
			return scored{}, false
		}
		ri, rb := compressionRank(c.f.ext), compressionRank(tied[best].f.ext)
		if ri < rb || ri == rb && c.a.Name < tied[best].a.Name {
			best = i
		}
	}
	return tied[best], true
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
	static       bool   // a static Linux build: Rust's *-linux-musl, or "static"
	legacy       int    // legacy spellings (osx, linux64, win64) next to modern ones
	extra        int    // name tokens that are neither the tool, a version, nor a platform
	ext          string
	// key is the name reduced to what it says about the build: the tool's
	// words and each platform token's meaning, without version numbers or
	// spelling (aarch64 = arm64). Equal keys mean the same build.
	key         string
	supported   bool // Tuck can extract it
	ancillary   bool // checksum/signature/sbom/etc
	nonPortable bool // deb/rpm/dmg/msi/...
}

var ancillarySuffixes = []string{
	".sha256", ".sha256sum", ".sha512", ".sha512sum", ".sha384", ".sha224", ".sha1", ".sha1sum", ".md5", ".md5sum",
	".b2", ".b3", ".blake2", ".blake3", ".sig", ".asc", ".pem", ".crt", ".cert", ".pub", ".key", ".gpg",
	".sbom", ".spdx", ".spdx.json", ".cdx.json", ".intoto.jsonl", ".sigstore", ".sigstore.json", ".bundle",
	".minisig", ".json", ".txt", ".md", ".sum", ".sums", ".yml", ".yaml", ".toml", ".html", ".pdf", ".sh.sig",
	".bsdiff", ".patch", ".diff", ".zsync", ".d.ts",
}

var nonPortableSuffixes = []string{".deb", ".rpm", ".apk", ".msi", ".pkg", ".dmg", ".appimage", ".snap", ".nupkg", ".flatpak", ".msix", ".vsix"}

// archive formats Tuck can unpack, longest first.
var supportedExts = []string{".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tar.xz", ".txz", ".tar", ".zip", ".gz", ".bz2", ".xz", ".exe"}

var unsupportedExts = []string{".tar.zst", ".tzst", ".7z", ".zst", ".rar"}

var tokenMap = map[string][]string{
	"darwin": {"darwin"}, "macos": {"darwin"}, "osx": {"darwin"}, "mac": {"darwin"}, "macosx": {"darwin"},
	"linux": {"linux"}, "windows": {"windows"}, "win": {"windows"},
	"freebsd": {"freebsd"}, "openbsd": {"openbsd"}, "netbsd": {"netbsd"}, "android": {"android"},
	"solaris": {"solaris"}, "illumos": {"illumos"},
	"linux64": {"linux", "amd64"}, "linux32": {"linux", "386"},
	"win64": {"windows", "amd64"}, "win32": {"windows", "386"},
	"macos64": {"darwin", "amd64"}, "osx64": {"darwin", "amd64"},
	"amd64": {"amd64"}, "x64": {"amd64"}, "x8664": {"amd64"}, "64bit": {"amd64"},
	"arm64": {"arm64"}, "aarch64": {"arm64"}, "armv8": {"arm64"}, "armv8l": {"arm64"},
	"386": {"386"}, "i386": {"386"}, "i686": {"386"}, "x86": {"386"}, "ia32": {"386"}, "32bit": {"386"},
	"arm": {"armhf"}, "armv7": {"armhf"}, "armv7l": {"armhf"}, "armv6": {"armhf"}, "armhf": {"armhf"},
	"armv5": {"armhf"}, "gnueabihf": {"armhf", "gnu"}, "musleabihf": {"armhf", "musl"}, "gnueabi": {"armhf", "gnu"},
	"universal": {"universal"}, "universal2": {"universal"}, "all": {"universal"},
	"ppc64le": {"ppc64le"}, "ppc64": {"ppc64"}, "s390x": {"s390x"}, "riscv64": {"riscv64"},
	"mips": {"mips"}, "mipsle": {"mipsle"}, "mips64": {"mips64"}, "mips64le": {"mips64le"}, "loong64": {"loong64"},
	"musl": {"musl"}, "gnu": {"gnu"}, "msvc": {"msvc"}, "static": {"static"},
}

// legacyTokens are older spellings that releases often publish alongside a
// modern name for the same build (jq-osx-amd64 next to jq-macos-amd64).
var legacyTokens = map[string]bool{"osx": true, "osx64": true, "macos64": true, "linux64": true, "linux32": true, "win64": true, "win32": true}

// neutralTokens say nothing about which build an asset is.
var neutralTokens = map[string]bool{"unknown": true, "pc": true, "apple": true, "bin": true, "release": true, "exe": true}

func classify(name, tool string) facts {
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
	if strings.Contains(lower, "checksum") || strings.Contains(lower, "sums") || strings.Contains(lower, "sha256sum") || strings.Contains(lower, "sbom") {
		f.ancillary = true // checksums.txt, SHA256SUMS, B3SUMS, SHASUMS256.txt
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
	toolTokens := map[string]bool{}
	for _, t := range strings.FieldsFunc(strings.ToLower(tool), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	}) {
		toolTokens[t] = true
	}
	f.key = buildKey(tokens)
	for _, t := range tokens {
		ms, known := tokenMap[t]
		if legacyTokens[t] {
			f.legacy++
		}
		if !known && !toolTokens[t] && !neutralTokens[t] && !versionToken(t) {
			f.extra++
		}
		for _, m := range ms {
			switch m {
			case "darwin", "linux", "windows", "freebsd", "openbsd", "netbsd", "android", "solaris", "illumos":
				f.oses[m] = true
			case "musl", "gnu", "msvc":
				f.libc = m
			case "static":
				f.static = true
			default:
				f.arches[m] = true
			}
		}
	}
	// Rust's x86_64-unknown-linux-musl target links statically; other
	// "musl" builds (bun-linux-x64-musl) are usually for Alpine only.
	if f.libc == "musl" && strings.Contains(norm, "linux-musl") {
		f.static = true
	}
	if f.oses["android"] {
		delete(f.oses, "linux") // bun-linux-aarch64-android needs Android's libc
	}
	if f.ext == ".exe" && len(f.oses) == 0 {
		f.oses["windows"] = true
	}
	return f
}

// buildKey canonicalizes name tokens (see facts.key). A dotted version
// (2.3.1, v0.11.0) is a run of several numeric tokens and is dropped; a lone
// one such as the "v3" in "amd64-v3" (a CPU level) is kept.
func buildKey(tokens []string) string {
	var parts []string
	for i := 0; i < len(tokens); i++ {
		if versionToken(tokens[i]) {
			j := i
			for j < len(tokens) && versionToken(tokens[j]) {
				j++
			}
			if j-i >= 2 {
				i = j - 1
				continue
			}
		}
		t := tokens[i]
		if neutralTokens[t] {
			continue
		}
		if ms, ok := tokenMap[t]; ok {
			parts = append(parts, strings.Join(ms, "+"))
			continue
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, " ")
}

// versionToken reports whether t is a version fragment: 1, 14, v2, rc1.
func versionToken(t string) bool {
	t = strings.TrimPrefix(t, "v")
	for _, p := range []string{"rc", "beta", "alpha"} {
		t = strings.TrimPrefix(t, p)
	}
	if t == "" {
		return false
	}
	for _, r := range t {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// looksLikeFileWithExt reports whether the name ends in a file extension
// (".dll", ".so", ".b3"), as opposed to no dot at all, a version fragment
// ("jq-1.7.1") or a platform ("sops-v3.9.0.darwin.arm64", "direnv.linux-amd64").
// Anything that might be a file extension is not taken for an executable.
func looksLikeFileWithExt(lower string) bool {
	i := strings.LastIndex(lower, ".")
	if i < 0 || i == len(lower)-1 {
		return false
	}
	ext := lower[i+1:]
	if ext[0] >= '0' && ext[0] <= '9' {
		return false // version-ish
	}
	for _, t := range strings.FieldsFunc(ext, func(r rune) bool { return r == '-' || r == '_' }) {
		if _, ok := tokenMap[strings.ReplaceAll(t, "x86_64", "x8664")]; ok || t == "x86_64" {
			return false // a platform, not a file type
		}
	}
	return true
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

// bonus ranks assets that fit equally well by architecture. Architecture
// fit is scaled by 10 in Select, so these never outweigh it.
func (f facts) bonus(p platform.Platform) int {
	b := 0
	switch f.ext {
	case ".tar.gz", ".tgz", ".zip", ".tar.bz2", ".tbz2", ".tar.xz", ".txz":
		b += 5
	}
	// The platform's native archive format wins a tie when a build is
	// published in several (stern: tar.gz and zip; shellcheck: tar.gz and tar.xz).
	if p.OS == "windows" && f.ext == ".zip" || p.OS != "windows" && (f.ext == ".tar.gz" || f.ext == ".tgz") {
		b++
	}
	if len(f.oses) > 0 {
		b += 3 // naming the OS explicitly beats not naming it
	}
	switch p.OS {
	case "linux":
		switch {
		case f.static:
			b += 4 // runs on any distribution
		case f.libc == "gnu":
			b += 2
		case f.libc == "musl":
			b-- // dynamically linked against musl: Alpine and friends only
		}
	case "windows":
		if f.libc == "msvc" {
			b += 2
		}
	}
	b -= f.legacy
	b -= 2 * f.extra // kubens, denort, zellij-no-web, cosign-...-pivkey, bun-...-profile
	return b
}
