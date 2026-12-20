package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tempRepo(t *testing.T) {
	t.Helper()
	tempProject(t)
	gitCmd(t, "init", "-q")
}

func tempProject(t *testing.T) {
	t.Helper()
	prev, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(prev); err != nil {
			t.Fatal(err)
		}
	})
	// Only after entering the disposable directory. Restore the caller's
	// environment before returning to its worktree. Keep fixture-local hooks active.
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_CONFIG_PARAMETERS"} {
		if os.Getenv(key) != "" {
			t.Setenv(key, "")
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
}
func gitCmd(t *testing.T, args ...string) {
	t.Helper()
	if b, e := exec.Command("git", args...).CombinedOutput(); e != nil {
		t.Fatalf("git: %v: %s", e, b)
	}
}
func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func snap(t *testing.T) snapshot {
	t.Helper()
	s, e := capture()
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func TestSnapshot(t *testing.T) {
	tempRepo(t)
	empty := snap(t)
	writeFile(t, "a", "old")
	untracked := snap(t)
	gitCmd(t, "add", "a")
	staged := snap(t)
	writeFile(t, "a", "new")
	edited := snap(t)
	ids := map[string]bool{}
	for _, s := range []snapshot{empty, untracked, staged, edited} {
		ids[s.ID] = true
	}
	if len(ids) != 4 || edited.ID != snap(t).ID || !strings.Contains(edited.Diff, "+new") {
		t.Fatal("snapshot collision or unstable read")
	}
	if err := os.Symlink("a", "link"); err != nil {
		t.Fatal(err)
	}
	if _, err := capture(); err == nil {
		t.Fatal("accepted symlink")
	}
	for _, path := range []string{"./a", "../x", "/etc/x", "a;rm", "a/credentials.key", "kubeconfig-test", ".env.local", "a/secrets.yaml", "a b", "test.pem"} {
		if allowed(path) {
			t.Errorf("allowed %q", path)
		}
	}
}

type harness struct {
	*loop
	events []string
	sent   []string
}

func newHarness() *harness {
	h := &harness{loop: &loop{cfg: config{role: "master", name: "A", timeout: time.Minute}, thread: "primary"}}
	h.log = func(name string, data object) {
		if why, ok := data["reason"].(string); ok {
			name += " " + why
		}
		h.events = append(h.events, name)
	}
	h.server = func(b []byte) { h.sent = append(h.sent, string(b)) }
	h.ui = func([]byte) {}
	h.init()
	return h
}
func (h *harness) last() string { return h.events[len(h.events)-1] }
func (h *harness) begin() {
	h.fromUI([]byte(`{"id":1,"method":"turn/start","params":{"threadId":"primary","input":[{"type":"text","text":"discuss"}]}}`))
	h.fromServer([]byte(`{"id":1,"result":{"turn":{"id":"A"}}}`))
	h.fromServer([]byte(`{"method":"turn/started","params":{"threadId":"primary","turn":{"id":"A"}}}`))
}

func (h *harness) tool(name string, args any) string {
	h.fromServer(encode(object{"id": 123, "method": "item/tool/call", "params": object{"threadId": h.thread, "turnId": h.turn, "tool": name, "arguments": args}}))
	return h.sent[len(h.sent)-1]
}
func TestMention(t *testing.T) {
	for s, want := range map[string]string{
		"@Dev-2 执行": "Dev-2", "  @B hello": "B", "x@B example": "", "@B@example.org text": "", "\x60@B do\x60": "", "请解释 @B 写法": "", "@decorator\nfunc": "", "@Foo.bar x": "", "@B": "", "@\nB": "", "> @B do": "", "@B\t123": "B",
	} {
		if mention(s) != want {
			t.Errorf("%s => %q", s, mention(s))
		}
	}
}
func TestDiscussionAndRouting(t *testing.T) {
	h := newHarness()
	h.begin()
	if h.turn != "A" || h.current != nil || h.registry["A"].Status != "BUSY" {
		t.Fatal("manual turn")
	}
	h.fromServer([]byte(`{"method":"turn/completed","params":{"threadId":"other","turn":{"id":"A","status":"completed"}}}`))
	h.fromServer([]byte(`{"method":"turn/completed","params":{"threadId":"primary","turn":{"id":"wrong","status":"completed"}}}`))
	if h.turn != "A" {
		t.Fatal("wrong completion")
	}
	if got := h.tool("task_assign", object{"target": "Ghost"}); !strings.Contains(got, "未注册") {
		t.Fatal(got)
	}
	h.completed("completed")
	if h.busy() || h.current != nil || len(h.queue) > 0 || h.registry["A"].Status != "IDLE" {
		t.Fatal("unexpected handoff")
	}
}
func TestApprovalAndInterruption(t *testing.T) {
	h := newHarness()
	h.begin()
	h.fromServer([]byte(`{"id":7,"method":"item/commandExecution/requestApproval","params":{"threadId":"primary","turnId":"A"}}`))
	if h.deadline != nil || h.registry["A"].Status != "WAITING_APPROVAL" {
		t.Fatal("approval")
	}
	h.fromUI([]byte(`{"id":7,"result":{"decision":"accept"}}`))
	if h.deadline == nil || h.registry["A"].Status != "BUSY" {
		t.Fatal("answer")
	}
	h.interrupt("timeout")
	if !strings.Contains(h.sent[len(h.sent)-1], "turn/interrupt") {
		t.Fatal("interrupt")
	}
	h.completed("interrupted")
	if h.busy() {
		t.Fatal("stuck")
	}
}
func TestBindingAndTools(t *testing.T) {
	for _, safe := range []bool{true, false} {
		h := newHarness()
		wd, _ := os.Getwd()
		h.cfg.root, _ = filepath.EvalSymlinks(wd)
		h.cfg.safe = safe
		h.fromUI([]byte(`{"id":5,"method":"thread/start","params":{"permissions":"user","dynamicTools":[{"name":"original"}]}}`))
		s := h.sent[0]
		if !strings.Contains(s, "task_assign") || !strings.Contains(s, "original") || strings.Contains(s, "task_report") {
			t.Fatal(s)
		}
		actual, policy := "readOnly", "untrusted"
		if safe {
			actual, policy = "workspaceWrite", "on-request"
			if !strings.Contains(s, "workspace-write") || !strings.Contains(s, policy) || strings.Contains(s, `"permissions"`) {
				t.Fatal(s)
			}
		} else if !strings.Contains(s, `"permissions":"user"`) || strings.Contains(s, `"sandbox"`) || strings.Contains(s, `"approvalPolicy"`) {
			t.Fatal(s)
		}
		h.fromServer(encode(object{"id": 5, "result": object{"thread": object{"id": "bound", "cwd": wd}, "approvalPolicy": policy, "sandbox": object{"type": actual}}}))
		if h.thread != "bound" {
			t.Fatal(h.events)
		}
		h.fromUI([]byte(`{"id":6,"method":"thread/start","params":{"ephemeral":true}}`))
		if h.thread != "bound" {
			t.Fatal("ephemeral title thread stole routing")
		}
		h.fromUI([]byte(`{"id":7,"method":"thread/resume","params":{}}`))
		if h.thread != "" {
			t.Fatal("external session retained binding")
		}
	}
}
func TestWorkerCannotAcceptOrWait(t *testing.T) {
	h := newHarness()
	h.cfg.role = "worker"
	h.begin()
	h.current = &task{ID: "abc", State: "REVIEWING"}
	for _, name := range []string{"task_review", "task_wait", "task_assign", "task_report"} {
		resp := h.tool(name, object{"task_id": "abc", "review": json.RawMessage(validPass)})
		if !strings.Contains(resp, `"success":false`) {
			t.Fatal(resp)
		}
	}
	if h.waitID != nil || h.stagedReview != nil {
		t.Fatal("role boundary")
	}
}
func TestInterleavedUser(t *testing.T) {
	h := newHarness()
	h.begin()
	h.fromUI([]byte(`{"id":22,"method":"turn/start","params":{"threadId":"primary","input":[{"type":"text","text":"keep me"}]}}`))
	if len(h.sent) != 1 || len(h.human) != 1 {
		t.Fatal(h.sent)
	}
	h.completed("completed")
	if h.pending != "22" || len(h.human) != 0 || !strings.Contains(h.user, "keep me") {
		t.Fatal(h.sent)
	}
	h.interrupt("canceled during startup")
	h.started("second")
	if !strings.Contains(h.sent[len(h.sent)-1], "turn/interrupt") {
		t.Fatal(h.sent)
	}
}

func TestUntrackedBaseline(t *testing.T) {
	tempRepo(t)
	writeFile(t, "first.txt", strings.Repeat("a", 120<<10))
	writeFile(t, "second.txt", strings.Repeat("b", 120<<10))
	base := snap(t)
	writeFile(t, "new.txt", "patch")
	current := snap(t)
	review, err := captureForReview(base.untracked)
	if err != nil || review.ID != current.ID || review.Read != "cat -- new.txt" || !strings.Contains(review.Diff, "patch") || strings.Contains(review.Diff, "first.txt") {
		t.Fatal(err, review.Read)
	}
	writeFile(t, "first.txt", "changed")
	updated, err := captureForReview(base.untracked)
	if err != nil || updated.ID == current.ID || !strings.Contains(updated.Diff, "changed") {
		t.Fatal("missed edit", err)
	}
	if err = os.Remove("second.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err = captureForReview(base.untracked); err == nil {
		t.Fatal("lost pre-existing file")
	}
}
