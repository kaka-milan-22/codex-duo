package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func autoAttempt(t *testing.T, a, b *harness) {
	t.Helper()
	relay(a, b)
	b.startAuto("worker1")
	b.fromServer([]byte(`{"method":"item/completed","params":{"threadId":"second","turnId":"worker1","item":{"type":"agentMessage","phase":"final_answer","text":"observed answer"}}}`))
	b.fromServer([]byte(`{"method":"item/completed","params":{"threadId":"second","turnId":"worker1","item":{"type":"commandExecution","command":"sh test.sh","status":"completed","exitCode":0}}}`))
	b.completed("completed")
}

func checkBook(t *testing.T, h *harness, state string) checkpoint {
	t.Helper()
	c, err := h.journal.read()
	if err != nil || c.Task.State != state {
		t.Fatalf("want %s got %s %v", state, c.Task.State, err)
	}
	return c
}

func TestNoReportBusyAndDuplicate(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	a.completed("completed")
	a.loop.begin(job{kind: "human"})
	a.started("manual")
	autoAttempt(t, a, b)
	w := b.conn.(*wire)
	w.packets = append(w.packets, w.packets...)
	relay(b, a)
	for i := 0; i < 4; i++ {
		a.reconcile()
	}
	c := checkBook(t, a, "REVIEW_PENDING")
	r := c.Task.Report
	if r == nil || r.Source != "automatic" || r.Summary != "observed answer" || r.Exit == nil || *r.Exit != 0 || len(c.Results) != 1 || len(r.Commands) != 1 || c.latest().Ack == "" || len(a.queue) != 1 || a.turn != "manual" {
		t.Fatal(c.Events, r, a.events)
	}
	a.completed("completed")
	a.startAuto("review1")
	a.reconcile()
	a.fromServer([]byte(`{"method":"turn/completed","params":{"threadId":"primary","turn":{"id":"A","status":"failed"}}}`))
	a.fromServer([]byte(`{"method":"turn/started","params":{"threadId":"primary","turn":{"id":"A"}}}`))
	if a.turn != "review1" || strings.Count(strings.Join(a.events, " "), "review.started") != 1 {
		t.Fatal(a.events)
	}
	a.completed("failed")
	a.reconcile()
	checkBook(t, a, "FAILED")
	if a.active.kind != "alert" {
		t.Fatal("missing automatic failure turn")
	}
	a.startAuto("alert")
	if checkBook(t, a, "FAILED").Notified == "" {
		t.Fatal("missing action ACK")
	}
}
func TestJournalCrashWindows(t *testing.T) {
	for _, at := range []string{"before-rename", "before-send", "before-ack", "after-ack", "claimed"} {
		t.Run(at, func(t *testing.T) {
			tempRepo(t)
			a, b := pair(t)
			assign(t, a)
			a.completed("completed")
			if at == "before-rename" {
				// A torn staged write must not change either committed state or event.
				writeFile(t, filepath.Join(a.journal.dir, ".stage-999"), "{")
				if len(checkBook(t, a, "ASSIGNED").Events) != 1 {
					t.Fatal("torn state")
				}
			}
			autoAttempt(t, a, b)
			c := checkBook(t, a, "REVIEW_PENDING")
			if c.latest().Ack != "" {
				t.Fatal("offline receipt")
			}
			if at == "before-ack" {
				if _, err := a.journal.update(func(n *checkpoint) error { n.Events[len(n.Events)-1].Delivered = nowStamp(); return nil }); err != nil {
					t.Fatal(err)
				}
			}
			if at == "after-ack" {
				a.loop.begin(job{kind: "human"})
				a.started("busy")
				a.reconcile()
				if len(a.queue) != 1 || checkBook(t, a, "REVIEW_PENDING").latest().Ack == "" {
					t.Fatal(a.events)
				}
			}
			if at == "claimed" {
				a.reconcile()
				checkBook(t, a, "REVIEWING")
			}
			recovered := newHarness()
			recovered.journal = a.journal
			recovered.thread = "new-master"
			recovered.reconcile()
			recovered.reconcile()
			if at == "claimed" {
				checkBook(t, recovered, "INTERRUPTED")
				if recovered.active.kind != "alert" {
					t.Fatal("uncertain review replayed")
				}
				return
			}
			if recovered.active.kind != "review" || len(recovered.queue) != 0 || len(recovered.sent) != 1 {
				t.Fatal(recovered.events)
			}
			if len(checkBook(t, recovered, "REVIEWING").Results) != 1 {
				t.Fatal("duplicate result")
			}
		})
	}
}

func TestRecoveryReworkClaim(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	a.completed("completed")
	deliverAttempt(t, a, b, 1)
	v, e := parseResult([]byte(validFail))
	if e != nil {
		t.Fatal(e)
	}
	a.current.Review = &v
	if !a.change(a.current, "REWORK", "failed review") {
		t.Fatal(a.events)
	}
	fresh := newHarness()
	fresh.thread = "new"
	fresh.journal = a.journal
	fresh.reconcile()
	fresh.reconcile()
	c := checkBook(t, fresh, "ASSIGNED")
	if c.Task.Round != 1 {
		t.Fatal(c.Events)
	}
	b.reconcile()
	b.reconcile()
	if b.active.kind != "work" || b.active.attempt != 2 || len(b.queue) > 0 {
		t.Fatal(b.events)
	}
}

func TestJournalCAS(t *testing.T) {
	tempRepo(t)
	a, _ := pair(t)
	assign(t, a)
	seed := *a.current
	var wg sync.WaitGroup
	results := make(chan bool, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			h := newHarness()
			h.journal = a.journal
			v := seed
			results <- h.change(&v, "CANCELED", "user canceled")
		}()
	}
	wg.Wait()
	close(results)
	n := 0
	for ok := range results {
		if ok {
			n++
		}
	}
	if n != 1 || len(checkBook(t, a, "CANCELED").Events) != 2 {
		t.Fatal("terminal race", n)
	}
}
func TestApprovalDeadlineAndStaleInput(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	a.completed("completed")
	relay(a, b)
	b.startAuto("w")
	b.fromServer([]byte(`{"id":71,"method":"item/tool/requestUserInput","params":{"threadId":"second","turnId":"w"}}`))
	checkBook(t, b, "WAITING")
	if b.approvalDeadline == nil || b.deadline != nil {
		t.Fatal("approval deadline")
	}
	b.interrupt("approval timeout")
	checkBook(t, b, "TIMEOUT")
	a.reconcile()
	if a.active.kind != "alert" {
		t.Fatal(a.events)
	}
	b.completed("interrupted")
	checkBook(t, b, "TIMEOUT")
}

func TestRejectedReportFallback(t *testing.T) {
	for _, mode := range []string{"missing-test", "observed-test"} {
		t.Run(mode, func(t *testing.T) {
			tempRepo(t)
			a, b := pair(t)
			a.cfg.strictReview = true
			assign(t, a)
			a.completed("completed")
			relay(a, b)
			b.startAuto("work")
			zero := 0
			fake := report{ID: b.current.ID, Status: "COMPLETED", Summary: "claimed pass", Files: []string{}, Tests: []string{"passed"}, Issues: []string{}, Verified: true, Exit: &zero}
			if got := b.tool("task_report", fake); !strings.Contains(got, `"success":false`) || b.stagedReport != nil {
				t.Fatal("unobserved success accepted", got)
			}
			if mode == "observed-test" {
				b.fromServer([]byte(`{"method":"item/completed","params":{"threadId":"second","turnId":"work","item":{"type":"commandExecution","command":"sh test.sh","status":"completed","exitCode":0}}}`))
			}
			b.completed("completed")
			c := checkBook(t, b, "REVIEW_PENDING")
			r := c.Task.Report
			if len(c.Results) != 1 || r == nil || r.Source != "automatic" || r.Summary == fake.Summary || !strings.Contains(strings.Join(r.Warnings, " "), "task_report rejected") {
				t.Fatal("missing fallback or rejected data leaked", r)
			}
			relay(b, a)
			a.startAuto("review")
			a.audit.record(reviewItem{Type: "commandExecution", Command: a.audit.read, Status: "completed", ExitCode: &zero})
			a.audit.record(reviewItem{Type: "commandExecution", Command: a.audit.test, Status: "completed", ExitCode: &zero})
			res := a.tool("task_review", object{"task_id": r.ID, "review": json.RawMessage(validPass)})
			a.completed("completed")
			a.reconcile()
			state := "PASS"
			if mode == "missing-test" {
				state = "FAILED"
				if r.Exit != nil || r.Verified || !strings.Contains(res, `"success":false`) || a.active.kind != "alert" {
					t.Fatal("missing evidence did not block acceptance or trigger notification", res)
				}
				a.startAuto("failure-alert")
			} else if !r.Verified || r.Exit == nil || *r.Exit != 0 || !strings.Contains(res, `"success":true`) {
				t.Fatal("observed evidence lost", res)
			}
			if checkBook(t, a, state).Notified == "" {
				t.Fatal("missing notification receipt")
			}
		})
	}
}

func TestTerminalNotifications(t *testing.T) {
	for _, state := range []string{"PASS", "STALE", "FAILED", "TIMEOUT", "CANCELED", "INTERRUPTED"} {
		t.Run(state, func(t *testing.T) {
			tempRepo(t)
			a, b := pair(t)
			var warnings []string
			a.ui = func(msg []byte) { warnings = append(warnings, string(msg)) }
			a.cfg.strictReview = true
			assign(t, a)
			a.completed("completed")
			if state == "PASS" || state == "STALE" {
				deliverAttempt(t, a, b, 0)
				review(t, a, validPass)
				a.completed("completed")
				a.reconcile()
				if a.busy() || !strings.Contains(strings.Join(warnings, " "), "· PASS ·") || checkBook(t, a, "PASS").Notified == "" {
					t.Fatal("missing native PASS warning or receipt")
				}
				if state == "STALE" {
					writeFile(t, "drift", "changed")
					a.refresh(a.latest)
				}
			} else {
				a.end(state, "test termination")
			}
			a.reconcile()
			before := checkBook(t, a, state)
			if before.latest().Ack == "" {
				t.Fatal("missing durable event ACK")
			}
			if state != "PASS" {
				if a.active.kind != "alert" || !strings.Contains(a.active.text, state) || before.Notified != "" {
					t.Fatal("missing alert or premature receipt", a.events)
				}
				a.startAuto("notify")
				a.completed("completed")
			}
			after := checkBook(t, a, state)
			restarted := newHarness()
			restarted.journal = a.journal
			restarted.reconcile()
			if after.Notified == "" || a.alertAck != after.latest().ID || restarted.busy() || len(restarted.queue) != 0 {
				t.Fatal("missing receipt or repeated notification", a.events, restarted.events)
			}
		})
	}
}

func TestPriorTaskSnapshot(t *testing.T) {
	for _, mode := range []string{"review", "commit"} {
		t.Run(mode, func(t *testing.T) {
			var a, b *harness
			if mode == "commit" {
				a, b, _ = setupDelivery(t, "交付：commit")
				c := runDelivery(t, a)
				if c.CommittedSnapshot == "" || c.CommittedSnapshot == c.Task.Snapshot {
					t.Fatal("missing distinct post-commit fingerprint")
				}
				a.startAuto("delivery-notice")
				a.completed("completed")
			} else {
				tempRepo(t)
				a, b = pair(t)
				a.cfg.strictReview = true
				assign(t, a)
				a.completed("completed")
				deliverAttempt(t, a, b, 0)
				review(t, a, validPass)
				a.completed("completed")
				a.reconcile()
			}
			first := checkBook(t, a, "PASS")
			if first.Notified == "" || first.latest().Ack == "" {
				t.Fatal("first task not acknowledged")
			}
			relay(a, b)
			a.loop.begin(job{kind: "human"})
			a.started("second-assignment")
			a.tool("task_assign", assignment{Target: "B", Objective: "next", Instructions: "edit second", Criteria: "checked", Test: "sh test.sh"})
			a.completed("completed")
			relay(a, b)
			b.startAuto("second-work")
			a.reconcile()
			next := checkBook(t, a, "RUNNING")
			if next.Task.ID == first.Task.ID || next.latest().Ack == "" {
				t.Fatal("missing second task or receipts")
			}
			history := filepath.Join(a.journal.dir, "history-"+first.latest().Time+".json")
			read := func(path string) string {
				t.Helper()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			archived := read(history)
			if strings.TrimSpace(archived) != string(encode(first)) {
				t.Fatal("first task archive incomplete")
			}
			a.loop.begin(job{kind: "human"})
			a.started("query")
			current, last, ack, event := a.current, a.lastState, a.alertAck, a.transition
			query := func(want string) {
				t.Helper()
				got := a.tool("task_status", object{"task_id": first.Task.ID})
				if !strings.Contains(got, `"success":true`) || !strings.Contains(got, `\"state\":\"`+want+`\"`) {
					t.Fatalf("previous task should be %s, got %s", want, got)
				}
			}
			query("PASS")
			writeFile(t, "second", "new scope")
			for i := 0; i < 2; i++ {
				query("STALE")
				got := a.tool("agent_list", object{})
				if !strings.Contains(got, first.Task.ID+" STALE") || !strings.Contains(got, next.Task.ID) {
					t.Fatal("wrong registry view", got)
				}
				a.reconcile()
			}
			after := checkBook(t, a, "RUNNING")
			if read(history) != archived || string(encode(after)) != string(encode(next)) ||
				a.current != current || a.latest != current || a.lastState != last || a.transition != event ||
				a.alertAck != ack || a.shipping != "" || len(a.queue) != 0 || a.active.kind != "human" ||
				strings.Contains(strings.Join(a.events, " "), "lifecycle.conflict") {
				t.Fatal("historical lookup changed live state or durable evidence", a.events)
			}
		})
	}
}

func TestRetryFailureEvidence(t *testing.T) {
	zero, one := 0, 1
	a := audit{test: "go test -v ./...", evidence: evidence{Read: true, Completed: true}}
	previous := reviewItem{Type: "commandExecution", Command: a.test, Status: "completed", ExitCode: &zero, AggregatedOutput: "=== RUN   TestGate\n"}
	a.record(previous)
	a.record(reviewItem{Type: "commandExecution", Command: a.test, Status: "failed", ExitCode: &one})
	if a.TestExit == nil || *a.TestExit != 1 || a.GoTestsStarted || validate(a.evidence, verdict{Verdict: "PASS"}) == nil ||
		validate(a.evidence, verdict{Verdict: "FAIL"}) != nil {
		t.Fatal("nonzero failure should support FAIL only", a.evidence)
	}
	a.record(previous)
	a.record(reviewItem{Type: "commandExecution", Command: a.test, Status: "completed", AggregatedOutput: previous.AggregatedOutput})
	if a.TestExit != nil || a.TestPassed || a.GoTestsStarted || validate(a.evidence, verdict{Verdict: "PASS"}) == nil {
		t.Fatal("missing exit code replaced by earlier success", a.evidence)
	}
	a.record(previous)
	if !a.GoTestsStarted || validate(a.evidence, verdict{Verdict: "PASS"}) != nil {
		t.Fatal("completed rerun did not restore evidence", a.evidence)
	}
}

func TestRetriedTestEvidence(t *testing.T) {
	for _, mode := range []string{"worker-missing", "master-missing", "worker-recovered", "master-recovered", "worker-interrupted", "master-interrupted"} {
		t.Run(mode, func(t *testing.T) {
			tempRepo(t)
			a, b := pair(t)
			a.cfg.strictReview = true
			assign(t, a)
			a.completed("completed")
			relay(a, b)
			b.startAuto("work")
			zero := 0
			worker := strings.HasPrefix(mode, "worker-")
			recovered := strings.HasSuffix(mode, "-recovered")
			observe := func(h *harness, command, status string, code *int) {
				t.Helper()
				h.fromServer(encode(object{"method": "item/completed", "params": object{
					"threadId": h.thread, "turnId": h.turn, "item": object{
						"type": "commandExecution", "command": command, "status": status, "exitCode": code,
						"aggregatedOutput": "=== RUN   TestGate\n",
					},
				}}))
			}
			retry := func(h *harness) {
				t.Helper()
				observe(h, "sh unrelated.sh", "failed", nil)
				if !h.audit.TestPassed || !h.audit.GoTestsStarted || h.audit.TestExit == nil {
					t.Fatal("unrelated command cleared valid evidence")
				}
				if strings.HasSuffix(mode, "-interrupted") {
					observe(h, h.audit.test, "interrupted", &zero)
				} else {
					observe(h, h.audit.test, "failed", nil)
				}
				if h.audit.TestPassed || h.audit.GoTestsStarted || h.audit.TestExit != nil {
					t.Error("incomplete retry retained successful evidence")
				}
			}
			observe(b, b.audit.test, "completed", &zero)
			if worker {
				retry(b)
				r := report{ID: b.current.ID, Status: "COMPLETED", Summary: "stale success", Files: []string{}, Tests: []string{}, Issues: []string{}}
				if res := b.tool("task_report", r); !strings.Contains(res, `"success":false`) {
					t.Error("accepted report without a completed test")
				}
				if recovered {
					observe(b, b.audit.test, "completed", &zero)
				}
			}
			b.completed("completed")
			reported := checkBook(t, b, "REVIEW_PENDING").Task.Report
			if reported.Source != "automatic" || reported.Verified != (!worker || recovered) ||
				worker && !strings.Contains(strings.Join(reported.Warnings, " "), "task_report rejected") ||
				worker && !recovered && (reported.Exit != nil || len(reported.Warnings) < 2) {
				t.Error("wrong automatic report or warnings", reported)
			}
			relay(b, a)
			a.startAuto("review")
			observe(a, a.audit.read, "completed", &zero)
			observe(a, a.audit.test, "completed", &zero)
			if !worker {
				retry(a)
			}
			if !worker || !recovered {
				res := a.tool("task_review", object{"task_id": a.current.ID, "review": json.RawMessage(validPass)})
				if !strings.Contains(res, `"success":false`) || a.stagedReview != nil {
					t.Fatal("accepted superseded evidence", res)
				}
			}
			if recovered {
				if !worker {
					observe(a, a.audit.test, "completed", &zero)
				}
				review(t, a, validPass)
			}
			a.completed("completed")
			a.reconcile()
			want := "PASS"
			if !recovered {
				want = "FAILED"
				if a.active.kind != "alert" {
					t.Fatal("missing failure notification")
				}
				a.startAuto("alert")
			}
			if checkBook(t, a, want).Notified == "" {
				t.Fatal("missing notification receipt")
			}
		})
	}
}

func TestNotificationRetryAndMissingEvidence(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	a.completed("completed")
	relay(a, b)
	b.startAuto("work")
	b.completed("completed")
	c := checkBook(t, b, "REVIEW_PENDING")
	if c.Task.Report.Exit != nil || len(c.Task.Report.Warnings) == 0 {
		t.Fatal("missing evidence treated as passed")
	}
	a.reconcile()
	a.startAuto("review")
	zero := 0
	a.audit.Read = true
	a.audit.TestPassed = true
	a.audit.TestExit = &zero
	if res := a.tool("task_review", object{"task_id": c.Task.ID, "review": json.RawMessage(validPass)}); !strings.Contains(res, `"success":false`) {
		t.Fatal(res)
	}
	a.completed("completed")
	for i := 0; i < 3; i++ {
		a.retryAfter = time.Time{}
		a.reconcile()
		if a.active.kind != "alert" || a.pending == "" {
			t.Fatal(a.events)
		}
		a.fromServer(encode(object{"id": json.RawMessage(a.pending), "error": object{"code": -1}}))
	}
	a.retryAfter = time.Time{}
	a.reconcile()
	if a.pending != "" || a.alertRetries != 3 || checkBook(t, a, "FAILED").Notified != "" {
		t.Fatal("false ACK or unbounded retry")
	}
	fresh := newHarness()
	fresh.journal = a.journal
	fresh.reconcile()
	fresh.startAuto("ack")
	if checkBook(t, a, "FAILED").Notified == "" {
		t.Fatal("notification not recovered")
	}
}
func TestUnrelatedManualTurn(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	b.loop.begin(job{kind: "human"})
	b.started("unrelated")
	assign(t, a)
	relay(a, b)
	b.fromUI([]byte(`{"id":12,"method":"turn/interrupt","params":{"threadId":"second","turnId":"unrelated"}}`))
	b.completed("interrupted")
	c := checkBook(t, b, "STARTING")
	if len(c.Results) > 0 || b.active.kind != "work" {
		t.Fatal("manual turn corrupted task")
	}
}

func TestSocketRetryUsesSameID(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	w := a.conn.(*wire)
	var id string
	for k, r := range a.unacked {
		r.until = time.Now().Add(-time.Second)
		a.unacked[k] = r
		id = k
	}
	a.expireMessages()
	copies := 0
	for _, p := range w.packets {
		if p.ID == id {
			copies++
		}
	}
	if copies != 2 || id == "" {
		t.Fatal("different retry token")
	}
	relay(a, b)
	relay(b, a)
	if len(a.unacked) != 0 || strings.Count(strings.Join(b.events, " "), "work.started") != 1 {
		t.Fatal(a.events, b.events)
	}
}

// This child exits at the real journal/receipt boundaries without running
// defers. The parent then starts a fresh consumer against the same files.
func TestCrashProcess(t *testing.T) {
	if mode := os.Getenv("DUO_CRASH_TEST"); mode != "" {
		a := newHarness()
		a.journal = journal{os.Getenv("DUO_CRASH_DIR")}
		switch mode {
		case "before-commit":
			a.journal.update(func(c *checkpoint) error { c.Task.State = "REVIEWING"; os.Exit(81); return nil })
		case "before-send":
			a.active = job{kind: "human"}
			a.peer = agent{Thread: "second", PID: os.Getppid(), Name: "B"}
			a.log = func(name string, _ object) {
				if name == "lifecycle.persisted" {
					os.Exit(81)
				}
			}
			snap := snap(t)
			a.change(&task{ID: "task-crash", Head: snap.Head, Snapshot: snap.ID, assignment: assignment{Target: "B", Objective: "fixture"}}, "ASSIGNED", "synthetic")
		case "before-ack":
			a.log = func(name string, _ object) {
				if name == "lifecycle.delivered" {
					os.Exit(81)
				}
			}
			a.reconcile()
		}
		t.Fatal("fault missed")
	}
	tempRepo(t)
	for _, mode := range []string{"before-commit", "before-send", "before-ack"} {
		t.Run(mode, func(t *testing.T) {
			a, b := pair(t)
			if mode != "before-send" {
				assign(t, a)
				a.completed("completed")
				autoAttempt(t, a, b)
			}
			exe, _ := os.Executable()
			cmd := exec.Command(exe, "-test.run=^TestCrashProcess$")
			cmd.Env = append(os.Environ(), "DUO_CRASH_TEST="+mode, "DUO_CRASH_DIR="+a.journal.dir)
			if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 81 {
				t.Fatal("crash not observed", err)
			}
			if mode == "before-send" {
				checkBook(t, a, "ASSIGNED")
				// Work cannot start from a journal record without a matching live Master.
				b.conn = nil
				b.reconcile()
				if b.busy() {
					t.Fatal("orphan started")
				}
				b.conn = &wire{}
				b.reconcile()
				b.reconcile()
				checkBook(t, b, "STARTING")
				if strings.Count(strings.Join(b.events, " "), "work.started") != 1 {
					t.Fatal(b.events)
				}
			} else {
				c := checkBook(t, a, "REVIEW_PENDING")
				if c.latest().Ack != "" {
					t.Fatal("false receipt")
				}
				fresh := newHarness()
				fresh.journal = a.journal
				fresh.thread = "restored"
				fresh.reconcile()
				fresh.reconcile()
				if fresh.active.kind != "review" || len(fresh.sent) != 1 {
					t.Fatal(fresh.events)
				}
			}
		})
	}
}

func TestOldTurnCannotAcknowledgeOrCancel(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	relay(a, b)
	b.fromServer([]byte(`{"method":"turn/started","params":{"threadId":"second","turn":{"id":"old"}}}`))
	if b.turn != "" {
		t.Fatal("started without matching response")
	}
	b.startAuto("new")
	b.fromUI([]byte(`{"id":3,"method":"turn/interrupt","params":{"threadId":"second","turnId":"old"}}`))
	b.fromServer([]byte(`{"method":"turn/completed","params":{"threadId":"second","turn":{"id":"old","status":"failed"}}}`))
	if b.canceled || b.turn != "new" {
		t.Fatal("ignored IDs not isolated")
	}
	checkBook(t, b, "RUNNING")
}

func TestMixedProtocolFailsClosed(t *testing.T) {
	a, b := pair(t)
	old := b.registry["B"]
	old.Version = 22
	a.receive(delivery{a.conn, packet{Kind: "hello", From: old.Thread, Body: encode(old)}})
	if a.resolve("B") == nil || a.registry["B"].Status != "FAILED" {
		t.Fatal("accepted incompatible protocol")
	}
}
