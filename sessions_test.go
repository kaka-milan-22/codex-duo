package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// Always give manageAll an explicit list of fresh test registries. Never
// run down --all against the developer's actual set of projects.
func testRegistry(t *testing.T) (string, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "same name")
	dir := projectDir(root)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return root, dir
}

// Real, isolated tmux servers with cat in place of the two Codex processes.
func testManagedSession(t *testing.T) session {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	root, dir := testRegistry(t)
	s := session{Root: root, Dir: dir + "/run-test"}
	if err := os.Mkdir(s.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	for i, role := range []string{"master", "worker"} {
		args := []string{"new-session", "-s", sessionName(root)}
		if i == 1 {
			args = []string{"new-window", "-t", s.ID + ":"}
		}
		row, err := s.tmux(append(args, "-d", "-P", "-F", paneFormat, "/bin/cat")...)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			t.Cleanup(func() { s.tmux("kill-server") })
		}
		p := pane{Role: role, Name: []string{"Lead", "Dev"}[i]}
		var dead int
		if _, err := fmt.Sscan(row, &s.ID, &s.Server, &p.Window, &p.Pane, &p.PID, &dead); err != nil {
			t.Fatal(err)
		}
		s.Panes = append(s.Panes, p)
	}
	if _, err := s.tmux("set-option", "-t", s.ID, "@duo_owner", filepath.Base(s.Dir)); err != nil {
		t.Fatal(err)
	}
	for i, p := range s.Panes {
		other := s.Panes[1-i]
		state := paneState{
			Agent: agent{Role: p.Role, Name: p.Name, PID: p.PID, Root: root, Status: "IDLE", Thread: p.Name},
			Pane:  p.Pane, TMUX: s.tmuxEnv(), PeerPID: other.PID, PeerThread: other.Name,
		}
		if err := writeJSON(filepath.Join(s.Dir, p.Role+".json"), state); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeJSON(s.manifest(), s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestManageAllProjects(t *testing.T) {
	a, b := testManagedSession(t), testManagedSession(t)
	dirs := []string{projectDir(b.Root), projectDir(a.Root)}
	all, err := projectDirs()
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		if !slices.Contains(all, dir) {
			t.Fatalf("registry not discovered: %s", dir)
		}
	}
	var out bytes.Buffer
	if err := manageAll("status", dirs, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{a.Root, b.Root, "UI · detached", "Master · Lead", "Worker · Dev", "pid=", "IDLE"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q in %s", want, &out)
		}
	}
	out.Reset()
	if err := manageAll("down", dirs, &out); err != nil || strings.Count(out.String(), "Stopped ") != 2 {
		t.Fatal(err, &out)
	}
	for _, s := range []session{a, b} {
		if _, err := s.tmux("has-session", "-t", s.ID); err == nil {
			t.Fatal("session survived down", s.Root)
		}
	}
	for _, action := range []string{"status", "down"} {
		out.Reset()
		if err := manageAll(action, dirs, &out); err != nil || !strings.Contains(out.String(), "No managed") {
			t.Fatal(action, err, &out)
		}
	}
}

func TestManageAllPartialFailure(t *testing.T) {
	a, b := testManagedSession(t), testManagedSession(t)
	a.Panes[0].PID++
	if err := writeJSON(a.manifest(), a); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := manageAll("down", []string{projectDir(a.Root), projectDir(b.Root)}, &out)
	if err == nil || !strings.Contains(err.Error(), a.Root) || !strings.Contains(out.String(), "Stopped "+b.Root) {
		t.Fatal(err, &out)
	}
	if _, err := a.tmux("has-session", "-t", a.ID); err != nil {
		t.Fatal("unrecognized pane destroyed", err)
	}
}

func TestManageAllSkipsUnverifiedSessions(t *testing.T) {
	s := testManagedSession(t)
	dir := projectDir(s.Root)
	reject := func(reason string) {
		t.Helper()
		if err := manageAll("down", []string{dir}, io.Discard); err == nil {
			t.Fatalf("accepted %s", reason)
		}
		if _, err := s.tmux("has-session", "-t", s.ID); err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
	}
	lock, err := lockLifecycle(dir, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	reject("busy project")
	lock.Close()

	previous := s
	previous.Dir = dir + "/run-replaced"
	if _, err := previous.manageCandidate("down", io.Discard); err == nil {
		t.Fatal("stopped a different run")
	}
	if err := os.Rename(s.manifest(), dir+"/saved"); err != nil {
		t.Fatal(err)
	}
	reject("missing manifest on a live server")
	if err := os.Symlink(dir+"/saved", s.manifest()); err != nil {
		t.Fatal(err)
	}
	reject("symlinked manifest")
	wrong := s
	wrong.Root += "-other"
	if err := writeJSON(s.manifest(), wrong); err != nil {
		t.Fatal(err)
	}
	reject("wrong project")
}

func TestManageAllManual(t *testing.T) {
	root, dir := testRegistry(t)
	lock, err := os.Create(dir + "/worker.lock")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	v := paneState{Agent: agent{Root: root, Role: "worker", Name: "Dev", PID: os.Getpid(), Status: "IDLE"}}
	if err := writeJSON(dir+"/manual-worker.json", v); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	for _, action := range []string{"status", "down", "status"} {
		out.Reset()
		if err := manageAll(action, []string{dir}, &out); err != nil || strings.Contains(out.String(), "Manual worker") != (action == "status") {
			t.Fatal(action, err, &out)
		}
	}
	lock.Close()
	out.Reset()
	if err := manageAll("status", []string{dir}, &out); err != nil || strings.Contains(out.String(), "Manual") {
		t.Fatal("stale manual agent", err, &out)
	}
}
