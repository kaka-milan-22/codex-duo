package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "_verify-ref" {
		main()
		return
	}
	os.Exit(m.Run())
}
func TestGrantScope(t *testing.T) {
	tempRepo(t)
	const grant = "\n交付：commit push tag v2.2.0 release"
	for _, prefix := range []string{"不要执行\n```bash\ngo test ./...\n```", "以下只是示例，请不要执行。", "不授权。", "Do not execute.", "不要执行\n说明如下", "以下只是示例\n~~~text\nfoo\n~~~", "引用如下：\n\n说明", "禁止发布。"} {
		if authorize(prefix+grant) != nil {
			t.Error("conflicting grant", prefix)
		}
	}
	for _, fence := range []string{"```", "~~~"} {
		for _, input := range []string{fence + "text\n交付：commit push", fence + "go\ncode\n" + fence + "\n   交付：commit push", fence + "text\n交付：commit push\n" + fence, fence + fence + "\ncode\n" + fence + "\n交付：commit push"} {
			if authorize(input) != nil {
				t.Fatal("inferred grant from a request containing fenced code")
			}
		}
		input := "@B 检查发布候选\n" + fence + "bash\ngo test ./...\n" + fence + "\n\n" + fence + "text\n交付：commit\n" + fence
		for _, gate := range []string{"", "\n如果任何关键验收项失败，不得发布，必须自动进入返工流程。"} {
			if p := authorize(input + gate + grant + "\n"); p == nil || !p.Push || p.Release != "release" || p.Tag != "v2.2.0" || p.Initial || p.Repo != "" {
				t.Fatal("missed or expanded grant", p)
			}
		}
	}
	for _, input := range []string{"    交付：commit", "\t交付：commit", "> 交付：commit", "引用。交付：commit", "交付：commit\n交付：commit push", "交付：commit\n取消", "```bash\ncode\n~~~\n交付：commit", "> 示例\n交付：commit", "首发清单：bad\n交付：commit", "引用如下：\n\n交付：commit", "不要执行\n交付：commit"} {
		if authorize(input) != nil {
			t.Fatal("ambiguous grant", input)
		}
	}
	for _, s := range []string{"请读取 git push 的说明", "不要 commit push", "@B 讨论一下 release", "这是一封引用邮件：交付：commit push", "交付：commit push?", "交付：commit push tag ../unsafe", "交付：commit push\n先别推送"} {
		if authorize(s) != nil {
			t.Fatal("inferred delivery authorization", s)
		}
	}
	for _, s := range []string{"@B 新增功能\n交付：commit push", "审核通过后提交并推送"} {
		if p := authorize(s); p == nil || !p.Push {
			t.Fatal("missed grant", s)
		}
	}
	if p := authorize("交付：commit"); p == nil || p.Push || p.Release != "" {
		t.Fatal("expanded authorization")
	}
}

func TestDeliveryRejectsInitialUntracked(t *testing.T) {
	tempRepo(t)
	writeFile(t, "gate.sh", "existing")
	base := snap(t)
	writeFile(t, "gate.sh", "edited")
	writeFile(t, "new.sh", "new")
	c := checkpoint{
		Task: task{Dirty: base.Files}, Initial: base.stamps, Approved: snap(t).stamps,
		Results: []report{{Source: "task_report", Files: []string{"gate.sh", "new.sh"}, Edits: []string{"gate.sh"}}},
	}
	if files, err := deliveryFiles(&c); err == nil || len(files) != 0 {
		t.Fatal("worker attribution overrode pre-existing edits", files)
	}
	writeFile(t, "gate.sh", "existing")
	c.Approved = snap(t).stamps
	if files, err := deliveryFiles(&c); err != nil || len(files) != 1 || files[0] != "new.sh" {
		t.Fatal("unchanged baseline should stay outside delivery", files, err)
	}
}

func deliveryPair(t *testing.T) (*harness, *harness) {
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	d := projectDir(root)
	if err = os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	a, b := pair(t)
	a.journal = journal{d}
	b.journal = a.journal
	return a, b
}
func setupDelivery(t *testing.T, grant string) (*harness, *harness, string) {
	t.Helper()
	tempRepo(t)
	gitCmd(t, "config", "user.name", "DuoTest")
	gitCmd(t, "config", "user.email", "test@example.invalid")
	gitCmd(t, "config", "commit.gpgSign", "false")
	bare := t.TempDir()
	gitCmd(t, "init", "--bare", "-q", bare)
	gitCmd(t, "remote", "add", "origin", bare)
	writeFile(t, "user.txt", "do not commit")
	gitCmd(t, "add", "user.txt")
	a, b := deliveryPair(t)
	a.begin()
	a.user = "@B edit gate\n" + grant
	a.tool("task_assign", assignment{Target: "B", Objective: "edit", Instructions: "edit gate.sh", Criteria: "age", Test: "sh test.sh"})
	if a.current == nil || a.current.Delivery == nil {
		t.Fatal(a.events)
	}
	a.completed("completed")
	relay(a, b)
	writeFile(t, "gate.sh", "echo reviewed\n")
	deliverAttempt(t, a, b, 0)
	review(t, a, validPass)
	a.completed("completed")
	checkBook(t, a, "PASS")
	return a, b, bare
}

func runDelivery(t *testing.T, a *harness) checkpoint {
	t.Helper()
	for i := 0; i < 12; i++ {
		a.reconcile()
		if a.shipping == "" {
			return checkBook(t, a, "PASS")
		}
		var msg struct{ Params struct{ Command []string } }
		if err := json.Unmarshal([]byte(a.sent[len(a.sent)-1]), &msg); err != nil {
			t.Fatal(err)
		}
		args := msg.Params.Command
		cmd := exec.Command(args[0], args[1:]...)
		out, err := cmd.CombinedOutput()
		code := cmd.ProcessState.ExitCode()
		if err != nil {
			t.Logf("isolated command failed %d %s", code, out)
		}
		a.delivered(&code, "")
	}
	t.Fatal("unbounded delivery")
	return checkpoint{}
}
func TestCommitScopeAndTag(t *testing.T) {
	a, _, bare := setupDelivery(t, "交付：commit tag v1 local-release")
	c := runDelivery(t, a)
	oid, e := gitInfo("rev-parse", "HEAD")
	if e != nil || verifyCommit(&c, oid) != nil {
		t.Fatal(c.Steps)
	}
	if tag, _ := gitInfo("rev-parse", "refs/tags/v1"); tag != oid {
		t.Fatal("tag mismatch", c.Steps)
	}
	if _, e := gitInfo("-C", bare, "rev-parse", "--verify", "HEAD"); e == nil {
		t.Fatal("unauthorized push")
	}
	if data, _ := gitInfo("diff", "--cached", "--name-only"); data != "user.txt" {
		t.Fatal("disturbed user index", data)
	}
	if _, e := os.Stat(filepath.Join(a.journal.dir, c.Task.ID+".tar.gz")); e != nil {
		t.Fatal(e)
	}
}
func TestRejectedPushDoesNotRepeat(t *testing.T) {
	a, _, bare := setupDelivery(t, "交付：commit push")
	hook := filepath.Join(bare, "hooks/pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	c := runDelivery(t, a)
	if len(c.Steps) != 3 || c.Steps[2].Phase != "push" || c.Steps[2].Result != "FAILED" || c.Steps[1].Commit == "" {
		t.Fatal(c.Steps)
	}
	fresh := newHarness()
	fresh.journal = a.journal
	fresh.reconcile()
	if fresh.shipping != "" || fresh.active.kind != "alert" || len(checkBook(t, a, "PASS").Steps) != 3 {
		t.Fatal("delivery repeated")
	}
	if count, _ := gitInfo("rev-list", "--count", "HEAD"); count != "1" {
		t.Fatal(count)
	}
}
func TestSnapshotDriftPreventsCommit(t *testing.T) {
	a, _, _ := setupDelivery(t, "交付：commit push")
	writeFile(t, "gate.sh", "unreviewed")
	a.reconcile()
	checkBook(t, a, "STALE")
	if _, e := gitInfo("rev-parse", "--verify", "HEAD"); e == nil || a.shipping != "" {
		t.Fatal("stale delivery")
	}
}
func TestPreCommitHookCannotSmuggleChanges(t *testing.T) {
	a, _, _ := setupDelivery(t, "交付：commit")
	if e := os.WriteFile(".git/hooks/pre-commit", []byte("#!/bin/sh\necho unreviewed > gate.sh\ngit add gate.sh\n"), 0700); e != nil {
		t.Fatal(e)
	}
	c := runDelivery(t, a)
	if c.Steps[len(c.Steps)-1].Result != "FAILED" {
		t.Fatal("mutated commit accepted")
	}
	if _, e := gitInfo("rev-parse", "--verify", "HEAD"); e == nil {
		t.Fatal("branch updated")
	}
}

// Optional live probe, explicit invocation only. The default suite above uses
// real temporary Git repositories without requiring Codex or iTerm.
func TestNativeGitCommands(t *testing.T) {
	if os.Getenv("DUO_LIVE_GIT") != "1" {
		t.Skip("opt in with DUO_LIVE_GIT=1 to run the native app-server probe")
	}
	tempRepo(t)
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	t.Setenv("HOME", home)
	// Simulate a user-selected writable profile in this disposable fixture.
	writeFile(t, filepath.Join(home, "config.toml"), "sandbox_mode = \"danger-full-access\"\napproval_policy = \"never\"\n")
	root, err := projectRoot()
	if err != nil {
		t.Fatal(err)
	}
	gitCmd(t, "config", "user.name", "DuoTest")
	gitCmd(t, "config", "user.email", "test@example.invalid")
	writeFile(t, "test.txt", "fixture")
	gitCmd(t, "add", "test.txt")
	bare := t.TempDir()
	gitCmd(t, "init", "--bare", "-q", bare)
	for _, safe := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cfg := config{safe: safe}
		cmd := background(ctx, cfg.serverArgs()...)
		in, _ := cmd.StdinPipe()
		out, _ := cmd.StdoutPipe()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		defer cmd.Wait()
		defer cancel()
		send := json.NewEncoder(in)
		scan := bufio.NewScanner(out)
		scan.Buffer(nil, 8<<20)
		ask := func(id int, method string, params object) rpcMessage {
			if e := send.Encode(object{"id": id, "method": method, "params": params}); e != nil {
				t.Fatal(e)
			}
			for scan.Scan() {
				var r rpcMessage
				if json.Unmarshal(scan.Bytes(), &r) == nil && string(r.ID) == string(encode(id)) {
					if r.Error != nil {
						t.Fatal("app-server rejected request", method)
					}
					return r
				}
			}
			t.Fatal("missing reply", method)
			return rpcMessage{}
		}
		ask(1, "initialize", object{"clientInfo": object{"name": "duo_test", "version": "1"}})
		send.Encode(object{"method": "initialized", "params": object{}})
		probe := `test "$(git diff --cached --name-only)" = test.txt &&
			! git hook list reference-transaction | grep -q codexduo &&
			! git hook list pre-commit | grep -q codexduo &&
			! git hook list pre-push | grep -q codexduo`
		check := ask(2, "command/exec", object{"cwd": root, "command": []string{"/bin/sh", "-c", probe}})
		if check.Result.ExitCode == nil || *check.Result.ExitCode != 0 {
			t.Fatal("fixture unavailable or Duo hooks leaked", cfg.mode())
		}
		if !safe {
			for n, command := range [][]string{
				{"git", "commit", "-m", "native command"},
				{"git", "branch", "demo"},
				{"git", "tag", "v1"},
				{"git", "push", bare, "refs/heads/demo"},
			} {
				r := ask(n+3, "command/exec", object{"cwd": root, "command": command})
				if r.Result.ExitCode == nil || *r.Result.ExitCode != 0 {
					t.Fatal("native Git command failed", command)
				}
			}
			gitCmd(t, "rev-parse", "--verify", "refs/tags/v1")
			gitCmd(t, "-C", bare, "rev-parse", "--verify", "refs/heads/demo")
		}
		t.Logf("%s: no Duo Git guards", cfg.mode())
		in.Close()
		cancel()
	}
}

func TestSubsequentDeliveryScope(t *testing.T) {
	a, _, bare := setupDelivery(t, "交付：commit")
	c := runDelivery(t, a)
	if len(c.Steps) != 2 || c.Steps[1].Result != "SUCCEEDED" {
		t.Fatal(c.Steps)
	}
	a.startAuto("notified")
	a.completed("completed")
	a.refresh(a.latest)
	if a.latest.State != "PASS" {
		t.Fatal("own commit incorrectly made review stale")
	}
	if a.extendDelivery("交付：commit") {
		t.Fatal("duplicate grant")
	}
	if !a.extendDelivery("交付：commit push") {
		t.Fatal("standalone push grant not recognized")
	}
	c = runDelivery(t, a)
	if len(c.Steps) != 3 || c.Steps[2].Phase != "push" || c.Steps[2].Result != "SUCCEEDED" {
		t.Fatal(c.Steps)
	}
	if out, _ := gitInfo("-C", bare, "rev-parse", "HEAD"); out != c.Steps[1].Commit {
		t.Fatal("wrong push")
	}
	writeFile(t, "extra", "new change")
	a.startAuto("push-ack")
	a.completed("completed")
	a.refresh(a.latest)
	checkBook(t, a, "STALE")
}
