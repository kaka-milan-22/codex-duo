package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectIdentity(t *testing.T) {
	tempRepo(t)
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir("sub folder", 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir("sub folder"); err != nil {
		t.Fatal(err)
	}
	sub, err := projectRoot()
	if err != nil || sub != root {
		t.Fatal(root, sub, err)
	}
	scope, cwd, err := sessionPaths()
	if err != nil || scope != root || cwd != filepath.Join(root, "sub folder") {
		t.Fatal("nested session lost its project or launch directory", scope, cwd, err)
	}
	if sessionName("/a/same") == sessionName("/b/same") || strings.ContainsAny(sessionName("/a/dir:a.b c"), ".: ") {
		t.Fatal("unsafe or ambiguous name")
	}
	for _, args := range [][]string{{"--worker", "A"}, {"--master", "bad;name"}, {"--master", "A", "--worker", "a"}} {
		if integration("up", args) == nil {
			t.Fatal(args)
		}
	}
}
func TestRegistryProjection(t *testing.T) {
	h := newHarness()
	p := pane{Role: "master", Name: "A", Pane: "%19", PID: os.Getpid()}
	s := session{Dir: t.TempDir(), Root: "/project", Server: "87", ID: "$42"}
	t.Setenv("TMUX_PANE", p.Pane)
	t.Setenv("TMUX", s.tmuxEnv())
	h.cfg.root = s.Root
	v := view{path: filepath.Join(s.Dir, "master.json")}
	check := func(want string) {
		t.Helper()
		h.publish()
		v.update(h.loop)
		got, err := s.state(p)
		if err != nil || got.Indicator != want {
			t.Fatal(want, got, err)
		}
	}
	check("idle")
	h.turn = "turn"
	check("working")
	h.approvals = map[string]bool{"rpc": true}
	check("waiting")
	h.approvals = nil
	h.turn = ""
	h.current = &task{ID: "task", State: "ASSIGNED"}
	check("background")
	h.current = nil
	h.lastTurn = "completed"
	check("done")
	h.lastTurn = "failed"
	check("error")
	p.PID++
	if _, err := s.state(p); err == nil {
		t.Fatal("stale state accepted")
	}
}
func TestPairRequiresBothThreadsAndPIDs(t *testing.T) {
	a := paneState{Agent: agent{Thread: "th1", PID: 1}, PeerThread: "th2", PeerPID: 2}
	b := paneState{Agent: agent{Thread: "th2", PID: 2}, PeerThread: "th1", PeerPID: 1}
	if !paired(a, b) {
		t.Fatal("expected pair")
	}
	b.PeerPID = 3
	if paired(a, b) {
		t.Fatal("stale peer")
	}
	b.PeerPID = 1
	b.PeerThread = "old"
	if paired(a, b) {
		t.Fatal("stale thread")
	}
}
func TestTargetNeverUsesFocus(t *testing.T) {
	s := session{ID: "$14", Server: "823", Root: "/my repo"}
	p := pane{Role: "worker", Name: "R", Pane: "%17"}
	args := target(s, p)
	if len(args) != 4 || args[0] != "--tmux" || args[1] != s.socket()+",823,14" || args[2] != "--tmux-pane" || args[3] != "%17" {
		t.Fatal(args)
	}
	t.Setenv("ITERM_SESSION_ID", "unrelated")
	t.Setenv("TERM_SESSION_ID", "unrelated")
	t.Setenv("TMUX", "unrelated")
	t.Setenv("TMUX_PANE", "%3")
	cmd := s.command(context.Background(), "list-clients")
	for _, e := range cmd.Env {
		k, _, _ := strings.Cut(e, "=")
		switch k {
		case "TMUX", "TMUX_PANE", "ITERM_SESSION_ID", "TERM_SESSION_ID":
			t.Fatal("leaked", k)
		}
	}
}

func TestTmuxRefusesUnknownResources(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux unavailable")
	}
	root := t.TempDir()
	dir := projectDir(root)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	s := session{Root: root, Dir: dir + "/run-test"}
	row, err := s.tmux("new-session", "-d", "-P", "-F", "#{session_id} #{pid}", "-s", sessionName(root), "/bin/cat")
	if err != nil {
		t.Fatal(err)
	}
	defer s.tmux("kill-server") // isolated test-only socket in a newly created 0700 directory
	parts := strings.Fields(row)
	s.ID, s.Server = parts[0], parts[1]
	if _, err = s.load(); err == nil {
		t.Fatal("foreign Session accepted")
	}
	if err = s.stop(); err == nil {
		t.Fatal("foreign Session destroyed")
	}
	if _, err = s.tmux("set-option", "-t", s.ID, "@duo_owner", filepath.Base(s.Dir)); err != nil {
		t.Fatal(err)
	}
	if err = s.stop(); err == nil {
		t.Fatal("unknown pane destroyed")
	}
	if _, err = s.tmux("has-session", "-t", s.ID); err != nil {
		t.Fatal(err)
	}
}
