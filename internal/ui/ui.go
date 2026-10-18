// Package ui handles terminal output, prompts and secret redaction.
package ui

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"text/tabwriter"
	"unicode/utf8"
)

// ErrNeedsConfirmation is returned when a prompt is needed but stdin is not a
// terminal and --yes was not given.
var ErrNeedsConfirmation = errors.New("confirmation required but input is not interactive; re-run with --yes")

// Printer is the single place output goes through.
type Printer struct {
	Out, Err io.Writer
	In       io.Reader
	JSON     bool
	Quiet    bool
	Verbose  bool
	Yes      bool
	Color    bool
	mu       sync.Mutex
}

// New builds a Printer for the process streams.
func New() *Printer {
	p := &Printer{Out: os.Stdout, Err: os.Stderr, In: os.Stdin}
	p.Color = IsTTY(os.Stdout) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	return p
}

// IsTTY reports whether f is a terminal.
func IsTTY(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// secretPatterns catch common token shapes.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`glpat-[A-Za-z0-9_\-]{10,}`),
	regexp.MustCompile(`(?i)(bearer|token)\s+[A-Za-z0-9._\-]{16,}`),
	regexp.MustCompile(`(?i)(private-token|authorization):\s*\S+`),
	regexp.MustCompile(`https?://[^/\s:@]+:[^/\s@]+@`),
}

// Redact removes anything that looks like a credential from s.
func Redact(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if strings.HasPrefix(m, "http") {
				return "https://***@"
			}
			if i := strings.IndexAny(m, " :"); i > 0 && !strings.HasPrefix(m, "gh") && !strings.HasPrefix(m, "glpat") && !strings.HasPrefix(m, "github_pat") {
				return m[:i+1] + " ***"
			}
			return "***"
		})
	}
	return s
}

// Only the styling Tuck itself emits survives Clean.
var (
	ownSGR = regexp.MustCompile(`^\x1b\[(0|1|2|31|32|33)m`)
	escSeq = regexp.MustCompile(`^\x1b(\[[0-?]*[ -/]*[@-~]?|\][^\x07\x1b]*(\x07|\x1b\\)?|[ -/]*[0-~]?)`)
)

// Clean makes text from untrusted sources (release names, asset names,
// descriptions, server error messages) safe for a terminal: it removes
// escape sequences other than Tuck's own colors, control characters other
// than newline and tab (including carriage returns that could overwrite a
// line), C1 controls, Unicode bidirectional overrides that can make text
// read differently than it is, and invalid UTF-8.
func Clean(s string) string {
	if isPlain(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			if m := ownSGR.FindString(s[i:]); m != "" {
				b.WriteString(m)
				i += len(m)
				continue
			}
			m := escSeq.FindString(s[i:])
			if m == "" {
				m = s[i : i+1]
			}
			i += len(m)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == utf8.RuneError && size <= 1:
			b.WriteRune('\uFFFD')
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f, r == 0x061c:
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isPlain(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 && c != '\n' && c != '\t' || c >= 0x7f {
			return false
		}
	}
	return true
}

// Logf prints verbose diagnostics to stderr, redacted.
func (p *Printer) Logf(format string, a ...any) {
	if !p.Verbose {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintln(p.Err, p.dim("· "+Clean(Redact(fmt.Sprintf(format, a...)))))
}

// Infof prints a status line to stderr unless quiet.
func (p *Printer) Infof(format string, a ...any) {
	if p.Quiet {
		return
	}
	fmt.Fprintln(p.Err, Clean(fmt.Sprintf(format, a...)))
}

// Warnf prints a warning to stderr.
func (p *Printer) Warnf(format string, a ...any) {
	fmt.Fprintln(p.Err, p.paint("33", "warning:")+" "+Clean(Redact(fmt.Sprintf(format, a...))))
}

// Errorf prints an error to stderr (redacted).
func (p *Printer) Errorf(msg string) {
	fmt.Fprintln(p.Err, p.paint("31", "error:")+" "+Clean(Redact(msg)))
}

// Successf prints a success line to stderr.
func (p *Printer) Successf(format string, a ...any) {
	if p.Quiet {
		return
	}
	fmt.Fprintln(p.Err, p.paint("32", "✓")+" "+Clean(fmt.Sprintf(format, a...)))
}

// Printf writes primary output to stdout.
func (p *Printer) Printf(format string, a ...any) {
	fmt.Fprint(p.Out, Clean(fmt.Sprintf(format, a...)))
}

// Eprintf writes cleaned text to stderr (for plans and prompts).
func (p *Printer) Eprintf(format string, a ...any) {
	fmt.Fprint(p.Err, Clean(fmt.Sprintf(format, a...)))
}

// Println writes primary output to stdout.
func (p *Printer) Println(a ...any) { fmt.Fprint(p.Out, Clean(fmt.Sprintln(a...))) }

// PrintJSON writes v as indented JSON to stdout.
func (p *Printer) PrintJSON(v any) error {
	enc := json.NewEncoder(p.Out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Table renders rows with aligned columns to stdout.
func (p *Printer) Table(header []string, rows [][]string) {
	tw := tabwriter.NewWriter(p.Out, 0, 4, 2, ' ', 0)
	if len(header) > 0 {
		fmt.Fprintln(tw, p.bold(strings.Join(header, "\t")))
	}
	for _, r := range rows {
		cells := make([]string, len(r))
		for i, c := range r {
			cells[i] = strings.NewReplacer("\t", " ", "\n", " ").Replace(Clean(Redact(c)))
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	tw.Flush()
}

// Interactive reports whether prompts can be shown (stdin is a terminal and
// --yes was not given).
func (p *Printer) Interactive() bool {
	if p.Yes {
		return false
	}
	f, ok := p.In.(*os.File)
	return ok && IsTTY(f)
}

// Confirm asks a yes/no question. --yes answers yes; a non-interactive stdin
// without --yes is an error rather than a silent default.
func (p *Printer) Confirm(question string) (bool, error) {
	if p.Yes {
		return true, nil
	}
	f, ok := p.In.(*os.File)
	if !ok || !IsTTY(f) {
		return false, ErrNeedsConfirmation
	}
	fmt.Fprintf(p.Err, "%s [y/N] ", Clean(question))
	line, err := bufio.NewReader(p.In).ReadString('\n')
	if err != nil && line == "" {
		return false, nil
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes", nil
}

// Progress returns a download progress callback that draws on stderr when it
// is a terminal and does nothing otherwise.
func (p *Printer) Progress(label string) func(done, total int64) {
	f, ok := p.Err.(*os.File)
	if p.Quiet || p.JSON || !ok || !IsTTY(f) {
		return nil
	}
	label = Clean(label)
	var last int64
	return func(done, total int64) {
		if done-last < 64<<10 && done != total {
			return
		}
		last = done
		if total > 0 {
			pct := float64(done) / float64(total) * 100
			fmt.Fprintf(p.Err, "\r  %s %5.1f%% (%s / %s)   ", label, pct, human(done), human(total))
			if done >= total {
				fmt.Fprint(p.Err, "\r\033[K")
			}
		} else {
			fmt.Fprintf(p.Err, "\r  %s %s   ", label, human(done))
		}
	}
}

func human(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(u), 0
	for m := n / u; m >= u; m /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (p *Printer) paint(code, s string) string {
	if !p.Color {
		return s
	}
	return "\033[" + code + "m" + s + "\033[0m"
}
func (p *Printer) bold(s string) string { return p.paint("1", s) }
func (p *Printer) dim(s string) string  { return p.paint("2", s) }

// Bold, Dim and Green expose styling to commands.
func (p *Printer) Bold(s string) string  { return p.bold(s) }
func (p *Printer) Dim(s string) string   { return p.dim(s) }
func (p *Printer) Green(s string) string { return p.paint("32", s) }
func (p *Printer) Yellow(s string) string {
	return p.paint("33", s)
}
func (p *Printer) Red(s string) string { return p.paint("31", s) }
