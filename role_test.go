package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoleBindResumeIsolation(t *testing.T) {
	for _, role := range []string{"master", "worker"} {
		t.Run(role, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			h := newHarness()
			h.cfg.role, h.cfg.name, h.cfg.root, h.cfg.safe = role, "Custom", root, true
			dir := projectDir(root)
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			h.journal = journal{dir}
			bind := func(method string, id int) string {
				h.fromUI(encode(object{"method": method, "id": id, "params": object{"developerInstructions": "prior", "threadId": "my-thread"}}))
				out := h.sent[len(h.sent)-1]
				h.fromServer(encode(object{"id": id, "result": object{"thread": object{"id": "my-thread", "cwd": root}, "approvalPolicy": "on-request", "sandbox": object{"type": "workspaceWrite"}}}))
				return out
			}
			start := bind("thread/start", 1)
			if !h.cfg.ownsThread("my-thread") || h.cfg.ownsThread("../other") {
				t.Fatal("missing thread owner")
			}
			other := h.cfg
			other.safe = false
			if other.ownsThread("my-thread") {
				t.Fatal("cross-mode resume")
			}
			other = h.cfg
			other.name = "Another"
			if other.ownsThread("my-thread") {
				t.Fatal("cross-user resume")
			}
			other = h.cfg
			other.role = "other"
			if other.ownsThread("my-thread") {
				t.Fatal("cross-role resume")
			}
			resume := bind("thread/resume", 2)
			for _, s := range []string{start, resume} {
				for _, token := range []string{"prior", "Custom", role, filepath.Base(dir), "agent_id", "protocol_version", "workspace-write", "on-request"} {
					if !strings.Contains(s, token) {
						t.Error("missing", token)
					}
				}
				if strings.Count(s, sharedRole) != 1 {
					t.Fatal("role duplicated")
				}
			}
			if h.thread != "my-thread" || !strings.Contains(start, "dynamicTools") || strings.Contains(resume, "dynamicTools") {
				t.Fatal("invalid resume")
			}
			h.fromUI([]byte(`{"method":"turn/start","id":3,"params":{"threadId":"my-thread","additionalContext":{"user":"keep"}}}`))
			v := h.sent[len(h.sent)-1]
			if strings.Contains(v, sharedRole) || !strings.Contains(v, "keep") || !strings.Contains(v, "Live peer") {
				t.Fatal(v)
			}
			h.fromUI([]byte(`{"method":"thread/resume","id":4,"params":{"threadId":"my-thread","path":"external"}}`))
			if h.thread != "" || h.bind != "" {
				t.Fatal("path override bound")
			}
		})
	}
}

func requestFor(name string) assignment {
	return assignment{Target: name, Objective: "implement", Criteria: "verified", Instructions: "edit gate.sh", Test: "sh test.sh"}
}
func TestDispatchPolicy(t *testing.T) {
	tempRepo(t)
	a, _ := pair(t)
	a.cfg.noAuto = true
	a.begin()
	req := requestFor("B")
	if !strings.Contains(a.tool("task_assign", req), "disabled") || a.current != nil {
		t.Fatal("opt-out not enforced")
	}
	a.mention = "Other"
	if !strings.Contains(a.tool("task_assign", req), "Other") {
		t.Fatal("wrong explicit target")
	}
	a.mention = "B"
	a.user = "@B fix\n交付：commit push"
	a.tool("task_assign", req)
	if a.current == nil || a.current.Dispatch != "explicit" || !a.current.Delivery.Push {
		t.Fatal("explicit request failed")
	}
	if !strings.Contains(a.tool("task_assign", req), "already active") || len(a.waiting()) != 0 {
		t.Fatal("duplicate dispatch")
	}
	first := a.current.ID
	req.Objective = "second task"
	if got := a.tool("task_assign", req); !strings.Contains(got, "QUEUED") {
		t.Fatal(got)
	}
	q := a.waiting()
	if len(q) != 1 || q[0].ID == first || q[0].Plan != nil || q[0].ReviewMode != standardReview || a.active.id != first {
		t.Fatal("second task reused the grant or replaced the active task", q)
	}
	if !strings.Contains(a.tool("agent_list", object{}), q[0].ID) || !strings.Contains(a.tool("task_status", object{"task_id": first}), "ASSIGNED") {
		t.Fatal("dispatch hid the queue or active task")
	}
}

func TestHandoffAfterEditsAndStrictReviewEdits(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.begin()
	edit := func() {
		a.fromServer(encode(object{"method": "item/completed", "params": object{"threadId": a.thread, "turnId": a.turn, "item": object{"type": "fileChange", "status": "completed", "changes": []object{{"path": "gate.sh"}}}}}))
	}
	edit()
	edit()
	if strings.Contains(strings.Join(a.events, " "), "role.edit_reminder") || !strings.Contains(a.tool("task_assign", requestFor("B")), "ASSIGNED") {
		t.Fatal("editing prevented handoff")
	}
	a.completed("completed")
	a, b = pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	a.completed("completed")
	deliverAttempt(t, a, b, 0)
	edit()
	if !strings.Contains(a.tool("task_review", object{"task_id": a.current.ID, "review": json.RawMessage(validPass)}), "reviewer modified") {
		t.Fatal("reviewer self-approved")
	}
}

func TestOfflineAdmissionCrashRecovery(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.begin()
	conn := a.conn
	a.conn = nil
	a.offline("OFFLINE")
	a.user = "build\n交付：commit"
	if !strings.Contains(a.tool("task_assign", requestFor("B")), "QUEUED") || a.current != nil {
		t.Fatal("phantom assignment")
	}
	a.completed("completed")
	q := a.waiting()
	if len(q) != 1 || q[0].Plan == nil || q[0].Plan.Push {
		t.Fatal("grant scope")
	}
	a = newHarnessWithQueue(a)
	a.conn = conn
	b.publish()
	relay(b, a)
	if a.current == nil || a.current.ID != q[0].ID || a.current.Delivery == nil || a.current.Dispatch != "automatic" {
		t.Fatal(a.events)
	}
	// Crash after ASSIGNED before FIFO pop. A restart must not issue a second task.
	if !a.saveWaiting(q) {
		t.Fatal("cannot stage crash")
	}
	a.completed("completed")
	deliverAttempt(t, a, b, 0)
	review(t, a, validFail)
	a.completed("completed")
	a.interrupt("user canceled")
	a.reconcile()
	if a.active.kind == "alert" {
		a.startAuto("cancel")
		a.completed("completed")
	}
	a.reconcile()
	if len(a.waiting()) != 0 || a.current != nil || strings.Count(strings.Join(a.events, " "), "task.assigned") != 1 {
		t.Fatal("replayed", a.events)
	}
}
func newHarnessWithQueue(a *harness) *harness {
	h := newHarness()
	h.journal = a.journal
	return h
}

func TestBusyQueueIsolation(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	first := a.current.ID
	a.completed("completed")
	relay(a, b)
	a.loop.begin(job{kind: "human"})
	a.started("second-human")
	req := requestFor("B")
	req.Objective = "docs"
	if !strings.Contains(a.tool("task_assign", req), "QUEUED") {
		t.Fatal("second job rejected")
	}
	id := a.waiting()[0].ID
	if a.current.ID != first || !strings.Contains(a.tool("task_status", object{"task_id": id}), "QUEUED") {
		t.Fatal("mixed tasks")
	}
	a.completed("completed")
	a.loop.begin(job{kind: "human"})
	a.started("progress")
	if !strings.Contains(a.tool("task_status", object{"task_id": id}), "QUEUED") {
		t.Fatal("missing queued task")
	}
	if !strings.Contains(a.tool("task_assign", req), "already queued") {
		t.Fatal("duplicate queued")
	}
	if !strings.Contains(a.tool("task_cancel", object{"task_id": id}), "CANCELED") || len(a.waiting()) != 0 || a.current.ID != first {
		t.Fatal("canceled active job")
	}
}

func TestWorkerManualDuringReview(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	a.completed("completed")
	deliverAttempt(t, a, b, 0)
	b.fromUI([]byte(`{"id":10,"method":"turn/start","params":{"threadId":"second","input":[{"type":"text","text":"manual"}]}}`))
	if !b.starting || len(b.human) != 0 || b.active.kind != "human" || b.active.id != "" || b.current == nil {
		t.Fatal("idle Worker input blocked by pending review")
	}
	b.startAuto("manual")
	review(t, a, validPass)
	a.completed("completed")
	relay(a, b)
	if b.current != nil || b.turn != "manual" || b.canceled || len(b.human) != 0 || b.active.kind != "human" || b.active.id != "" {
		t.Fatal("manual input lost or correlated")
	}
}

func TestRebindOnlyBeforeExecution(t *testing.T) {
	for _, started := range []bool{false, true} {
		t.Run(map[bool]string{true: "claimed", false: "waiting"}[started], func(t *testing.T) {
			tempRepo(t)
			a, b := pair(t)
			if !started {
				b.loop.begin(job{kind: "human"})
				b.started("other")
			}
			assign(t, a)
			a.completed("completed")
			relay(a, b)
			c := checkBook(t, b, map[bool]string{true: "STARTING", false: "QUEUED"}[started])
			// Simulate process loss with an invalid, non-live PID in the test receipt.
			_, err := a.journal.update(func(n *checkpoint) error { n.WorkerPID = 0; return nil })
			if err != nil {
				t.Fatal(err)
			}
			a.peer.Thread = "rejoined"
			a.reconcile()
			if started {
				checkBook(t, a, "INTERRUPTED")
				if strings.Contains(strings.Join(a.events, " "), "queue.rejoined") {
					t.Fatal("claimed task replayed")
				}
				return
			}
			n := checkBook(t, a, "QUEUED")
			if n.WorkerThread != "rejoined" || n.WorkerPID != a.peer.PID || n.Task.ID != c.Task.ID {
				t.Fatal("wrong pending binding")
			}
			a.reconcile()
			if strings.Count(strings.Join(a.events, " "), "queue.rejoined") != 1 {
				t.Fatal("duplicate rebind")
			}
		})
	}
}
func TestMixedRoleProtocol(t *testing.T) {
	a, b := pair(t)
	legacy := b.registry["B"]
	legacy.RoleVersion = 0
	a.receive(delivery{a.conn, packet{Kind: "hello", From: legacy.Thread, Body: encode(legacy)}})
	if a.resolve("B") == nil || a.knownWorker("B") {
		t.Fatal("legacy peer accepted")
	}
}

func TestPeerConversationWithoutAssignment(t *testing.T) {
	a, b := pair(t)
	a.cfg.noAuto = true
	a.fromUI([]byte(`{"id":1,"method":"turn/start","params":{"threadId":"primary","input":[{"type":"text","text":"@B 现在进度如何？"}]}}`))
	if ctx := a.sent[len(a.sent)-1]; !strings.Contains(ctx, "agent_send") || strings.Contains(ctx, "MUST use task_assign") {
		t.Fatal(ctx)
	}
	a.startAuto("human")
	send := func(h *harness, target, content string) {
		t.Helper()
		got := h.tool("agent_send", object{"target": target, "content": content})
		if !strings.Contains(got, `"success":true`) {
			t.Fatal(got)
		}
	}
	send(a, "@B", "progress?")
	a.completed("completed")
	relay(a, b)
	if b.active.kind != "message" || b.active.text != "progress?" || b.current != nil {
		t.Fatal(b.events)
	}
	b.startAuto("question")
	send(b, "A", "implemented")
	send(b, "@A", "tests passed")
	b.completed("completed")
	relay(b, a)
	if a.active.kind != "message" || a.active.text != "implemented" || len(a.queue) != 1 {
		t.Fatal(a.events)
	}
	a.startAuto("reply")
	send(a, "B", "how many tests?")
	a.completed("completed")
	if a.active.text != "tests passed" || a.current != nil || len(a.waiting()) != 0 {
		t.Fatal("message became an assignment or was dropped")
	}
}

func TestTaskSteerAndPeerUpdates(t *testing.T) {
	a, b := pair(t)
	assign(t, a)
	id := a.current.ID
	a.completed("completed")
	relay(a, b)
	b.startAuto("work")
	steer := func(h *harness) {
		t.Helper()
		msg := encode(object{"id": 52, "method": "turn/steer", "params": object{
			"threadId": h.thread, "expectedTurnId": h.turn,
			"input": []object{{"type": "text", "text": "check again"}},
		}})
		old := h.turnDraft
		h.fromUI(msg)
		h.fromServer([]byte(`{"id":52,"error":{"code":-32602,"message":"rejected"}}`))
		if h.turnDraft != old {
			t.Fatal("rejected steer lost a provisional result")
		}
		h.fromUI(msg)
		h.fromServer(encode(object{"id": 52, "result": object{"turnId": h.turn}}))
		if h.sent[len(h.sent)-1] != string(msg) || h.stagedReview != nil || h.stagedReport != nil || !h.ownsTurn() {
			t.Fatal("steer blocked or old decision retained", h.events)
		}
		got := h.tool("agent_send", object{"target": h.peer.Name, "task_id": id, "content": "checking"})
		if !strings.Contains(got, `"success":true`) {
			t.Fatal(got)
		}
	}
	b.stagedReport = &report{Summary: "obsolete"}
	steer(b)
	b.finalAnswer = "checked again"
	b.completed("completed")
	relay(b, a)
	if a.active.kind != "message" {
		t.Fatal(a.events)
	}
	a.startAuto("update")
	a.completed("completed")
	a.startAuto("review")
	if a.active.kind != "review" || a.current.Report.Summary != "checked again" {
		t.Fatal("report mixed with peer chat", a.events)
	}
	review(t, a, validPass)
	steer(a)
	a.completed("completed")
	checkBook(t, a, "REPORTED")
}
