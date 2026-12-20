package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	maxDiff       = 192 << 10 // individual files, Git metadata and release documents
	maxPatchBytes = 4 << 20   // per source: tracked patch and synthetic additions
)

type fileStamp struct {
	Mode os.FileMode
	Hash [32]byte
}
type baselineFiles map[string]fileStamp

type snapshot struct {
	stamps    map[string]fileStamp
	untracked baselineFiles
	ID, Head  string
	Files     []string
	Diff      string
	Read      string
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9_./@+-]+$`)
var secretName = regexp.MustCompile(`(?i)^([.]env([.].*|rc)?|.*[.](key|pem|p12|pfx|kdbx)|kubeconfig.*|terraform[.]tfstate.*|secrets[.]ya?ml|[.](netrc|npmrc|pypirc|git-credentials))$`)

func allowed(name string) bool {
	return safeName.MatchString(name) && reportablePath(name)
}

// A path in a JSON report is data. Only strict review also needs the
// narrower character set for paths embedded in verification commands.
func reportablePath(name string) bool {
	if filepath.IsAbs(name) || filepath.Clean(name) != name || strings.ContainsAny(name, "\x00\r\n") {
		return false
	}
	for _, s := range strings.Split(name, "/") {
		if s == ".." || s == "." || s == ".git" || secretName.MatchString(s) {
			return false
		}
	}
	return true
}

// The index and actual on-disk bytes both participate, even for staged changes
// reverted in the worktree. No temporary index or Git writes.
func capture() (snapshot, error) { return captureForReview(nil) }

func captureForReview(base baselineFiles) (snapshot, error) {
	return captureSnapshot(base, false)
}

// Always hash the entire tree, including unchanged untracked files. Only
// omit those files from ordinary reviews. An explicit re-review includes
// them without losing the original baseline or its missing-file checks.
func captureSnapshot(base baselineFiles, reviewExisting bool) (snapshot, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := snapshot{stamps: map[string]fileStamp{}, untracked: baselineFiles{}}
	gitOutput := func(limit int, args ...string) (string, error) {
		c := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "--no-pager"}, args...)...)
		r, err := c.StdoutPipe()
		if err != nil {
			return "", err
		}
		if err = c.Start(); err != nil {
			return "", err
		}
		b, readErr := io.ReadAll(io.LimitReader(r, int64(limit)+1))
		r.Close()
		waitErr := c.Wait()
		if len(b) > limit {
			return "", fmt.Errorf("git %s output exceeds %d bytes", args[0], limit)
		}
		if readErr != nil || waitErr != nil {
			return "", fmt.Errorf("git %s failed", args[0])
		}
		return string(b), nil
	}
	git := func(args ...string) (string, error) { return gitOutput(maxDiff, args...) }
	root, err := git("rev-parse", "--show-prefix")
	if err != nil || root != "\n" {
		return s, fmt.Errorf("strict review and delivery require a Git worktree root")
	}
	head, err := git("rev-parse", "--verify", "HEAD")
	if err != nil {
		if _, err = git("symbolic-ref", "HEAD"); err != nil {
			return s, err
		}
		s.Head = "unborn"
	} else {
		s.Head = strings.TrimSpace(head)
	}
	status, err := git("status", "--porcelain=v1", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return s, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", s.Head, status)
	var extra, selected strings.Builder
	var read []string
	for _, entry := range strings.Split(status, "\x00") {
		if entry == "" {
			continue
		}
		if len(entry) < 4 || !allowed(entry[3:]) || strings.Contains(entry[:2], "U") || entry[:2] == "AA" || entry[:2] == "DD" {
			return s, fmt.Errorf("sensitive, unsupported or conflicted path; review disabled")
		}
		name := entry[3:]
		info, err := os.Lstat(name)
		if os.IsNotExist(err) && strings.Contains(entry[:2], "D") {
			s.Files = append(s.Files, name)
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxDiff {
			return s, fmt.Errorf("unsupported file type or size: %s", name)
		}
		b, err := os.ReadFile(name)
		if err != nil || bytes.IndexByte(b, 0) >= 0 {
			return s, fmt.Errorf("binary or unreadable: %s", name)
		}
		stamp := fileStamp{info.Mode(), sha256.Sum256(b)}
		s.stamps[name] = stamp
		fmt.Fprintf(h, "%s\x00%d\x00%x\x00", name, stamp.Mode, stamp.Hash)
		skip := false
		if entry[:2] == "??" {
			s.untracked[name] = stamp
			skip = !reviewExisting && base[name] == stamp
		}
		if s.Head == "unborn" || entry[:2] == "??" {
			part := fmt.Sprintf("\n--- /dev/null\n+++ b/%s\n+%s\n", name, strings.ReplaceAll(string(b), "\n", "\n+"))
			extra.WriteString(part)
			if extra.Len() > maxPatchBytes {
				return s, fmt.Errorf("snapshot additions exceed %d bytes", maxPatchBytes)
			}
			if !skip {
				selected.WriteString(part)
			}
		}
		if !skip {
			s.Files = append(s.Files, name)
			read = append(read, name)
		}
	}
	for name := range base {
		if _, err := os.Lstat(name); err != nil {
			return s, fmt.Errorf("pre-existing untracked file missing: %s", name)
		}
	}
	if s.Head != "unborn" && len(s.Files) > 0 {
		s.Diff, err = gitOutput(maxPatchBytes, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "HEAD", "--")
		if err != nil {
			return s, err
		}
	}
	index, err := git("diff", "--cached", "--raw", "--no-abbrev", "-z", "--no-renames", "--no-ext-diff", "--no-textconv")
	if err != nil {
		return s, err
	}
	fmt.Fprintf(h, "%s\x00%s", index, s.Diff)
	io.WriteString(h, extra.String())
	s.Diff += selected.String()
	if len(read) > 0 {
		s.Read = "cat -- " + strings.Join(read, " ")
	}
	s.ID = fmt.Sprintf("%x", h.Sum(nil))
	return s, nil
}
