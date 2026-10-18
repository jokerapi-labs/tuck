// Package gitrefs resolves a tag or branch to a commit SHA over Git's smart
// HTTP protocol (v2 ls-refs). Unlike a host's REST API this is not subject to
// API rate limits, and it works against any Git server, which makes it the
// natural resolver for the generic Git adapter too.
package gitrefs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// ErrNotFound means the server answered but has no such tag or branch.
var ErrNotFound = errors.New("ref not found")

var shaRe = regexp.MustCompile(`^[0-9a-f]{40}$|^[0-9a-f]{64}$`)

const maxBody = 1 << 20

func pkt(s string) string { return fmt.Sprintf("%04x%s", len(s)+4, s) }

// Resolve returns the commit SHA for refs/tags/<ref> (peeling annotated tags)
// or, failing that, refs/heads/<ref>. repoURL is the clone URL without a
// trailing ".git", e.g. https://github.com/sharkdp/bat. It sends no
// credentials, so it only sees public repositories.
func Resolve(ctx context.Context, client *http.Client, repoURL, ref, userAgent string) (string, error) {
	if strings.ContainsAny(ref, " \t\r\n\x00") || ref == "" {
		return "", fmt.Errorf("invalid ref %q", ref)
	}
	body := pkt("command=ls-refs\n") + "0001" + pkt("peel\n") +
		pkt("ref-prefix refs/tags/"+ref+"\n") + pkt("ref-prefix refs/heads/"+ref+"\n") + "0000"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(repoURL, "/")+".git/git-upload-pack", strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	req.Header.Set("Accept", "application/x-git-upload-pack-result")
	req.Header.Set("Git-Protocol", "version=2")
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("git server returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", err
	}
	return parse(data, ref)
}

func parse(data []byte, ref string) (string, error) {
	var tagSHA, headSHA string
	for len(data) >= 4 {
		n, err := strconv.ParseUint(string(data[:4]), 16, 32)
		if err != nil {
			return "", errors.New("malformed git response")
		}
		if n < 4 { // flush (0), delim (1), response-end (2)
			data = data[4:]
			continue
		}
		if int(n) > len(data) {
			return "", errors.New("truncated git response")
		}
		line := strings.TrimRight(string(data[4:n]), "\n")
		data = data[n:]
		fields := strings.Fields(line)
		if len(fields) < 2 || !shaRe.MatchString(fields[0]) {
			if strings.HasPrefix(line, "ERR ") {
				return "", errors.New(strings.TrimPrefix(line, "ERR "))
			}
			continue
		}
		oid, name := fields[0], fields[1]
		for _, attr := range fields[2:] {
			if p, ok := strings.CutPrefix(attr, "peeled:"); ok && shaRe.MatchString(p) {
				oid = p
			}
		}
		switch name {
		case "refs/tags/" + ref:
			tagSHA = oid
		case "refs/heads/" + ref:
			headSHA = oid
		}
	}
	switch {
	case tagSHA != "":
		return tagSHA, nil
	case headSHA != "":
		return headSHA, nil
	}
	return "", ErrNotFound
}
