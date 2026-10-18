package ui

import (
	"bytes"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	secrets := []string{
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"github_pat_11ABCDEFG0abcdefghijklmnop_qrstuvwxyz",
		"glpat-abcdefghijklmnop",
		"gho_abcdefghijklmnopqrstuvwxyz012345",
	}
	for _, s := range secrets {
		out := Redact("failed with token " + s + " in request")
		if strings.Contains(out, s) {
			t.Errorf("secret leaked: %q", out)
		}
	}
	for _, in := range []string{
		"Authorization: Bearer abcdef0123456789abcdef",
		"PRIVATE-TOKEN: supersecretvalue123",
		"https://user:p4ssw0rd@github.com/a/b",
		"Bearer abcdefghijklmnop12345",
	} {
		out := Redact(in)
		for _, leak := range []string{"abcdef0123456789abcdef", "supersecretvalue123", "p4ssw0rd", "abcdefghijklmnop12345"} {
			if strings.Contains(out, leak) {
				t.Errorf("Redact(%q) leaked %q: %q", in, leak, out)
			}
		}
	}
	if got := Redact("plain message about owner/repo"); got != "plain message about owner/repo" {
		t.Errorf("clean text modified: %q", got)
	}
}

func TestCleanNeutralizesTerminalAttacks(t *testing.T) {
	cases := map[string]string{
		"v1.0.0":                          "v1.0.0",
		"ok\x1b]0;pwned\x07title":         "oktitle",         // OSC window title
		"a\x1b]8;;https://evil\x1b\\link": "alink",           // OSC 8 hyperlink
		"hide\x1b[8mme":                   "hideme",          // conceal
		"x\x1b[2J\x1b[Hy":                 "xy",              // clear screen, cursor home
		"safe\rEVIL":                      "safeEVIL",        // carriage return overwrite
		"a\x00b\x07c\x7fd":                "abcd",            // NUL, BEL, DEL
		"‮exe.txt":                        "exe.txt",         // right-to-left override
		"bad\xffutf8":                     "bad�utf8",        // invalid UTF-8
		"c1\u009b31m":                     "c131m",           // 8-bit CSI
		"line1\nline2\tx":                 "line1\nline2\tx", // kept
		"\x1b[32m✓\x1b[0m ours":           "\x1b[32m✓\x1b[0m ours",
		"trailing\x1b":                    "trailing",
		"日本語 ok":                          "日本語 ok",
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrinterCleansEverything(t *testing.T) {
	var out, errb bytes.Buffer
	p := &Printer{Out: &out, Err: &errb}
	evil := "x\x1b]0;t\x07\x1b[8m\r"
	p.Infof("%s", evil)
	p.Warnf("%s", evil)
	p.Errorf(evil)
	p.Successf("%s", evil)
	p.Printf("%s\n", evil)
	p.Println(evil)
	p.Table([]string{"A"}, [][]string{{evil}})
	for _, s := range []string{out.String(), errb.String()} {
		if strings.ContainsAny(s, "\x1b\r\x07") {
			t.Errorf("unsafe bytes reached the terminal: %q", s)
		}
	}
}
