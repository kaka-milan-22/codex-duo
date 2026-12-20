package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A read-only projection of the V2 registry. No commands or decisions flow
// back into the event loop from these files or the UI.
type paneState struct {
	Agent                                                  agent
	PeerThread, Turn, Task, LastState, Snapshot, Indicator string
	PeerPID, Reworks                                       int
	Pane, TMUX                                             string
}

type view struct {
	path string
	last paneState
}

func newView(c config) *view {
	dir := os.Getenv("CODEX_DUO_RUN")
	os.Unsetenv("CODEX_DUO_RUN")
	if dir == "" {
		return &view{path: filepath.Join(projectDir(c.root), "manual-"+c.role+".json")}
	}
	if filepath.Dir(dir) != projectDir(c.root) || !strings.HasPrefix(filepath.Base(dir), "run-") ||
		c.logPath != filepath.Join(dir, c.role+".jsonl") || os.Getenv("TMUX_PANE") == "" {
		return nil
	}
	return &view{path: filepath.Join(dir, c.role+".json")}
}

func (v *view) update(l *loop) {
	if v == nil {
		return
	}
	self := l.registry[l.cfg.name]
	s := paneState{Agent: self, PeerThread: l.peer.Thread, PeerPID: l.peer.PID, Turn: l.turn, LastState: l.lastState, Snapshot: l.lastSnapshot,
		Pane: os.Getenv("TMUX_PANE"), TMUX: os.Getenv("TMUX")}
	if l.current != nil {
		s.Task, s.Reworks = l.current.State, l.current.Round
	}
	switch {
	case self.Status == "WAITING_APPROVAL":
		s.Indicator = "waiting"
	case self.Status == "BUSY":
		s.Indicator = "working"
	case self.Role == "worker" && (s.Task == "REVIEW_PENDING" || s.Task == "REVIEWING") && l.lastTurn == "completed":
		s.Indicator = "done"
	case s.Task != "":
		s.Indicator = "background"
	case l.lastTurn == "failed" || l.lastState == "FAILED" || l.lastState == "INTERRUPTED" || l.lastState == "TIMEOUT" || strings.Contains(l.lastDelivery, "FAILED"):
		s.Indicator = "error"
	case l.lastTurn == "completed":
		s.Indicator = "done"
	default:
		s.Indicator = "idle"
	}
	if v.last != s {
		if err := writeJSON(v.path, s); err == nil {
			v.last = s
		}
	}
}
func writeJSON(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// Discovery reads records from more than one project. Do not follow links
// or block on a pipe in place of a registry file.
func readRegistryJSON(path string, v any) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || int(st.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return errors.New("unsafe registry file")
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (s session) state(p pane) (paneState, error) {
	var v paneState
	err := readRegistryJSON(filepath.Join(s.Dir, p.Role+".json"), &v)
	if err != nil {
		return v, err
	}
	if v.Agent.Name != p.Name || v.Agent.Role != p.Role || v.Agent.PID != p.PID || v.Agent.Root != s.Root || v.Agent.Safe != s.Safe ||
		v.Pane != p.Pane || v.TMUX != s.tmuxEnv() {
		return paneState{}, fmt.Errorf("registry identity mismatch for %s", p.Role)
	}
	return v, nil
}
func paired(a, b paneState) bool {
	return a.Agent.Thread != "" && b.Agent.Thread != "" && a.Agent.Thread != b.Agent.Thread &&
		a.PeerThread == b.Agent.Thread && b.PeerThread == a.Agent.Thread && a.PeerPID == b.Agent.PID && b.PeerPID == a.Agent.PID
}

func showRole(name string, noAuto bool, root string, protocol int) {
	if protocol == 0 {
		fmt.Printf("Project %s · Master %s · Role Protocol unavailable (older session)\n", filepath.Base(root), name)
		return
	}
	mode := "Enabled"
	if noAuto {
		mode = "Disabled"
	}
	fmt.Printf("Project %s · Master %s · Role Protocol v%d · Auto Delegation %s\n", filepath.Base(root), name, protocol, mode)
}
func printLifecycle(root string) error {
	var q []queuedTask
	if err := readJSON(projectDir(root)+"/waiting.json", &q); err == nil {
		for _, item := range q {
			fmt.Printf("Queued %s · owner=%s · %s\n", item.ID, item.Target, item.Dispatch)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	c, err := (journal{projectDir(root)}).read()
	if err != nil {
		return err
	}
	t := c.Task
	if t.ID == "" {
		return nil
	}
	e := c.latest()
	pending := 0
	for _, v := range c.Events {
		if v.Ack == "" {
			pending++
		}
	}
	if terminal(t.State) && c.Notified == "" && pending == 0 {
		pending++
	}
	if t.Dispatch != "" {
		fmt.Printf("Assignment %s · owner=%s · mode=%s · reworks=%d · %.120q\n", t.Dispatch, t.Target, t.ReviewMode, t.Round, t.Objective)
	}
	source := "—"
	if t.Report != nil {
		source = t.Report.Source
	}
	state := t.State
	if state == "PASS" && t.strict() && (len(c.Steps) == 0 || c.CommittedSnapshot != "" || c.Notified != "") {
		s, err := snapshotAt(root)
		if err != nil || s.ID != c.expectedSnapshot() {
			state = "STALE"
		}
	}
	fmt.Printf("Task %s · attempt=%d · %s → %s · %s · seq=%d\n", t.ID, t.attempt(), e.Before, state, e.Time, e.Seq)
	fmt.Printf("Report %s · review=%s · pending=%d · event=%s · commands=%d\n", source, state, pending, e.ID, len(c.Commands))
	if terminal(state) && state != "PASS" {
		fmt.Printf("Reason · %s\n", strings.Join(strings.Fields(t.Reason), " "))
	}
	for _, v := range c.Steps {
		fmt.Printf("Delivery %s · %s · %s %s\n", v.Phase, v.Result, v.Commit, v.Reason)
	}
	return nil
}

// A stale file alone is not a live manual agent. Require both the role
// lock and the recorded process to still exist.
func manualAgents(dir string) []agent {
	var agents []agent
	for _, role := range []string{"master", "worker"} {
		f, e := os.OpenFile(filepath.Join(dir, role+".lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if e != nil {
			continue
		}
		locked := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) == syscall.EWOULDBLOCK
		f.Close()
		var s paneState
		if !locked || readRegistryJSON(filepath.Join(dir, "manual-"+role+".json"), &s) != nil || s.Agent.Role != role ||
			!filepath.IsAbs(s.Agent.Root) || projectDir(s.Agent.Root) != dir || !alive(s.Agent.PID) {
			continue
		}
		agents = append(agents, s.Agent)
	}
	return agents
}

func manualStatus(root string) error {
	agents := manualAgents(projectDir(root))
	for _, a := range agents {
		if a.Role == "master" {
			showRole(a.Name, a.NoAuto, root, a.RoleVersion)
		}
		fmt.Printf("Manual %s · %s pid=%d %s thread=%s\n", a.Role, a.Name, a.PID, a.Status, a.Thread)
	}
	if len(agents) == 0 {
		fmt.Println("Managed Duo OFFLINE ·", sessionName(root))
	}
	return printLifecycle(root)
}
