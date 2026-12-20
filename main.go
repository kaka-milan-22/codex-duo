package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

const version = "v2.3.1"

type config struct {
	role, name, root, logPath, resume, peerName string
	noAuto, strictReview                        bool
	safe                                        bool
	timeout                                     time.Duration
}

func (c config) mode() string {
	if c.safe {
		return "SAFE (workspace-write / on-request)"
	}
	return "NATIVE"
}

func (c config) serverArgs() []string {
	args := []string{"app-server", "--stdio"}
	if c.safe {
		args = append(args, "-c", `sandbox_mode="workspace-write"`, "-c", `approval_policy="on-request"`)
	}
	return args
}

func (c config) deadline() <-chan time.Time {
	if c.timeout == 0 {
		return nil
	}
	return time.After(c.timeout)
}

var validName = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_-]{0,31}$")

func main() {
	if len(os.Args) > 1 && os.Args[1] == "manifest" {
		if err := printManifest(os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "codex-duo:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "version") {
		fmt.Println("codex-duo", version)
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "_verify-ref" {
		if err := verifyRef(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && integrationCommand(os.Args[1]) {
		if err := integration(os.Args[1], os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "codex-duo:", err)
			os.Exit(1)
		}
		return
	}
	var cfg config
	flag.StringVar(&cfg.name, "name", "", "unique agent name (letters, digits, _ and -)")
	flag.BoolVar(&cfg.safe, "safe", false, "enforce workspace-write and on-request instead of native Codex settings")
	flag.BoolVar(&cfg.noAuto, "no-auto-delegate", false, "require an explicit @Worker for delegation")
	flag.BoolVar(&cfg.strictReview, "strict-review", false, "require snapshot and verification evidence for all Master assignments")
	flag.StringVar(&cfg.resume, "resume", "", "resume a matching Duo thread by id")
	flag.DurationVar(&cfg.timeout, "timeout", 0, "optional turn, approval and task timeout (0 disables)")
	flag.StringVar(&cfg.logPath, "log", "", "new JSONL file outside the working tree (default: private temp directory)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "codex-duo", version)
		fmt.Fprintln(os.Stderr, "Usage: codex-duo master|worker --name NAME [--safe] [options] [initial prompt]  (same Git root)")
		fmt.Fprintln(os.Stderr, "       codex-duo up [--master A] [--worker B] [--safe] [--strict-review] [--no-auto-delegate] | attach | detach | status | down | doctor")
		fmt.Fprintln(os.Stderr, "       codex-duo --version | --help")
		fmt.Fprintln(os.Stderr, "       codex-duo manifest [--initial] [--release TAG --repo OWNER/REPO]")
		flag.PrintDefaults()
	}
	if len(os.Args) < 2 || os.Args[1] != "master" && os.Args[1] != "worker" {
		flag.Usage()
		if len(os.Args) == 2 && (os.Args[1] == "-h" || os.Args[1] == "--help") {
			return
		}
		os.Exit(2)
	}
	cfg.role = os.Args[1]
	flag.CommandLine.Parse(os.Args[2:])
	if !validName.MatchString(cfg.name) || cfg.timeout < 0 || flag.NArg() > 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(cfg, flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, "codex-duo:", err)
		os.Exit(1)
	}
}

func run(cfg config, prompt string) error {
	if _, err := exec.LookPath("codex"); err != nil {
		return err
	}
	prefix, err := exec.Command("git", "rev-parse", "--show-prefix").Output()
	if err != nil || string(prefix) != "\n" {
		return errors.New("run codex-duo from the Git worktree root")
	}
	wd, err := os.Getwd()
	if err != nil {
		return err
	}
	cfg.root, err = filepath.EvalSymlinks(wd)
	if err != nil {
		return err
	}
	if os.Getenv("CODEX_DUO_RUN") != "" {
		cfg.peerName = os.Getenv("CODEX_DUO_PEER")
	}
	os.Unsetenv("CODEX_DUO_PEER")
	if !validName.MatchString(cfg.peerName) {
		cfg.peerName = ""
	}
	if cfg.resume != "" && !cfg.ownsThread(cfg.resume) {
		return errors.New("resume requires a Duo thread of this project, name, role and permission mode")
	}
	peer, err := openLink(cfg)
	if err != nil {
		return err
	}
	defer peer.close()
	view := newView(cfg)
	if view != nil && filepath.Dir(view.path) == projectDir(cfg.root) {
		defer os.Remove(view.path)
	}
	dir, err := os.MkdirTemp("/tmp", "codex-duo-")
	if err != nil {
		return err
	}
	defer os.Remove(dir) // only succeeds if no event log was left here
	logPath := cfg.logPath
	if logPath == "" {
		logPath = dir + "/events.jsonl"
	} else {
		// An event written during review would invalidate its own snapshot.
		root, err := os.Getwd()
		if err != nil {
			return err
		}
		parent, err := filepath.Abs(filepath.Dir(logPath))
		if err != nil {
			return err
		}
		parent, err = filepath.EvalSymlinks(parent)
		if err != nil {
			return err
		}
		root, err = filepath.EvalSymlinks(root)
		if err != nil {
			return err
		}
		if parent == root || strings.HasPrefix(parent, root+"/") {
			return errors.New("-log must be outside the Git worktree")
		}
	}
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	report := func(name string, data object) {
		data["role"], data["name"] = cfg.role, cfg.name
		data["agent_pid"] = os.Getpid()
		data["project_id"] = filepath.Base(projectDir(cfg.root))
		data["time"] = time.Now().Format(time.RFC3339Nano)
		data["event"] = name
		_, _ = f.Write(append(encode(data), '\n'))
	}
	report("start", object{"pid": os.Getpid(), "mode": cfg.mode(), "strict_review": cfg.strictReview})
	fmt.Fprintf(os.Stderr, "codex-duo · %s @%s · %s · kill -USR1 %d 取消 · %s\n", cfg.role, cfg.name, cfg.mode(), os.Getpid(), logPath)
	defer fmt.Fprintln(os.Stderr, "codex-duo ·", logPath)
	socket := dir + "/duo.sock"
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err = os.Chmod(socket, 0600); err != nil {
		return err
	}
	connections := make(chan *websocket.Conn, 1)
	type peerKey struct{}
	tuiReady := make(chan struct{})
	var tuiPID int
	handler := http.Server{ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		pid, _ := peerIdentity(c)
		return context.WithValue(ctx, peerKey{}, pid)
	}, ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-tuiReady:
		case <-r.Context().Done():
			return
		}
		if r.Context().Value(peerKey{}) != tuiPID {
			http.Error(w, "wrong TUI process", http.StatusForbidden)
			return
		}
		ws, e := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if e != nil {
			return
		}
		select {
		case connections <- ws:
		default:
			ws.Close()
		}
	})}
	go handler.Serve(listener)
	defer handler.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM, os.Interrupt)
	defer cancel()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGUSR1)
	defer signal.Stop(stop)
	server := background(ctx, cfg.serverArgs()...)
	in, err := server.StdinPipe()
	if err != nil {
		return err
	}
	out, err := server.StdoutPipe()
	if err != nil {
		return err
	}
	if err = server.Start(); err != nil {
		return err
	}
	defer func() {
		in.Close()
		cancel()
		_ = server.Wait()
		report("app.exit", object{"status": server.ProcessState.String()})
	}()
	args := []string{"--remote", "unix://" + socket}
	if cfg.resume != "" {
		args = []string{"resume", "--remote", "unix://" + socket, cfg.resume}
	}
	if prompt != "" {
		args = append(args, "--", prompt)
	}
	tui := exec.Command("codex", args...)
	tui.Stdin, tui.Stdout, tui.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err = tui.Start(); err != nil {
		return err
	}
	tuiPID = tui.Process.Pid
	report("process.started", object{"tui_pid": tuiPID, "app_pid": server.Process.Pid})
	close(tuiReady)
	done := make(chan error, 1)
	go func() { done <- tui.Wait(); close(done) }()
	defer func() {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = tui.Process.Signal(syscall.SIGTERM)
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				_ = tui.Process.Kill()
				<-done
			}
		}
		report("exit", object{"tui_status": tui.ProcessState.String()})
	}()
	var ws *websocket.Conn
	select {
	case ws = <-connections:
	case err = <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(30 * time.Second):
		return errors.New("TUI failed to connect")
	}
	defer ws.Close()
	listener.Close()
	ws.SetReadLimit(64 << 20)
	type frame struct {
		ui  bool
		b   []byte
		err error
	}
	frames := make(chan frame, 64)
	pump := func(ui bool, read func() ([]byte, error)) {
		for {
			b, e := read()
			select {
			case frames <- frame{ui, b, e}:
			case <-ctx.Done():
				return
			}
			if e != nil {
				return
			}
		}
	}
	go pump(true, func() ([]byte, error) { _, b, e := ws.ReadMessage(); return b, e })
	reader := bufio.NewReader(out)
	go pump(false, func() ([]byte, error) { return reader.ReadBytes('\n') })
	var failed error
	l := loop{cfg: cfg, journal: journal{projectDir(cfg.root)}, log: report, server: func(b []byte) {
		if failed == nil {
			_, failed = in.Write(append(b, '\n'))
		}
	}, ui: func(b []byte) {
		if failed == nil {
			ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
			failed = ws.WriteMessage(websocket.TextMessage, b)
		}
	}}
	go peer.serve(ctx)
	l.init()
	view.update(&l)
	defer l.shutdown()
	cause := "transport write failed"
	defer func() { report("runtime.stop", object{"reason": cause}); l.lostProcess(cause) }()
	reconcile := time.NewTicker(600 * time.Millisecond)
	defer reconcile.Stop()
	for failed == nil {
		if l.fault != nil {
			return l.failStorage()
		}
		select {
		case err = <-done:
			cause = "native TUI exited"
			report("tui.exit", object{"ok": err == nil})
			return err
		case <-ctx.Done():
			cause = "runtime termination signal"
			return ctx.Err()
		case <-reconcile.C:
			l.reconcile()
		case <-l.shipDeadline:
			l.delivered(nil, "delivery timeout; check side effects")
		case <-l.approvalDeadline:
			l.approvalDeadline = nil
			l.interrupt("approval timeout")
		case <-stop:
			l.interrupt("user canceled")
		case <-l.deadline:
			l.interrupt("turn timeout")
		case <-l.taskDeadline:
			l.expireTask()
		case <-l.waitDeadline:
			l.answerWait(false, "wait timed out, task still active")
		case <-l.ackDeadline:
			l.expireMessages()
		case msg := <-peer.events:
			l.receive(msg)
		case m := <-frames:
			if m.err != nil {
				cause = "app-server JSON-RPC disconnected"
				if m.ui {
					cause = "native TUI WebSocket disconnected"
				}
				report("connection.closed", object{"fromUI": m.ui, "reason": cause})
				if m.ui && (websocket.IsCloseError(m.err, websocket.CloseNormalClosure, websocket.CloseNoStatusReceived) || m.err == io.EOF) {
					select {
					case err = <-done:
						return err
					case <-time.After(3 * time.Second):
						return errors.New("TUI disconnected")
					}
				}
				report("transport.error", object{"fromUI": m.ui})
				return fmt.Errorf("transport closed: %w", m.err)
			}
			if m.ui {
				l.fromUI(m.b)
			} else {
				l.fromServer(m.b)
			}
		}
		view.update(&l)
	}
	return failed
}
