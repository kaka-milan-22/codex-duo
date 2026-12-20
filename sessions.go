package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
)

// Look only in this user's Duo namespace. No project walk, Git invocation
// or change to the caller's working directory is needed.
func projectDirs() ([]string, error) {
	base, prefix := filepath.Split(projectPrefix())
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	suffix := regexp.MustCompile("^[0-9a-f]{24}$")
	var dirs []string
	for _, entry := range entries {
		key, ok := strings.CutPrefix(entry.Name(), prefix)
		if ok && suffix.MatchString(key) && entry.IsDir() {
			dirs = append(dirs, filepath.Join(base, entry.Name()))
		}
	}
	return dirs, nil
}

// A registry can outlive its project, its tmux server and many old runs.
// A manifest is a candidate only. load and stop still check the live server.
func managedCandidate(dir string) (session, error) {
	var s session
	socket := dir + "/tmux.sock"
	if ok, err := hasDuoSocket(socket); err != nil || !ok {
		return s, err
	}
	if err := readRegistryJSON(dir+"/session.json", &s); err != nil {
		// tmux leaves its socket behind after shutdown. A live server
		// without a usable manifest must not be reported as offline.
		if socketGone(socket) {
			return session{}, nil
		}
		return session{}, fmt.Errorf("cannot verify tmux ownership: %w", err)
	}
	if !filepath.IsAbs(s.Root) || filepath.Clean(s.Root) != s.Root || projectDir(s.Root) != dir {
		return session{}, errors.New("project path does not match Duo registry")
	}
	return s, nil
}

func manageAll(action string, dirs []string, out io.Writer) error {
	var candidates []session
	var failures []error
	var manual []agent
	for _, dir := range dirs {
		if err := checkPrivateDir(dir); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", dir, err))
			continue
		}
		s, err := managedCandidate(dir)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", dir, err))
		} else if s.Root != "" {
			candidates = append(candidates, s)
		} else if action == "status" {
			manual = append(manual, manualAgents(dir)...)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Root < candidates[j].Root })
	count := 0
	for _, s := range candidates {
		found, err := s.manageCandidate(action, out)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", s.Root, err))
		} else if found {
			count++
		} else if action == "status" {
			manual = append(manual, manualAgents(projectDir(s.Root))...)
		}
	}
	for _, a := range manual {
		fmt.Fprintf(out, "%s · Manual %s · %s  pid=%d  %s\n", a.Root, a.Role, a.Name, a.PID, a.Status)
	}
	if len(failures) != 0 {
		return errors.Join(failures...)
	}
	if count == 0 && len(manual) == 0 {
		fmt.Fprintln(out, "No managed Duo sessions running")
	}
	return nil
}

func (candidate session) manageCandidate(action string, out io.Writer) (bool, error) {
	dir := projectDir(candidate.Root)
	if err := checkPrivateDir(dir); err != nil {
		return false, err
	}
	// Never hold two project locks or let a busy project block the rest.
	lock, err := lockLifecycle(dir, syscall.LOCK_EX|syscall.LOCK_NB)
	if err != nil {
		return false, fmt.Errorf("cannot lock project: %w", err)
	}
	defer lock.Close()
	s := session{Root: candidate.Root}
	found, err := s.load()
	if err != nil || !found {
		return false, err
	}
	if s.signature() != candidate.signature() {
		return false, errors.New("session changed during discovery, retry")
	}
	if action == "down" {
		if err := s.stop(); err != nil {
			return false, err
		}
		fmt.Fprintln(out, "Stopped", s.Root, "·", sessionName(s.Root))
		return true, nil
	}
	ui, err := s.uiStatus()
	if err != nil {
		return false, err
	}
	fmt.Fprintln(out, s.Root, "· UI ·", ui)
	if err := checkPrivateDir(s.Dir); err != nil {
		return false, err
	}
	return true, s.describe(out, true)
}
