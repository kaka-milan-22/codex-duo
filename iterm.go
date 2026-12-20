package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const bundledIT2 = "/Applications/iTerm.app/Contents/Resources/utilities/it2"

func it2Path() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	if p, err := exec.LookPath("it2"); err == nil {
		return p
	}
	if p, err := exec.LookPath(bundledIT2); err == nil {
		return p
	}
	return ""
}
func output(ctx context.Context, bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, bin, args...).Output()
	return strings.TrimSpace(string(b)), err
}

var colors = map[string]string{"idle": "#8e8e93", "working": "#ff9500", "waiting": "#007aff", "done": "#34c759", "error": "#ff3b30", "background": "#af52de"}

func target(s session, p pane) []string {
	return []string{"--tmux", s.tmuxEnv(), "--tmux-pane", p.Pane}
}

func variable(ctx context.Context, bin string, s session, p pane, name string) string {
	raw, err := output(ctx, bin, append([]string{"session", "get-var", name}, target(s, p)...)...)
	var value string
	if err == nil {
		_ = json.Unmarshal([]byte(raw), &value)
	}
	return value
}

// An iTerm2 profile can override the tmux window name, and set-name only
// affects the session. Resolve an exact session UUID before touching its tab.
const setTitle = `import iterm2,sys
async def main(connection):
    app=await iterm2.async_get_app(connection)
    session=app.get_session_by_id(sys.argv[1])
    if not session or session.session_id != sys.argv[1]:
        raise RuntimeError("pane unavailable")
    tab=session.tab
    if not tab.tmux_connection_id or str(tab.tmux_window_id).lstrip("@")!=sys.argv[2].lstrip("@"):
        raise RuntimeError("tmux window mismatch")
    await tab.async_set_title(sys.argv[3])
iterm2.run_until_complete(main)`

func pythonAPI(ctx context.Context, code string, args ...string) error {
	_, err := output(ctx, "uv", append([]string{"run", "--offline", "--no-project", "--with", "iterm2==2.33", "python", "-I", "-c", code}, args...)...)
	return err
}

func (s session) present(ctx context.Context) {
	bin := it2Path()
	if bin == "" {
		return
	}
	for _, p := range s.Panes {
		go s.showPane(ctx, bin, p)
	}
}

// This observer lives on the attach side. A slow/unavailable UI can never
// stall the app-server, and a new attachment replays the latest state.
func (s session) showPane(ctx context.Context, bin string, p pane) {
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	var sid, last string
	var nextCheck time.Time
	var titleAttempts int
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		v, err := s.state(p)
		if err != nil {
			continue
		}
		desired := v.Indicator
		if syscall.Kill(p.PID, 0) != nil {
			desired = "error"
		}
		if time.Now().After(nextCheck) {
			nextCheck = time.Now().Add(15 * time.Second)

			id := variable(ctx, bin, s, p, "session.id")
			if id == "" {
				sid = ""
				nextCheck = time.Now().Add(3 * time.Second)
				continue
			}
			if id != sid {
				sid, last, titleAttempts = id, "", 0
			}
			if titleAttempts < 2 {
				titleAttempts++
				if !strings.HasSuffix(variable(ctx, bin, s, p, "tab.title"), p.title()) {
					_ = pythonAPI(ctx, setTitle, sid, p.Window, p.title())
				} else {
					titleAttempts = 2
				}
			}
			last = ""
		}
		if sid == "" || last == desired {
			continue
		}
		raw, err := output(ctx, bin, append([]string{"session", "get-status"}, target(s, p)...)...)
		var native struct {
			Status     string
			Background int `json:"background_tasks"`
		}
		if err != nil || json.Unmarshal([]byte(raw), &native) != nil {
			sid = ""
			continue
		}
		last = desired
		if native.Status == desired || native.Status == "background" && native.Background > 0 && desired == "done" {
			continue
		}
		args := append([]string{"session", "set-status"}, target(s, p)...)
		_, err = output(ctx, bin, append(args, "--status", desired, "--dot-color", colors[desired], "--text-color", colors[desired])...)
		if err != nil {
			sid = ""
		}
	}
}

func controlMode(ctx context.Context) bool {
	if os.Getenv("TMUX") != "" || os.Getenv("TERM_PROGRAM") != "iTerm.app" || os.Getenv("ITERM_SESSION_ID") == "" {
		return false
	}
	version, err := output(ctx, "tmux", "-CC", "-V")
	return err == nil && strings.HasPrefix(version, "tmux ")
}

func configuredHooks(home string) bool {
	var cfg struct {
		Hooks map[string][]struct{ Hooks []struct{ Command string } }
	}
	if readJSON(filepath.Join(home, ".codex", "hooks.json"), &cfg) != nil {
		return false
	}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop"} {
		ok := false
		for _, group := range cfg.Hooks[event] {
			for _, h := range group.Hooks {
				fields := strings.Fields(h.Command)
				if len(fields) == 4 && filepath.Base(fields[0]) == "it2" && fields[1] == "handle-agent-hook" && fields[2] == "--agent" && fields[3] == "codex" {
					if _, err := exec.LookPath(fields[0]); err == nil {
						ok = true
					}
				}
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func doctor() error {
	ctx := context.Background()
	line := func(key, state, msg string) { fmt.Printf("%-18s %-8s %s\n", key, state, msg) }
	failed := false
	for _, item := range []struct{ name, bin, flag, hint string }{
		{"Codex CLI", "codex", "--version", "install Codex and run codex login"},
		{"Git", "git", "--version", "optional for standard tasks, required for strict review and delivery"},
		{"tmux", "tmux", "-V", "install tmux (macOS: brew install tmux)"},
	} {
		version, err := output(ctx, item.bin, item.flag)
		if err != nil || version == "" {
			if item.bin == "git" {
				line(item.name, "WARNING", item.hint)
				continue
			}
			line(item.name, "FAIL", item.hint)
			failed = true
		} else {
			line(item.name, "PASS", version)
		}
	}
	if runtime.GOOS != "darwin" {
		for _, k := range []string{"iTerm2", "it2 CLI", "iTerm2 API", "Codex Hooks", "Control Mode"} {
			line(k, "SKIPPED", "ordinary tmux attach")
		}
	} else {
		bin := it2Path()
		ver, e := output(ctx, "plutil", "-extract", "CFBundleShortVersionString", "raw", "/Applications/iTerm.app/Contents/Info.plist")
		if e == nil && ver != "" {
			line("iTerm2", "PASS", ver)
		} else {
			line("iTerm2", "WARNING", "check /Applications/iTerm.app")
		}
		if bin == "" {
			line("it2 CLI", "WARNING", "install iTerm2 3.7.10+")
			line("iTerm2 API", "SKIPPED", "missing it2")
		} else {
			help, err := output(ctx, bin, "session", "set-status", "--help")
			if err == nil && strings.Contains(help, "--tmux-pane") {
				line("it2 CLI", "PASS", bin)
			} else {
				line("it2 CLI", "WARNING", "upgrade iTerm2 for --tmux-pane support")
			}
			// pgrep may exclude its own ancestors when invoked inside iTerm2.
			if _, e := output(ctx, "pgrep", "-x", "iTerm2"); e != nil && os.Getenv("TERM_PROGRAM") != "iTerm.app" {
				line("iTerm2 API", "SKIPPED", "launch iTerm2 and retry")
			} else if v, err := output(ctx, bin, "app", "version"); err == nil && strings.Contains(v, "iTerm2") {
				line("iTerm2 API", "PASS", v)
			} else {
				line("iTerm2 API", "WARNING", "iTerm2 Settings > General > Magic > Enable Python API, authorize it2")
			}
			if pythonAPI(ctx, "import iterm2; assert hasattr(iterm2.Tab,'async_set_title')") == nil {
				line("Tab title helper", "PASS", "iterm2.Tab.async_set_title available")
			} else {
				line("Tab title helper", "WARNING", "uv run --no-project --with iterm2==2.33 python -c 'import iterm2'")
			}
		}
		home, _ := os.UserHomeDir()
		if configuredHooks(home) {
			line("Codex Hooks", "PASS", "configured SessionStart / UserPromptSubmit / Stop (not executed)")
		} else {
			line("Codex Hooks", "WARNING", "check ~/.codex/hooks.json for it2 handle-agent-hook --agent codex")
		}
		switch {
		case os.Getenv("TMUX") != "":
			line("Control Mode", "SKIPPED", "inside tmux")
		case os.Getenv("TERM_PROGRAM") != "iTerm.app" || os.Getenv("ITERM_SESSION_ID") == "":
			line("Control Mode", "SKIPPED", "run from an iTerm2 shell")
		default:
			if controlMode(ctx) {
				line("Control Mode", "PASS", "iTerm2 shell and tmux -CC flag verified, no session created")
			} else {
				line("Control Mode", "WARNING", "check tmux -CC -V")
			}
		}
	}
	if failed {
		return errors.New("missing required command for up")
	}
	return nil
}
