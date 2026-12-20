package main

import (
	"errors"
	"fmt"
	"syscall"
	"time"
)

// Receipts are written only by the intended Master, after it has adopted
// the checkpoint. A pending action stays in the checkpoint until claimed.
func (l *loop) receipts(c *checkpoint) bool {
	if c.latest().Ack != "" {
		l.pendingEvents = 0
		return true
	}
	var delivered []lifecycle
	next, err := l.journal.update(func(n *checkpoint) error {
		if n.Task.ID != c.Task.ID || len(n.Events) != len(c.Events) {
			return errConflict
		}
		for i := range n.Events {
			e := &n.Events[i]
			if e.Ack != "" {
				continue
			}
			e.Delivered = nowStamp()
			l.log("lifecycle.delivered", fields(*e))
			e.Ack = nowStamp()
			delivered = append(delivered, *e)
		}
		return nil
	})
	if err != nil {
		l.storeError(err)
		return false
	}
	for _, e := range delivered {
		l.log("lifecycle.acknowledged", fields(e))
	}
	*c = next
	l.pendingEvents = 0
	return true
}

func (l *loop) ackAlert(id string) {
	c, err := l.journal.update(func(c *checkpoint) error {
		if c.Task.ID != id || !terminal(c.Task.State) || !l.owns(c) || c.latest().Ack == "" {
			return errConflict
		}
		c.Notified = nowStamp()
		return nil
	})
	if err != nil {
		l.storeError(err)
		return
	}
	l.alertAck = c.latest().ID
	l.alertRetries = 0
	l.retryAfter = time.Time{}
	l.pendingEvents = 0
	l.event("notification.acknowledged", object{"task_id": id, "event_id": l.alertAck, "state": c.Task.State})
}
func (l *loop) enqueue(j job) {
	if l.active.kind == j.kind && l.active.id == j.id && l.active.attempt == j.attempt && l.busy() {
		return
	}
	for _, q := range l.queue {
		if q.id == j.id && q.kind == j.kind && q.attempt == j.attempt {
			return
		}
	}
	l.queue = append(l.queue, j)
	if l.busy() {
		l.event("action.queued", object{"kind": j.kind, "task_id": j.id})
	}
	l.drain()
}

// Reconcile after a packet, startup, or loss of a packet/ACK. Recovery
// can rehydrate a queued action but never re-runs a claimed turn.
func (l *loop) reconcile() {
	if l.thread == "" || l.journal.dir == "" || l.fault != nil {
		return
	}
	c, err := l.journal.read()
	if err != nil {
		l.storeError(err)
		return
	}
	if l.cfg.role == "master" && (c.Task.ID == "" || terminal(c.Task.State) && c.Notified != "" && c.latest().Ack != "") && !l.busy() && l.current == nil {
		if l.promote(c.Task.ID) {
			return
		}
	}
	if c.Task.ID == "" || !l.owns(&c) {
		return
	}
	master := l.cfg.role == "master"
	t := l.tasks[c.Task.ID]
	changed := t == nil || t.seq != len(c.Events)
	if changed {
		if t == nil {
			t = &task{}
		}
		if l.current != nil && l.current.ID != c.Task.ID {
			// A disconnected idle peer can miss the final packet before the next assignment.
			l.current = nil
		}
		l.adopt(t, &c)
		if terminal(t.State) {
			l.current = t
			l.finalize(t)
		} else {
			l.publish()
			if t.State == "REVIEW_PENDING" && master && t.Report != nil {
				l.event("task.report", object{"snapshot": t.Snapshot, "status": t.Report.Status, "exit": t.Report.Exit, "report_source": t.Report.Source})
			}
		}
	}
	l.pendingEvents = 0
	for _, e := range c.Events {
		if e.Ack == "" {
			l.pendingEvents++
		}
	}
	if master && !l.receipts(&c) {
		return
	}
	if terminal(t.State) {
		if !master && changed {
			l.drain()
		}
		if c.Notified == "" {
			l.pendingEvents++
			if master {
				l.notifyTerminal(&c)
			}
		}
		return
	}
	if master {
		if !alive(c.WorkerPID) || l.peer.Name == t.Target && l.peer.Thread != "" && l.peer.Thread != c.WorkerThread {
			if unclaimed(t) {
				l.taskDeadline = nil
				if l.conn != nil && l.peer.Name == t.Target && l.peer.Thread != "" && !alive(c.WorkerPID) {
					l.bindUnclaimed(c)
				}
				return
			}
			l.end("INTERRUPTED", fmt.Sprintf("worker process exited or thread changed; %d observed commands, check partial effects before retry", len(c.Commands)))
			return
		}
		if t.State == "REVIEWING" || t.State == "WAITING" && c.Prior == "REVIEWING" {
			if c.ReviewThread != l.thread || !l.ownsTurn() {
				l.end("INTERRUPTED", "previous review started, outcome uncertain; inspect manually")
			}
			return
		}
		if t.State == "REWORK" {
			l.rework(t)
			return
		}
		if t.State == "REVIEW_PENDING" {
			if l.waitID != nil {
				l.consumeReport(t)
			} else {
				l.enqueue(job{kind: "review", id: t.ID, attempt: t.attempt()})
			}
		}
		return
	}
	if t.State == "ASSIGNED" || t.State == "QUEUED" {
		if l.peer.Name != c.Master || l.peer.Thread == "" || l.conn == nil {
			return
		}
		if t.State == "ASSIGNED" && !l.change(t, "QUEUED", "worker accepted assignment") {
			return
		}
		l.enqueue(job{kind: "work", id: t.ID, attempt: t.attempt()})
	}
}

func alive(pid int) bool { return pid > 0 && !errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func (l *loop) notifyTerminal(c *checkpoint) {
	t := &c.Task
	if t.State == "STALE" && l.recheck(c) {
		return
	}
	if t.State == "PASS" && t.Delivery != nil {
		l.ship(c)
		return
	}
	if (t.State == "PASS" || t.State == "REPORTED") && c.ReviewThread == l.thread {
		// Native warning is targeted at the exact Master that authored this
		// decision. On restart replay it as a visible notification turn instead.
		l.notice(t.ID + " · " + t.State + " · " + t.Reason)
		l.ackAlert(t.ID)
		return
	}
	if l.alertAck == c.latest().ID || l.alertRetries >= 3 || time.Now().Before(l.retryAfter) {
		return
	}
	text := fmt.Sprintf("任务 %s · 第 %d 次交付 · %s\n原因 %s\nSnapshot %s，已记录 %d 条命令证据。请告知用户。请勿重新派单或执行任何操作。", t.ID, t.attempt(), t.State, t.Reason, t.Snapshot, len(c.Commands))
	l.enqueue(job{kind: "alert", id: t.ID, attempt: t.attempt(), text: text})
}
func (l *loop) lostProcess(why string) {
	if l.current == nil || l.fault != nil {
		return
	}
	t := l.current
	if unclaimed(t) {
		return
	}
	// A Worker finishing while its Master is offline must still publish.
	if l.cfg.role == "master" && t.State != "REVIEWING" && !(t.State == "WAITING" && l.active.kind == "review") {
		return
	}
	l.end("INTERRUPTED", why+"; inspect partial side effects before retry")
}
func (l *loop) expireTask() {
	if l.current == nil {
		return
	}
	if unclaimed(l.current) && l.peer.Thread == "" {
		l.taskDeadline = nil
		return
	}
	if l.cfg.role == "worker" && l.current.State == "REVIEW_PENDING" && l.peer.Thread == "" {
		// Completed result is safe to wait for a returning Master.
		l.taskDeadline = nil
		return
	}
	l.end("TIMEOUT", "task timeout; manual verification required before retry")
}

func (l *loop) failStorage() error {
	if l.fault == nil {
		return nil
	}
	return fmt.Errorf("lifecycle journal failure: %w", l.fault)
}
