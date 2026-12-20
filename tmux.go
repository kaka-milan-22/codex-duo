package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

type pane struct {
	Role, Name, Window, Pane string
	PID                      int
}

func (p pane) title() string {
	if p.Role == "master" {
		return "Master · " + p.Name
	}
	return "Worker · " + p.Name
}

type session struct {
	Root, Dir, ID, Server      string
	Safe, NoAuto, StrictReview bool
	Panes                      []pane
}

var unsafeLabel = regexp.MustCompile("[^a-zA-Z0-9_-]+")

func sessionName(root string) string {
	hash := sha256.Sum256([]byte(root))
	label := unsafeLabel.ReplaceAllString(filepath.Base(root), "-")
	if len(label) > 30 {
		label = label[:30]
	}
	return fmt.Sprintf("duo-%s-%x", label, hash[:12])
}
func (s session) socket() string { return projectDir(s.Root) + "/tmux.sock" }
func (s session) tmuxEnv() string {
	return s.socket() + "," + s.Server + "," + strings.TrimPrefix(s.ID, "$")
}
func (s session) manifest() string { return projectDir(s.Root) + "/session.json" }

func projectRoot() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", errors.New("run from inside a Git worktree")
	}
	return filepath.EvalSymlinks(strings.TrimSuffix(string(out), "\n"))
}

// Share one session across a Git worktree. Outside Git the physical
// directory is the project. Manual Codex terminals keep their launch cwd.
func sessionPaths() (root, cwd string, err error) {
	wd, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	cwd, err = filepath.EvalSymlinks(wd)
	if err != nil {
		return "", "", err
	}
	root, err = projectRoot()
	if err != nil {
		root = cwd
	}
	return root, cwd, nil
}

func integrationCommand(cmd string) bool {
	switch cmd {
	case "up", "status", "attach", "detach", "down", "doctor":
		return true
	}
	return false
}

func integration(action string, args []string) error {
	f := flag.NewFlagSet("codex-duo "+action, flag.ContinueOnError)
	var master, worker string
	var safe, noAuto, strictReview, all bool
	if action == "status" {
		f.BoolVar(&all, "all", false, "list live managed sessions and manual agents across all projects for this user")
	}
	if action == "down" {
		f.BoolVar(&all, "all", false, "stop this user's managed sessions across all projects, interrupting active tasks")
	}
	if action == "up" {
		f.StringVar(&master, "master", "A", "Master name")
		f.StringVar(&worker, "worker", "B", "Worker name")
		f.BoolVar(&noAuto, "no-auto-delegate", false, "require explicit @Worker")
		f.BoolVar(&safe, "safe", false, "enforce workspace-write/on-request for both agents (default native Codex)")
		f.BoolVar(&strictReview, "strict-review", false, "require snapshot and verification evidence for all assignments")
	}
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", f.Arg(0))
	}
	if action == "doctor" {
		return doctor()
	}
	if action == "up" && (!validName.MatchString(master) || !validName.MatchString(worker) || strings.EqualFold(master, worker)) {
		return errors.New("two distinct valid agent names required")
	}
	if _, err := exec.LookPath("tmux"); err != nil && action != "status" {
		return errors.New("tmux required for managed sessions. Install tmux or use master / worker directly")
	}
	if all {
		dirs, err := projectDirs()
		if err != nil {
			return err
		}
		return manageAll(action, dirs, os.Stdout)
	}
	root, _, err := sessionPaths()
	if err != nil {
		return err
	}
	dir := projectDir(root)
	if err = privateDir(dir); err != nil {
		return err
	}
	lock, err := lockLifecycle(dir, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	s := session{Root: root}
	found, err := s.load()
	if err != nil {
		return err
	}
	if !found {
		if action != "up" {
			if action == "status" {
				return manualStatus(root)
			}
			fmt.Println("Managed Duo OFFLINE ·", sessionName(root))
			if action == "attach" {
				return errors.New("start with codex-duo up")
			}
			return nil
		}
		s.Safe, s.NoAuto, s.StrictReview = safe, noAuto, strictReview
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGHUP, syscall.SIGTERM)
		err = s.create(ctx, master, worker)
		cancel()
		if err != nil {
			return err
		}
	} else if action == "up" {
		conflict := false
		f.Visit(func(opt *flag.Flag) {
			switch opt.Name {
			case "master":
				conflict = conflict || s.Panes[0].Name != master
			case "worker":
				conflict = conflict || s.Panes[1].Name != worker
			case "no-auto-delegate":
				conflict = conflict || noAuto != s.NoAuto
			case "strict-review":
				conflict = conflict || strictReview != s.StrictReview
			case "safe":
				conflict = conflict || safe != s.Safe
			}
		})
		if conflict {
			return errors.New("existing session options differ. Inspect status, then use attach or explicitly down")
		}
	}
	if action == "down" {
		if err = s.stop(); err != nil {
			return err
		}
		fmt.Println("Stopped", sessionName(root))
		return nil
	}
	ui, err := s.uiStatus()
	if err != nil {
		return err
	}
	if action == "detach" {
		if ui == "detached" {
			fmt.Println("Already detached")
			return nil
		}
		if _, err = s.live(); err != nil {
			return err
		}
		_, err = s.tmux("detach-client", "-s", s.ID)
		if err == nil {
			fmt.Println("Detached · agents continue running")
		}
		return err
	}
	fmt.Println("UI ·", ui)
	if action == "status" {
		v, _ := s.state(s.Panes[0])
		showRole(s.Panes[0].Name, s.NoAuto, root, v.Agent.RoleVersion)
		if err = printLifecycle(root); err != nil {
			return err
		}
	}
	if err = s.describe(os.Stdout, false); err != nil {
		return err
	}
	if action == "status" {
		return nil
	}
	if ui == "attached" {
		fmt.Println("Already attached · use codex-duo detach before switching terminals")
		return nil
	}
	if os.Getenv("TMUX") != "" || !isTerminal() {
		fmt.Println("Detached · run codex-duo attach from a terminal outside tmux")
		if action == "attach" {
			return errors.New("attach requires a terminal outside tmux")
		}
		return nil
	}
	return s.attach(lock)
}

func lockLifecycle(dir string, flags int) (*os.File, error) {
	lock, err := os.OpenFile(dir+"/lifecycle.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), flags); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func (s session) uiStatus() (string, error) {
	clients, err := s.tmux("list-clients", "-t", s.ID, "-F", "#{client_name}")
	if err != nil {
		return "", err
	}
	if clients == "" {
		return "detached", nil
	}
	return "attached", nil
}

func isTerminal() bool {
	null, _ := os.Stat(os.DevNull)
	for _, f := range []*os.File{os.Stdin, os.Stdout} {
		st, err := f.Stat()
		if err != nil || st.Mode()&os.ModeCharDevice == 0 || null != nil && os.SameFile(st, null) {
			return false
		}
	}
	return true
}

func (s session) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-S", s.socket(), "-f", "/dev/null"}, args...)...)
	// Never let a client terminal's identity leak into a pane's Codex hooks.
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		switch key {
		case "TMUX", "TMUX_PANE", "TERM_SESSION_ID", "ITERM_SESSION_ID", "CODEX_DUO_RUN", "CODEX_DUO_PEER":
			continue
		}
		cmd.Env = append(cmd.Env, e)
	}
	return cmd
}
func (s session) tmux(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := s.command(ctx, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

const sessionFormat = "#{session_id} #{pid} #{session_name} #{@duo_owner}"
const paneFormat = "#{session_id} #{pid} #{window_id} #{pane_id} #{?pane_dead,0,#{pane_pid}} #{pane_dead}"

func hasDuoSocket(path string) (bool, error) {
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if st.Mode()&os.ModeSocket == 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return false, errors.New("invalid Duo socket or owner")
	}
	return true, nil
}

func socketGone(path string) bool {
	c, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		c.Close()
	}
	return errors.Is(err, syscall.ECONNREFUSED) || os.IsNotExist(err)
}

func (s *session) load() (bool, error) {
	if ok, err := hasDuoSocket(s.socket()); err != nil || !ok {
		return false, err
	}
	out, err := s.tmux("list-sessions", "-F", sessionFormat)
	if err != nil {
		if socketGone(s.socket()) {
			return false, nil
		}
		return false, err
	}
	var m session
	if readRegistryJSON(s.manifest(), &m) != nil || m.Root != s.Root ||
		filepath.Clean(m.Dir) != m.Dir || filepath.Dir(m.Dir) != projectDir(s.Root) || !strings.HasPrefix(filepath.Base(m.Dir), "run-") ||
		len(m.Panes) != 2 || m.Panes[0].Role != "master" || m.Panes[1].Role != "worker" ||
		out != m.signature() {
		return false, errors.New("unknown tmux session or stale ownership record, refusing to manage it")
	}
	*s = m
	return true, nil
}
func (s session) signature() string {
	return strings.Join([]string{s.ID, s.Server, sessionName(s.Root), filepath.Base(s.Dir)}, " ")
}

func (s session) rolesFree() error {
	// A manually started V2 pair uses the same Registry. Never pair a new
	// managed pane with an existing manual agent during partial startup.
	for _, role := range []string{"master", "worker"} {
		lock, e := os.OpenFile(filepath.Join(projectDir(s.Root), role+".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if e != nil {
			return e
		}
		e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		lock.Close()
		if e != nil {
			return fmt.Errorf("%s already running manually in this worktree", role)
		}
	}
	return nil
}

func (s *session) create(ctx context.Context, master, worker string) (err error) {
	if err = s.rolesFree(); err != nil {
		return err
	}
	if _, err = exec.LookPath("codex"); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	s.Dir, err = os.MkdirTemp(projectDir(s.Root), "run-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && s.ID != "" {
			if e := s.stop(); e != nil {
				err = fmt.Errorf("%w (cleanup: %v)", err, e)
			}
		}
	}()
	for _, p := range []pane{{Role: "master", Name: master}, {Role: "worker", Name: worker}} {
		args := []string{"new-session", "-s", sessionName(s.Root), "-x", "120", "-y", "36"}
		if p.Role == "worker" {
			args = []string{"new-window", "-t", s.ID + ":"}
		}
		other := worker
		if p.Role == "worker" {
			other = master
		}
		args = append(args, "-e", "CODEX_DUO_PEER="+other, "-d", "-P", "-F", paneFormat, "-n", p.title(), "-c", s.Root, "-e", "CODEX_DUO_RUN="+s.Dir,
			exe, p.Role, "--name", p.Name, "--log", s.Dir+"/"+p.Role+".jsonl")
		if s.NoAuto {
			args = append(args, "--no-auto-delegate")
		}
		if s.StrictReview {
			args = append(args, "--strict-review")
		}
		if s.Safe {
			args = append(args, "--safe")
		}
		row, e := s.tmux(args...)
		if e != nil {
			return e
		}
		var id, server string
		var dead int
		if _, e = fmt.Sscan(row, &id, &server, &p.Window, &p.Pane, &p.PID, &dead); e != nil {
			return fmt.Errorf("tmux returned invalid identifiers: %q", row)
		}
		if s.ID != "" && (id != s.ID || server != s.Server) {
			return errors.New("wrong tmux session")
		}
		s.ID, s.Server = id, server
		s.Panes = append(s.Panes, p)
		if p.Role == "master" {
			if _, err = s.tmux("set-option", "-t", s.ID, "@duo_owner", filepath.Base(s.Dir)); err != nil {
				return err
			}
		}
		for _, opt := range []string{"automatic-rename", "allow-rename", "remain-on-exit"} {
			value := "off"
			if opt == "remain-on-exit" {
				value = "on"
			}
			if _, err = s.tmux("set-option", "-w", "-t", p.Window, opt, value); err != nil {
				return err
			}
		}
	}
	if err = writeJSON(s.manifest(), s); err != nil {
		return err
	}
	return s.waitReady(ctx)
}

// Check the full set before killing, including the actual pane process.
// A missing window belongs to a partial session. An extra or replaced one
// could be the user's, so fail closed.
func (s session) live() (map[string]bool, error) {
	out, err := s.tmux("list-panes", "-s", "-t", s.ID, "-F", paneFormat)
	if err != nil {
		return nil, err
	}
	live := map[string]bool{}
	for _, row := range strings.Split(out, "\n") {
		var id, server, w, p string
		var pid, dead int
		if _, err = fmt.Sscan(row, &id, &server, &w, &p, &pid, &dead); err != nil {
			return nil, err
		}
		found := false
		for _, a := range s.Panes {
			if id == s.ID && server == s.Server && w == a.Window && p == a.Pane && (dead == 1 || pid == a.PID) {
				live[p] = dead == 0
				found = true
			}
		}
		if !found {
			return nil, errors.New("unknown or replaced tmux pane, refusing to manage it")
		}
	}
	return live, nil
}

func (s session) waitReady(ctx context.Context) error {
	end := time.Now().Add(45 * time.Second)
	tick := time.NewTicker(150 * time.Millisecond)
	defer tick.Stop()
	for time.Now().Before(end) {
		live, err := s.live()
		if err != nil {
			return err
		}
		for _, p := range s.Panes {
			if !live[p.Pane] {
				return fmt.Errorf("%s exited before registration, check %s and manual agents in this project", p.Role, s.Dir)
			}
		}
		a, ae := s.state(s.Panes[0])
		b, be := s.state(s.Panes[1])
		if ae == nil && be == nil && paired(a, b) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
	return fmt.Errorf("registry timeout, check Codex login, project trust and %s", s.Dir)
}

func (s session) stop() error {
	out, e := s.tmux("list-sessions", "-F", sessionFormat)
	if e != nil {
		return e
	}
	if out != s.signature() {
		return errors.New("tmux ownership changed")
	}
	if _, e = s.live(); e != nil {
		return e
	}
	if _, e = s.tmux("kill-session", "-t", s.ID); e != nil {
		return e
	}
	_ = os.Remove(s.manifest())
	// tmux returns before the foreground processes finish their SIGHUP cleanup.
	// Wait on the same locks as V2 registration, never signal a reused PID.
	deadline := time.NewTimer(7 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		err := s.rolesFree()
		if err == nil {
			return nil
		}
		select {
		case <-deadline.C:
			return fmt.Errorf("tmux stopped but a role is still held: %w", err)
		case <-tick.C:
		}
	}
}
func (s session) describe(out io.Writer, brief bool) error {
	live, err := s.live()
	if err != nil {
		return err
	}
	if !brief {
		fmt.Fprintf(out, "%s %s · %s · strict-review=%t · %s\n", sessionName(s.Root), s.ID, (config{safe: s.Safe}).mode(), s.StrictReview, s.Dir)
	}
	var states [2]paneState
	for i, p := range s.Panes {
		state, e := s.state(p)
		status := "OFFLINE"
		online := live[p.Pane] && e == nil
		if online {
			states[i] = state
			status = state.Agent.Status
		}
		if brief {
			fmt.Fprintf(out, "  %s  pid=%d  %s\n", p.title(), p.PID, status)
			continue
		}
		info := ""
		if online {
			info = "thread=" + state.Agent.Thread
			if state.Agent.Current != nil {
				info += fmt.Sprintf(" task=%s %s reworks=%d", *state.Agent.Current, state.Task, state.Reworks)
			} else if state.LastState != "" {
				last := state.LastState
				if last == "PASS" && state.Snapshot != "" {
					snap, err := snapshotAt(s.Root)
					expected := state.Snapshot
					if c, e := (journal{projectDir(s.Root)}).read(); e == nil && c.Task.Snapshot == expected {
						expected = c.expectedSnapshot()
						if len(c.Steps) > 0 && c.Notified == "" {
							last = "PASS · delivery pending"
							expected = snap.ID
						}
					}
					if err != nil || snap.ID != expected {
						last = "STALE"
					}
				}
				info += " last=" + last
			}
		}
		fmt.Fprintf(out, "%s  %s %s pid=%d  %s  %s\n", p.title(), p.Window, p.Pane, p.PID, status, info)
	}
	if !paired(states[0], states[1]) {
		return errors.New("incomplete Duo session, inspect logs before explicit down and up")
	}
	return nil
}

func snapshotAt(root string) (snapshot, error) {
	wd, err := os.Getwd()
	if err != nil {
		return snapshot{}, err
	}
	if err = os.Chdir(root); err != nil {
		return snapshot{}, err
	}
	defer os.Chdir(wd)
	return capture()
}

func (s session) attach(lock *os.File) error {
	args := []string{"attach-session", "-t", s.ID}
	control := controlMode(context.Background())
	if control {
		args = append([]string{"-CC"}, args...)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := s.command(ctx, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// Serialize competing UI attaches without blocking detach or down.
	ui, err := os.OpenFile(filepath.Join(s.Dir, "attach.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer ui.Close()
	if syscall.Flock(int(ui.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		fmt.Println("Duo attach already in progress")
		return nil
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	lock.Close()
	if control {
		go s.present(ctx)
	}
	return cmd.Wait()
}
