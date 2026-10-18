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

// Logf prints verbose diagnostics to stderr, redacted.
func (p *Printer) Logf(format string, a ...any) {
	if !p.Verbose {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	fmt.Fprintln(p.Err, p.dim("· "+Redact(fmt.Sprintf(format, a...))))
}

// Infof prints a status line to stderr unless quiet.
func (p *Printer) Infof(format string, a ...any) {
	if p.Quiet {
		return
	}
	fmt.Fprintln(p.Err, fmt.Sprintf(format, a...))
}

// Warnf prints a warning to stderr.
func (p *Printer) Warnf(format string, a ...any) {
	fmt.Fprintln(p.Err, p.paint("33", "warning:")+" "+fmt.Sprintf(format, a...))
}

// Errorf prints an error to stderr (redacted).
func (p *Printer) Errorf(msg string) {
	fmt.Fprintln(p.Err, p.paint("31", "error:")+" "+Redact(msg))
}

// Successf prints a success line to stderr.
func (p *Printer) Successf(format string, a ...any) {
	if p.Quiet {
		return
	}
	fmt.Fprintln(p.Err, p.paint("32", "✓")+" "+fmt.Sprintf(format, a...))
}

// Printf writes primary output to stdout.
func (p *Printer) Printf(format string, a ...any) { fmt.Fprintf(p.Out, format, a...) }

// Println writes primary output to stdout.
func (p *Printer) Println(a ...any) { fmt.Fprintln(p.Out, a...) }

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
		fmt.Fprintln(tw, strings.Join(r, "\t"))
	}
	tw.Flush()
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
	fmt.Fprintf(p.Err, "%s [y/N] ", question)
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
