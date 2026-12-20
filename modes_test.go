package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSettings(t *testing.T) {
	for _, safe := range []bool{false, true} {
		h := newHarness()
		h.cfg.safe = safe
		args := strings.Join(h.cfg.serverArgs(), " ")
		if !safe && args != "app-server --stdio" || strings.Contains(args, "GIT_CONFIG") {
			t.Fatal(args)
		}
		for _, method := range []string{"thread/settings/update", "turn/start"} {
			params := object{"threadId": h.thread, "cwd": "/tmp/work", "permissions": "custom", "approvalPolicy": "untrusted", "model": "original"}
			h.fromUI(encode(object{"id": 1, "method": method, "params": params}))
			var msg struct{ Params object }
			if err := json.Unmarshal([]byte(h.sent[len(h.sent)-1]), &msg); err != nil {
				t.Fatal(err)
			}
			for key, value := range params {
				if safe && (key == "permissions" || key == "approvalPolicy") {
					if _, ok := msg.Params[key]; ok {
						t.Fatal("--safe overridden", method, key)
					}
				} else if msg.Params[key] != value {
					t.Fatal("lost setting", method, key)
				}
			}
		}
	}
}

func TestNativeBindGranularApproval(t *testing.T) {
	h := newHarness()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.root = root
	approval := object{"granular": object{"sandbox_approval": true, "rules": true, "mcp_elicitations": false}}
	h.fromUI(encode(object{"method": "thread/start", "id": 1, "params": object{"approvalPolicy": approval, "sandbox": "read-only"}}))
	if !strings.Contains(h.sent[0], string(encode(approval))) || !strings.Contains(h.sent[0], "read-only") {
		t.Fatal("native policy overridden")
	}
	reply := encode(object{"id": 1, "result": object{"thread": object{"id": "local", "cwd": root}, "approvalPolicy": approval, "sandbox": object{"type": "readOnly"}}})
	h.fromServer(reply)
	if h.thread != "local" {
		t.Fatal("native profile rejected")
	}
	h.cfg.safe = true
	h.fromUI([]byte(`{"method":"thread/start","id":1,"params":{}}`))
	h.fromServer(reply)
	if h.thread != "" {
		t.Fatal("--safe accepted a mismatched profile")
	}
}

func TestNoImplicitTimeoutAndExplicitCancel(t *testing.T) {
	a, b := pair(t)
	a.cfg.timeout, b.cfg.timeout = 0, 0
	assign(t, a)
	if a.deadline != nil || a.taskDeadline != nil {
		t.Fatal("implicit deadline on human turn")
	}
	a.completed("completed")
	relay(a, b)
	b.startAuto("work")
	b.fromServer([]byte(`{"method":"item/permissions/requestApproval","id":10,"params":{"threadId":"second","turnId":"work"}}`))
	if b.approvalDeadline != nil || b.registry["B"].Status != "WAITING_APPROVAL" {
		t.Fatal("implicit approval deadline or lost approval state")
	}
	b.fromUI([]byte(`{"id":10,"result":{}}`))
	if b.deadline != nil || b.taskDeadline != nil {
		t.Fatal("implicit deadline restored after approval")
	}
	a.interrupt("user canceled")
	relay(a, b)
	if !b.canceled || !strings.Contains(b.sent[len(b.sent)-1], "turn/interrupt") {
		t.Fatal("cancellation required a timer", b.sent)
	}
}

func TestStandardReviewWithoutSnapshot(t *testing.T) {
	tempRepo(t)
	writeFile(t, "用户 图标.bin", "\x00"+strings.Repeat("x", maxDiff))
	if err := os.Symlink("用户 图标.bin", "link"); err != nil {
		t.Fatal(err)
	}
	a, b := pair(t)
	a.begin()
	a.tool("task_assign", object{"target": "B", "objective": "edit", "instructions": "update", "acceptance_criteria": "verified"})
	if a.current == nil || a.current.strict() || a.current.Snapshot != "" {
		t.Fatal(a.events)
	}
	id := a.current.ID
	a.tool("task_wait", object{"task_id": id})
	relay(a, b)
	b.startAuto("work")
	b.fromServer([]byte(`{"method":"item/completed","params":{"threadId":"second","turnId":"work","item":{"type":"fileChange","status":"completed","changes":[{"path":"用户 图标.bin"},{"path":"../external"}]}}}`))
	writeFile(t, "note", "new")
	gitCmd(t, "add", "note")
	gitCmd(t, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "user requested")
	b.completed("completed")
	relay(b, a)
	if a.active.kind != "review" || a.audit == nil || a.audit.read != "" || a.waitID != nil {
		t.Fatal(a.events)
	}
	a.fromServer([]byte(`{"method":"item/completed","params":{"threadId":"primary","turnId":"A","item":{"type":"fileChange","status":"completed","changes":[{"path":"note"}]}}}`))
	if got := a.tool("task_review", object{"task_id": id, "review": "PASS verified result"}); !strings.Contains(got, `"success":true`) {
		t.Fatal(got)
	}
	a.completed("completed")
	a.reconcile()
	c := checkBook(t, a, "PASS")
	if strings.Join(c.Task.Report.Observed, ",") != "用户 图标.bin" {
		t.Fatal("wrong observed paths", c.Task.Report.Observed)
	}
	if c.Baseline != "" || c.Task.Snapshot != "" || c.Task.Delivery != nil || c.Task.Report.Verified || c.Task.Review.Summary != "verified result" {
		t.Fatal("unexpected evidence", c)
	}
	writeFile(t, "note", "later unrelated edit")
	a.refresh(a.latest)
	if a.latest.State != "PASS" || a.extendDelivery("交付：commit push") {
		t.Fatal("standard PASS was bound to a snapshot")
	}
	a.fromUI([]byte(`{"id":2,"method":"turn/start","params":{"threadId":"primary","input":[{"type":"text","text":"交付：commit push"}]}}`))
	a.started("later")
	if !strings.Contains(a.tool("task_assign", requestFor("B")), "standalone") || a.shipping != "" || checkBook(t, a, "PASS").Task.Delivery != nil {
		t.Fatal("standalone grant started new work")
	}
}

func TestStandardReworkAndBlocked(t *testing.T) {
	a, b := pair(t)
	assign(t, a)
	a.completed("completed")
	for i := 0; i <= maxFixes+1; i++ {
		relay(a, b)
		b.startAuto(fmt.Sprint("work", i))
		id := b.current.ID
		r := report{ID: id, Status: "COMPLETED", Summary: "checked manually", Files: []string{}, Tests: []string{}, Issues: []string{}}
		if res := b.tool("task_report", r); !strings.Contains(res, `"success":true`) {
			t.Fatal("optional command required", res)
		}
		b.completed("completed")
		relay(b, a)
		a.startAuto(fmt.Sprint("review", i))
		decision := "FAIL fix remaining problem"
		if i > maxFixes {
			decision = "BLOCKED requires input"
		}
		if res := a.tool("task_review", object{"task_id": id, "review": decision}); !strings.Contains(res, `"success":true`) {
			t.Fatal(res)
		}
		a.completed("completed")
	}
	if c := checkBook(t, a, "FAILED"); c.Task.Reason != "requires input" || c.Task.Round != maxFixes+1 {
		t.Fatal(c.Task)
	}
}

func TestStrictOptInAndDelivery(t *testing.T) {
	for _, mode := range []string{"flag", "existing", "delivery"} {
		t.Run(mode, func(t *testing.T) {
			tempRepo(t)
			a, b := pair(t)
			a.cfg.strictReview = mode == "flag"
			a.begin()
			req := requestFor("B")
			req.ReviewExisting = mode == "existing"
			if mode == "delivery" {
				a.user = "implement\n交付：commit"
			}
			a.tool("task_assign", req)
			if a.current == nil || !a.current.strict() || a.current.Snapshot == "" || (a.current.Delivery != nil) != (mode == "delivery") {
				t.Fatal("wrong review mode", a.current)
			}
			a.completed("completed")
			deliverAttempt(t, a, b, 0)
			if res := a.tool("task_review", object{"task_id": a.current.ID, "review": "PASS looks good"}); !strings.Contains(res, `"success":false`) {
				t.Fatal("shortcut accepted", res)
			}
			review(t, a, validPass)
			a.completed("completed")
			checkBook(t, a, "PASS")
		})
	}
}

func TestQueuedReviewModeSurvivesRestart(t *testing.T) {
	for _, strict := range []bool{false, true} {
		tempRepo(t)
		a, b := pair(t)
		a.cfg.strictReview = strict
		conn := a.conn
		a.conn = nil
		a.offline("OFFLINE")
		a.begin()
		if got := a.tool("task_assign", requestFor("B")); !strings.Contains(got, "QUEUED") {
			t.Fatal(got)
		}
		a.completed("completed")
		a = newHarnessWithQueue(a)
		a.cfg.strictReview = !strict
		a.conn = conn
		b.publish()
		relay(b, a)
		if a.current == nil || a.current.strict() != strict || (a.current.Snapshot != "") != strict {
			t.Fatal("changed review mode after restart", a.events)
		}
	}
}

func TestStandardReportWithoutGitOrVerdict(t *testing.T) {
	tempProject(t)
	t.Setenv("PATH", t.TempDir())
	root, cwd, err := sessionPaths()
	if err != nil || root == "" || root != cwd {
		t.Fatal(root, cwd, err)
	}
	a, b := pair(t)
	assign(t, a)
	first := a.current.ID
	next := requestFor("B")
	next.Objective = "follow-up"
	if got := a.tool("task_assign", next); !strings.Contains(got, "QUEUED") {
		t.Fatal(got)
	}
	a.completed("completed")
	relay(a, b)
	b.startAuto("work")
	text := strings.Repeat("完整报告", 3000) + "末尾证据"
	b.fromServer(encode(object{"method": "item/completed", "params": object{
		"threadId": b.thread, "turnId": b.turn,
		"item": object{"type": "agentMessage", "phase": "final_answer", "text": text},
	}}))
	b.completed("completed")
	relay(b, a)
	if a.active.kind != "review" || !strings.Contains(a.sent[len(a.sent)-1], text) {
		t.Fatal("Master did not receive the full answer")
	}
	a.startAuto("review")
	a.finalAnswer = "PASS in ordinary prose is not a formal decision"
	a.completed("completed")
	a.reconcile()
	c := checkBook(t, a, "REPORTED")
	if c.Task.Review != nil || c.Task.Report.Summary != text || c.Notified == "" || c.latest().Ack == "" ||
		a.busy() || a.current != nil || a.extendDelivery("交付：commit") {
		t.Fatal("unexpected verdict, delivery or notification", c.Task.State)
	}
	relay(a, b)
	relay(b, a)
	a.reconcile()
	if a.current == nil || a.current.ID == first || a.current.Objective != next.Objective || len(a.waiting()) != 0 {
		t.Fatal("REPORTED did not release the queue", a.events)
	}
}

func TestMissingReviewCannotAuthorizeDelivery(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.begin()
	a.user = "implement\n交付：commit"
	a.tool("task_assign", requestFor("B"))
	a.completed("completed")
	deliverAttempt(t, a, b, 0)
	a.finalAnswer = "PASS"
	a.completed("completed")
	c := checkBook(t, a, "FAILED")
	if !c.Task.strict() || c.Task.Delivery == nil || len(c.Steps) != 0 || a.shipping != "" {
		t.Fatal("missing strict verdict authorized delivery")
	}
}
