package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Admission FIFO, written only by the holder of master.lock. A queued
// request is not an execution attempt. The current journal remains the
// sole authority from ASSIGNED onwards.
type queuedTask struct {
	assignment
	ID, Master, Dispatch string
	ReviewMode           string `json:"review_mode,omitempty"`
	Safe                 bool
	Plan                 *deliveryPlan
}

func (l *loop) knownWorker(name string) bool {
	if l.mention != "" && l.mention != name {
		return false
	}
	if l.peer.Thread != "" || l.registry[name].Status == "FAILED" {
		return false
	}
	return name == "" && l.mention == "" || name != "" && (name == l.cfg.peerName || l.registry[name].Role == "worker")
}

func (l *loop) waiting() []queuedTask {
	if l.journal.dir == "" {
		return nil
	}
	var q []queuedTask
	if err := readJSON(l.journal.dir+"/waiting.json", &q); err != nil && !os.IsNotExist(err) {
		l.storeError(err)
	}
	return q
}
func (l *loop) saveWaiting(q []queuedTask) bool {
	if err := durable(l.journal.dir+"/waiting.json", q); err != nil {
		l.storeError(err)
		return false
	}
	return true
}
func (l *loop) waitingIDs() []string {
	ids := []string{}
	for _, q := range l.waiting() {
		ids = append(ids, q.ID)
	}
	return ids
}
func (l *loop) queuedTool(id string, cancel bool, ok func(any), fail func(string)) bool {
	if l.tasks[id] != nil {
		return false
	}
	q := l.waiting()
	for i, r := range q {
		if r.ID != id || r.Master != l.cfg.name || r.Safe != l.cfg.safe {
			continue
		}
		state := "QUEUED"
		if cancel {
			if !l.saveWaiting(append(q[:i], q[i+1:]...)) {
				fail("queue storage failed")
				return true
			}
			delete(l.waitingInput, id)
			state = "CANCELED"
			l.event("request.canceled", object{"request_id": id, "reason": "explicit task_cancel"})
		}
		ok(object{"task_id": id, "state": state, "target": r.Target, "review_mode": r.ReviewMode})
		return true
	}
	return false
}

func (l *loop) assignRequest(a assignment) (object, error) {
	if deliveryOnly(l.user) {
		return nil, errors.New("a standalone delivery directive cannot start a new assignment")
	}
	l.seq++
	r := queuedTask{assignment: a, ID: fmt.Sprintf("task-%s-%d", l.thread, l.seq), Master: l.cfg.name, Safe: l.cfg.safe, Dispatch: "automatic", ReviewMode: standardReview}
	// One human directive authorizes one delivery, even when this turn
	// creates multiple tasks. Consume it only after successful admission.
	if !l.deliveryUsed {
		r.Plan = authorize(l.user)
	}
	if l.cfg.strictReview || r.ReviewExisting || r.Plan != nil {
		r.ReviewMode = strictReview
		if strings.ContainsAny(r.Test, "\r\n") {
			return nil, errors.New("strict review requires a single verification command")
		}
	}
	if l.mention != "" {
		r.Dispatch = "explicit"
	}
	q := l.waiting()
	if l.fault != nil {
		return nil, l.fault
	}
	if len(q) > 0 || l.current != nil || l.peer.Thread == "" || l.conn == nil {
		if len(q) >= 64 {
			return nil, errors.New("work queue full")
		}
		if r.Plan != nil && r.Plan.Manifest != "" {
			return nil, errors.New("manifest requires immediate independent review with online Worker")
		}
		for _, prior := range q {
			if prior.assignment == a {
				return nil, errors.New("already queued: " + prior.ID)
			}
		}
		if l.current != nil && l.current.assignment == a {
			return nil, errors.New("already active: " + l.current.ID)
		}
		if !l.saveWaiting(append(q, r)) {
			return nil, l.fault
		}
		l.waitingInput[r.ID] = l.user
		l.deliveryUsed = l.deliveryUsed || r.Plan != nil
		l.event("request.queued", object{"request_id": r.ID, "target": r.Target, "review_mode": r.ReviewMode, "dispatch": r.Dispatch, "offline": l.peer.Thread == ""})
		return object{"task_id": r.ID, "state": "QUEUED", "target": r.Target, "review_mode": r.ReviewMode, "delivery_requested": r.Plan != nil, "online": l.peer.Thread != ""}, nil
	}
	if err := l.startRequest(r, l.user); err != nil {
		return nil, err
	}
	l.active.id = r.ID
	l.deliveryUsed = l.deliveryUsed || r.Plan != nil
	return object{"task_id": r.ID, "target": r.Target, "review_mode": r.ReviewMode, "delivery_requested": r.Plan != nil, "state": l.current.State, "peer_status": l.peer.Status}, nil
}

func (l *loop) startRequest(r queuedTask, original string) error {
	plan := r.Plan
	if plan != nil && plan.Initial {
		if err := initialPreflight(); err != nil {
			return err
		}
	}
	var s snapshot
	if r.ReviewMode != standardReview || plan != nil || r.ReviewExisting {
		r.ReviewMode = strictReview
		var err error
		s, err = capture()
		if err != nil {
			return err
		}
	}
	if plan != nil && plan.Manifest != "" {
		if _, err := plan.prepareManifest(s); err != nil || !nonempty(r.Test) {
			return errors.New("manifest mismatch or missing independent test")
		}
		if plan.Repo != "" {
			if _, err := plan.githubTarget(); err != nil {
				return err
			}
		}
	}
	why := "master_execution_decision"
	if r.Dispatch == "explicit" {
		why = "user_mention"
	}
	t := &task{ReviewMode: r.ReviewMode, initial: s.stamps, Delivery: plan, assignment: r.assignment, Dispatch: r.Dispatch, ReasonCode: why, ID: r.ID, Snapshot: s.ID, Head: s.Head, Dirty: s.Files, original: original, baseline: s.ID, untracked: s.untracked}
	if !l.change(t, "ASSIGNED", "master assigned task") {
		return errors.New("task or notification still pending, check status")
	}
	l.publish()
	l.deliver("work", t)
	l.event("task.assigned", object{"target": t.Target, "base": s.ID, "review_mode": t.ReviewMode, "peer_status": l.peer.Status, "dispatch": t.Dispatch, "reason": why, "owner": t.Target, "delivery_requested": plan != nil})
	return nil
}

// Publish ASSIGNED before popping. Recovery recognizes the same id if
// interrupted between the journal commit and removal of the FIFO head.
func (l *loop) promote(last string) bool {
	q := l.waiting()
	if len(q) == 0 || l.fault != nil {
		return false
	}
	r := q[0]
	if r.ID == last {
		l.saveWaiting(q[1:])
		return false
	}
	if r.Master != l.cfg.name || r.Safe != l.cfg.safe || l.cfg.noAuto && r.Dispatch != "explicit" || l.conn == nil || l.peer.Thread == "" || l.peer.Status != "IDLE" || l.peer.Current != nil || r.Target != "" && r.Target != l.peer.Name {
		return false
	}
	r.Target = l.peer.Name
	if err := l.startRequest(r, l.waitingInput[r.ID]); err != nil {
		if l.queueWarning != r.ID {
			l.notice("Queued " + r.ID + " paused: " + err.Error())
			l.queueWarning = r.ID
		}
		return false
	}
	delete(l.waitingInput, r.ID)
	l.saveWaiting(q[1:])
	return true
}

// STARTING is the durable execution claim. Never transfer a claimed turn,
// rework or verification retry. The old worker and the replacement use the
// same role lock; compare the journal again in case STARTING won the race.
func unclaimed(t *task) bool {
	return t.Round == 0 && t.Recheck == 0 && (t.State == "ASSIGNED" || t.State == "QUEUED")
}
func (l *loop) bindUnclaimed(old checkpoint) {
	c, err := l.journal.update(func(c *checkpoint) error {
		if !l.owns(c) || c.Task.ID != old.Task.ID || c.WorkerPID != old.WorkerPID || c.WorkerThread != old.WorkerThread || !unclaimed(&c.Task) || l.peer.Name != c.Task.Target {
			return errConflict
		}
		c.WorkerThread, c.WorkerPID = l.peer.Thread, l.peer.PID
		return nil
	})
	if err != nil {
		l.storeError(err)
		return
	}
	l.event("queue.rejoined", object{"worker_thread": c.WorkerThread, "worker_pid": c.WorkerPID})
	l.watchTask()
	l.deliver("work", c.Task)
}
