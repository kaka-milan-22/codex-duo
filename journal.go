package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Lifecycle is shared by the two local processes. One atomic file contains
// the checkpoint, its event history, the Master inbox and action receipts.
// The UDS packets wake the consumer immediately. They are never the commit.
type lifecycle struct {
	ID        string `json:"event_id"`
	Project   string `json:"project_id"`
	Task      string `json:"task_id"`
	Attempt   int    `json:"attempt"`
	AttemptID string `json:"attempt_id"`
	Seq       int    `json:"sequence"`
	Worker    string `json:"worker"`
	Agent     string `json:"agent"`
	PID       int    `json:"pid"`
	Thread    string `json:"thread_id"`
	Turn      string `json:"turn_id,omitempty"`
	Before    string `json:"previous_state"`
	State     string `json:"current_state"`
	Reason    string `json:"reason"`
	Time      string `json:"timestamp"`
	Snapshot  string `json:"snapshot_id"`
	Delivered string `json:"delivered_at,omitempty"`
	Ack       string `json:"acknowledged_at,omitempty"`
}
type checkpoint struct {
	ReviewedManifest  string               `json:"reviewed_manifest_sha256,omitempty"`
	PriorSteps        []shipment           `json:"prior_delivery_steps,omitempty"`
	CommittedSnapshot string               `json:"committed_snapshot,omitempty"`
	Steps             []shipment           `json:"delivery_steps,omitempty"`
	Approved          map[string]fileStamp `json:"approved_files,omitempty"`
	Initial           map[string]fileStamp `json:"initial_files,omitempty"`

	Task         task          `json:"task"`
	Master       string        `json:"master"`
	Safe         bool          `json:"safe"`
	WorkerThread string        `json:"worker_thread"`
	WorkerPID    int           `json:"worker_pid"`
	ReviewThread string        `json:"review_thread,omitempty"`
	Baseline     string        `json:"baseline"`
	Untracked    baselineFiles `json:"untracked"`
	Events       []lifecycle   `json:"events"`
	Results      []report      `json:"results,omitempty"`
	// Only the native Master bridge writes these. An ACK means the
	// bridge has durably received an event, not that an LLM has acted.
	Notified string        `json:"notified_at,omitempty"`
	Prior    string        `json:"waiting_from,omitempty"`
	Commands []observation `json:"commands,omitempty"`
}

func (c checkpoint) expectedSnapshot() string {
	if c.CommittedSnapshot != "" {
		return c.CommittedSnapshot
	}
	return c.Task.Snapshot
}

type journal struct{ dir string }

func nowStamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func (j journal) read() (checkpoint, error) {
	c, err := j.readFile(j.dir + "/current.json")
	if os.IsNotExist(err) {
		return checkpoint{}, nil
	}
	return c, err
}

func (j journal) historyPath(stamp string) string {
	return fmt.Sprintf("%s/history-%s.json", j.dir, stamp)
}

func (j journal) readFile(path string) (checkpoint, error) {
	var c checkpoint
	if err := readJSON(path, &c); err != nil {
		return c, err
	}
	if len(c.Events) == 0 || c.Task.ID == "" {
		return c, errors.New("invalid lifecycle checkpoint")
	}
	for i, e := range c.Events {
		if e.Project != filepath.Base(j.dir) || e.Seq != i+1 || e.Task != c.Task.ID || e.ID != eventKey(e.Task, e.Seq) || (i > 0 && e.Before != c.Events[i-1].State) {
			return c, errors.New("inconsistent lifecycle history")
		}
	}
	last := c.latest()
	if last.Time == "" || filepath.Base(last.Time) != last.Time {
		return c, errors.New("invalid lifecycle history timestamp")
	}
	if last.State != c.Task.State || last.Attempt != c.Task.attempt() {
		return c, errors.New("inconsistent lifecycle checkpoint")
	}
	if !c.Task.strict() && (c.Task.Delivery != nil || c.Task.ReviewExisting || c.Task.Snapshot != "") {
		return c, errors.New("standard review cannot carry a snapshot or delivery plan")
	}
	return c, nil
}
func (c checkpoint) latest() lifecycle { return c.Events[len(c.Events)-1] }
func eventKey(id string, n int) string { return fmt.Sprintf("%s:%d", id, n) }
func attemptKey(t *task) string        { return fmt.Sprintf("%s/%d", t.ID, t.attempt()) }

var errConflict = errors.New("task advanced concurrently")
var errPending = errors.New("previous task or notification still pending")

// A crash before rename leaves the previous valid transaction. Never
// acknowledge a write until the data and its directory have been synced.
func durable(path string, value any) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".stage-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func (j journal) update(fn func(*checkpoint) error) (checkpoint, error) {
	var c checkpoint
	lock, err := os.OpenFile(j.dir+"/event.lock", os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return c, err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return c, err
	}
	c, err = j.read()
	if err != nil {
		return c, err
	}
	if err = fn(&c); err != nil {
		return c, err
	}
	return c, durable(j.dir+"/current.json", &c)
}

func terminal(s string) bool {
	switch s {
	case "PASS", "REPORTED", "FAILED", "STALE", "TIMEOUT", "INTERRUPTED", "CANCELED":
		return true
	}
	return false
}

func allowedChange(c *checkpoint, role, to string) bool {
	from := c.Task.State
	if from == "" {
		return role == "master" && to == "ASSIGNED"
	}
	if from == "STALE" && role == "master" && to == "ASSIGNED" {
		return c.Task.Recheck == 0 && c.Task.Delivery != nil && len(c.Steps) > 0 && c.Steps[len(c.Steps)-1].Phase == "snapshot"
	}
	if terminal(from) {
		return from == "PASS" && to == "STALE"
	}
	if to == "REPORTED" {
		return role == "master" && from == "REVIEWING" && !c.Task.strict() && c.Task.Report != nil
	}
	if terminal(to) && to != "PASS" && to != "STALE" {
		return true
	}
	if to == "WAITING" {
		return from == "RUNNING" && role == "worker" || from == "REVIEWING" && role == "master"
	}
	if from == "WAITING" {
		return to == c.Prior && (role == "worker" && to == "RUNNING" || role == "master" && to == "REVIEWING")
	}
	if role == "worker" {
		switch from {
		case "ASSIGNED":
			return to == "QUEUED"
		case "QUEUED":
			return to == "STARTING"
		case "STARTING":
			return to == "RUNNING"
		case "RUNNING":
			return to == "REPORT_PENDING"
		case "REPORT_PENDING":
			return to == "REVIEW_PENDING"
		}
	}
	if role == "master" {
		switch from {
		case "REVIEW_PENDING":
			return to == "REVIEWING"
		case "REVIEWING":
			return to == "PASS" || to == "REWORK" && !c.Task.reworkLimitReached()
		case "REWORK":
			return to == "ASSIGNED"
		}
	}
	return false
}

func (l *loop) owns(c *checkpoint) bool {
	if l.cfg.safe != c.Safe {
		return false
	}
	if l.cfg.role == "master" {
		return l.cfg.name == c.Master
	}
	return l.cfg.name == c.Task.Target && l.thread == c.WorkerThread && os.Getpid() == c.WorkerPID
}

// A single writer per transition, under a project lock. No socket I/O
// or model calls occur in this critical section.
func (l *loop) change(t *task, to, why string) bool {
	c, err := l.journal.update(func(c *checkpoint) error {
		if t.State == "" {
			if c.Task.ID != "" {
				if !terminal(c.Task.State) || c.Notified == "" || c.latest().Ack == "" {
					return errPending
				}
				if c.Task.ID == t.ID {
					return errConflict
				}
				if err := durable(l.journal.historyPath(c.latest().Time), c); err != nil {
					return err
				}
			}
			*c = checkpoint{Master: l.cfg.name, Safe: l.cfg.safe, WorkerThread: l.peer.Thread, WorkerPID: l.peer.PID, Baseline: t.baseline, Untracked: t.untracked, Initial: t.initial}
		} else if to == "CANCELED" && c.Task.ID == t.ID && c.Task.attempt() == t.attempt() && !terminal(c.Task.State) {
			// The receiver may have advanced QUEUED/RUNNING since this explicit user signal.
			l.adopt(t, c)
		} else if c.Task.ID != t.ID || c.Task.attempt() != t.attempt() || c.Task.State != t.State || len(c.Events) != t.seq {
			return errConflict
		}
		if !l.owns(c) || !allowedChange(c, l.cfg.role, to) || why == "" {
			return errConflict
		}
		if to == "PASS" && (t.Review == nil || t.Review.Verdict != "PASS" || c.ReviewThread != l.thread) {
			return errConflict
		}
		if to == "REPORTED" && (t.Review != nil || c.ReviewThread != l.thread) {
			return errConflict
		}
		if to == "REWORK" && (t.Review == nil || t.Review.Verdict != "FAIL" || c.ReviewThread != l.thread) {
			return errConflict
		}
		if to == "PASS" {
			if p := t.Delivery; p != nil && p.Manifest != "" {
				if l.audit == nil || l.audit.scope != p.Manifest || len(l.audit.remaining) != 0 {
					return errConflict
				}
				c.ReviewedManifest = p.Manifest
			}
			c.Approved = t.approved
		}
		if to == "WAITING" {
			c.Prior = t.State
		}
		if to == "REVIEWING" {
			c.ReviewThread = l.thread
		}
		next := *t
		if t.State == "STALE" && to == "ASSIGNED" {
			next.Recheck = 1
			next.Report = nil
			next.Review = nil
			c.PriorSteps, c.Steps = c.Steps, nil
			c.ReviewThread = ""
			c.Commands = nil
		}
		if t.State == "REWORK" && to == "ASSIGNED" {
			next.Round++
			next.Report = nil
			c.Commands = nil
			c.ReviewThread = ""
		}
		if to == "REVIEW_PENDING" {
			if t.Report == nil || t.Report.Turn == "" || t.Report.Thread != c.WorkerThread || t.Report.Attempt != t.attempt() {
				return errConflict
			}
			c.Results = append(c.Results, *t.Report)
		}
		next.State, next.Reason = to, why
		n := len(c.Events) + 1
		e := lifecycle{ID: eventKey(t.ID, n), Project: filepath.Base(l.journal.dir), Task: t.ID, Attempt: next.attempt(), AttemptID: attemptKey(&next), Seq: n, Worker: t.Target, Agent: l.cfg.name, PID: os.Getpid(), Thread: l.thread, Before: t.State, State: to, Reason: why, Time: nowStamp(), Snapshot: next.Snapshot}
		if l.active.id == t.ID && (l.active.kind == "human" || l.active.attempt == next.attempt()) {
			e.Turn = l.turn
		}
		c.Task = next
		c.Events = append(c.Events, e)
		c.Notified = ""
		return nil
	})
	if err != nil {
		l.storeError(err)
		return false
	}
	l.adopt(t, &c)
	if to == "ASSIGNED" && t.attempt() == 1 {
		l.lastDelivery = ""
		l.lastIssue = ""
	}
	e := c.latest()
	l.log("lifecycle.persisted", fields(e))
	l.log("lifecycle.queued", object{"event_id": e.ID, "task_id": t.ID, "sequence": e.Seq})
	l.watchTask()
	return true
}

func fields(v any) object { var o object; _ = json.Unmarshal(encode(v), &o); return o }

func (l *loop) storeError(err error) {
	if errors.Is(err, errConflict) || errors.Is(err, errPending) {
		l.event("lifecycle.conflict", object{"reason": err.Error()})
		return
	}
	if l.fault == nil {
		l.fault = err
		l.event("lifecycle.storage_error", object{"reason": err.Error()})
		l.notice("任务记录不可写或损坏，暂停自动执行，需人工核对")
	}
}

func (l *loop) adopt(t *task, c *checkpoint) {
	original := t.original
	*t = c.Task
	t.seq, t.original, t.baseline, t.untracked = len(c.Events), original, c.Baseline, c.Untracked
	if t.State == "PASS" {
		t.acceptedAt = c.latest().Time
	}
	l.tasks[t.ID] = t
	l.latest = t
	l.transition = c.latest()
	if !terminal(t.State) {
		l.current = t
	}
}

func (l *loop) recordCommand(o observation) {
	t := l.current
	if t == nil || l.active.id != t.ID || l.active.attempt != t.attempt() {
		return
	}
	_, err := l.journal.update(func(c *checkpoint) error {
		if !l.owns(c) || c.Task.ID != t.ID || c.Task.attempt() != t.attempt() || terminal(c.Task.State) {
			return errConflict
		}
		c.Commands = append(c.Commands, o)
		return nil
	})
	if err != nil {
		l.storeError(err)
	}
}
