package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func nextPacket(t *testing.T, p *link) delivery {
	t.Helper()
	select {
	case d := <-p.events:
		return d
	case <-time.After(3 * time.Second):
		t.Fatal("no peer event")
		return delivery{}
	}
}

func TestRendezvous(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "duo-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	a, err := listenLink(dir, "master", "A")
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if other, err := listenLink(dir, "master", "Other"); err == nil {
		other.close()
		t.Fatal("duplicate A accepted")
	}
	if other, err := listenLink(dir, "worker", "A"); err == nil {
		other.close()
		t.Fatal("duplicate name accepted")
	}
	b, err := listenLink(dir, "worker", "B")
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.serve(ctx)
	go b.serve(ctx)
	left, right := nextPacket(t, a), nextPacket(t, b)
	if left.Kind != "connected" || right.Kind != "connected" {
		t.Fatal("handshake")
	}
	for _, test := range []struct {
		c        net.Conn
		p        *link
		from, to string
	}{{left.conn, b, "A", "B"}, {right.conn, a, "B", "A"}} {
		msg := packet{Kind: "message", From: test.from, To: test.to, Body: encode("hello\nworld")}
		if err := send(test.c, msg); err != nil {
			t.Fatal(err)
		}
		got := nextPacket(t, test.p)
		if got.From != msg.From || got.To != msg.To || string(msg.Body) != string(got.Body) {
			t.Fatal(got)
		}
	}
}

// Keep transport tests above real. These captures let us replay a duplicate,
// delay a human turn, and model errors without requiring a Codex account.
type wire struct {
	net.Conn
	packets []packet
	closed  bool
}

func (w *wire) SetWriteDeadline(time.Time) error { return nil }
func (w *wire) Close() error                     { w.closed = true; return nil }
func (w *wire) Write(b []byte) (int, error) {
	var p packet
	if err := json.Unmarshal(b, &p); err != nil {
		return 0, err
	}
	w.packets = append(w.packets, p)
	return len(b), nil
}
func pair(t *testing.T) (*harness, *harness) {
	a, b := newHarness(), newHarness()
	b.cfg.role, b.cfg.name, b.thread = "worker", "B", "second"
	b.init()
	a.journal = journal{t.TempDir()}
	b.journal = a.journal
	for _, h := range []*harness{a, b} {
		h.conn = &wire{}
		h.publish()
	}
	relay(a, b)
	relay(b, a)
	return a, b
}
func relay(src, dst *harness) {
	w := src.conn.(*wire)
	for _, p := range w.packets {
		dst.receive(delivery{dst.conn, p})
	}
	w.packets = nil
}
func assign(t *testing.T, a *harness) {
	t.Helper()
	a.begin()
	msg := a.tool("task_assign", assignment{Target: "B", Objective: "implement", Instructions: "edit gate.sh", Criteria: "boundary", Test: "sh test.sh"})
	if a.current == nil {
		t.Fatal(msg)
	}
}
func (h *harness) startAuto(id string) {
	h.fromServer(encode(object{"id": json.RawMessage(h.pending), "result": object{"turn": object{"id": id}}}))
	h.started(id)
}
func deliverAttempt(t *testing.T, a, b *harness, exit int) {
	t.Helper()
	relay(a, b)
	if b.active.kind != "work" || b.current == nil || !b.starting {
		t.Fatal(b.events)
	}
	b.startAuto("work" + attemptKey(b.current))
	b.audit.record(reviewItem{Type: "commandExecution", Command: "sh test.sh", Status: "completed", ExitCode: &exit})
	resp := b.tool("task_report", report{ID: b.current.ID, Status: "COMPLETED", Files: []string{"gate.sh"}, Summary: "test run", Tests: []string{"checked"}, Issues: []string{}})
	if !strings.Contains(resp, `"success":true`) {
		t.Fatal(resp)
	}
	b.completed("completed")
	relay(b, a)
	if a.active.kind != "review" || a.audit == nil {
		t.Fatal(a.events)
	}
	if a.starting {
		a.startAuto("review" + attemptKey(a.current))
	}
	zero := 0
	a.audit.record(reviewItem{Type: "commandExecution", Command: a.audit.read, Status: "completed", ExitCode: &zero})
	a.audit.record(reviewItem{Type: "commandExecution", Command: "sh test.sh", Status: "completed", ExitCode: &exit})
}
func review(t *testing.T, h *harness, verdict string) {
	t.Helper()
	got := h.tool("task_review", object{"task_id": h.current.ID, "review": json.RawMessage(verdict)})
	if !strings.Contains(got, `"success":true`) {
		t.Fatal(got, h.events)
	}
}
func TestTwoVisibleSessions(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	task := a.current
	wait := a.current.ID
	a.tool("task_wait", object{"task_id": wait})
	if a.waitID == nil {
		t.Fatal("wait not registered")
	}
	deliverAttempt(t, a, b, 1)
	if a.waitID != nil || a.turn != "A" || len(a.queue) > 0 {
		t.Fatal("delivered twice")
	}
	review(t, a, validFail)
	a.completed("completed")
	if task.Round != 1 || task.State != "ASSIGNED" {
		t.Fatal(task)
	}
	deliverAttempt(t, a, b, 0)
	review(t, a, validPass)
	a.completed("completed")
	relay(a, b)
	if a.current != nil || b.current != nil || task.State != "PASS" || b.tasks[wait].State != "PASS" || b.thread != "second" {
		t.Fatal(task, a.events, b.events)
	}
	writeFile(t, "other", "edited")
	a.refresh(task)
	if task.State != "STALE" {
		t.Fatal(task)
	}
}
func TestReworkLimit(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	task := a.current
	a.completed("completed")
	for i := 0; i <= 3; i++ {
		deliverAttempt(t, a, b, 1)
		if task.Round != i {
			t.Fatal(task)
		}
		review(t, a, validFail)
		a.completed("completed")
	}
	relay(a, b)
	if task.State != "FAILED" || !strings.Contains(task.Reason, "上限") || task.Round != 3 || a.current != nil || b.current != nil {
		t.Fatal(task)
	}
}
func TestQueueDedupAndDisconnect(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	b.loop.begin(job{kind: "human"})
	b.started("manual")
	assign(t, a)
	task := a.current
	a.completed("completed")
	w := a.conn.(*wire)
	w.packets = append(w.packets, w.packets...)
	relay(a, b)
	if len(b.queue) != 1 || b.turn != "manual" {
		t.Fatal(b.events)
	}
	b.completed("completed")
	if !b.starting || b.active.kind != "work" {
		t.Fatal(b.events)
	}
	b.startAuto("worker")
	a.receive(delivery{a.conn, packet{Kind: "disconnected"}})
	if a.current != task || task.State != "RUNNING" || a.registry["B"].Status != "OFFLINE" {
		t.Fatal("transient link loss terminated active work", task, a.events)
	}
	b.lostProcess("app-server stopped")
	a.reconcile()
	if a.current != nil || task.State != "INTERRUPTED" || a.registry["B"].Status != "OFFLINE" {
		t.Fatal(task, a.events)
	}
}
func TestCancelWhileQueued(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	b.loop.begin(job{kind: "human"})
	b.started("manual")
	assign(t, a)
	a.completed("completed")
	relay(a, b)
	a.interrupt("user canceled")
	relay(a, b)
	b.completed("completed")
	if b.busy() || b.current != nil || len(b.queue) > 0 {
		t.Fatal(b.events)
	}
}
func TestSnapshotVerdict(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	task := a.current
	a.completed("completed")
	deliverAttempt(t, a, b, 0)
	review(t, a, validPass)
	writeFile(t, "changed", "racy")
	a.completed("completed")
	if task.State == "PASS" || a.current != nil {
		t.Fatal(task)
	}
}
func TestWaitTimeoutAndMissingEvidence(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	a.cfg.strictReview = true
	assign(t, a)
	a.tool("task_wait", object{"task_id": a.current.ID})
	a.answerWait(false, "timeout")
	if a.waitID != nil || a.current == nil {
		t.Fatal("bad timeout")
	}
	a.completed("completed")
	deliverAttempt(t, a, b, 1)
	if got := a.tool("task_review", object{"task_id": a.current.ID, "review": json.RawMessage(validPass)}); !strings.Contains(got, `"success":false`) {
		t.Fatal(got)
	}
	task := a.current
	a.completed("completed")
	if task.State != "FAILED" || !strings.Contains(task.Reason, "task_review") {
		t.Fatal(task)
	}
}
func TestWrongPeer(t *testing.T) {
	a, b := pair(t)
	for _, from := range []string{"", "other"} {
		a.receive(delivery{a.conn, packet{Kind: "message", ID: "id", From: from, To: a.thread, Body: encode(object{"content": "wrong"})}})
	}
	if a.busy() {
		t.Fatal("wrong thread accepted")
	}
	fake := b.registry["B"]
	fake.Root = "/different"
	a.receive(delivery{a.conn, packet{Kind: "hello", From: b.thread, Body: encode(fake)}})
	if !a.conn.(*wire).closed {
		t.Fatal("different project accepted")
	}
}

func TestRejectForeignProcess(t *testing.T) {
	nc, err := exec.LookPath("nc")
	if err != nil {
		t.Skip("requires nc -U")
	}
	dir, err := os.MkdirTemp("/tmp", "duo-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	a, err := listenLink(dir, "master", "A")
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nc, "-U", a.path)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	a.listener.(*net.UnixListener).SetDeadline(time.Now().Add(2 * time.Second))
	conn, err := a.listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	pid, ok := peerIdentity(conn)
	conn.Close()
	in.Close()
	_ = cmd.Wait()
	if ok || pid != cmd.Process.Pid {
		t.Fatalf("pid=%d expected=%d authenticated=%v", pid, cmd.Process.Pid, ok)
	}
}
func TestWaitRace(t *testing.T) {
	tempRepo(t)
	a, b := pair(t)
	assign(t, a)
	task := a.current
	relay(a, b)
	b.startAuto("work")
	b.completed("completed")
	relay(b, a)
	if len(a.queue) != 1 {
		t.Fatal(a.events)
	}
	a.tool("task_wait", object{"task_id": task.ID})
	if len(a.queue) != 0 || a.active.kind != "review" || a.waitID != nil || a.audit == nil || a.turn != "A" {
		t.Fatal(a.events)
	}
}
func TestPermissionsMustMatch(t *testing.T) {
	a, b := pair(t)
	b.cfg.safe = true
	b.publish()
	relay(b, a)
	if a.registry["B"].Status != "FAILED" || a.resolve("B") == nil {
		t.Fatal(a.events)
	}
}
func TestAgentListOnWorker(t *testing.T) {
	_, b := pair(t)
	b.loop.begin(job{kind: "human"})
	b.started("msg")
	reply := b.tool("agent_list", object{})
	if !strings.Contains(reply, `online_workers\":1`) {
		t.Fatal(reply)
	}
}
