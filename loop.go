package main

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"time"
)

type object = map[string]any

const (
	maxFixes       = 3
	standardReview = "standard"
	strictReview   = "strict"
)

type agent struct {
	Version     int     `json:"protocol_version"`
	RoleVersion int     `json:"role_version"`
	NoAuto      bool    `json:"no_auto_delegate,omitempty"`
	Name        string  `json:"name"`
	Role        string  `json:"role"`
	Thread      string  `json:"thread_id"`
	PID         int     `json:"pid"`
	Status      string  `json:"status"`
	Root        string  `json:"working_directory"`
	Current     *string `json:"current_task_id"`
	Last        string  `json:"last_result,omitempty"`
	Safe        bool    `json:"safe"`
}

type assignment struct {
	Target         string `json:"target"`
	Objective      string `json:"objective"`
	Instructions   string `json:"instructions"`
	Criteria       string `json:"acceptance_criteria"`
	Test           string `json:"test_command"`
	ReviewExisting bool   `json:"review_existing,omitempty"`
}
type observation struct {
	Turn   string `json:"turn_id"`
	Thread string `json:"thread_id"`
	Role   string `json:"role"`
	Test   bool   `json:"test"`
	Status string `json:"status"`
	Exit   *int   `json:"exit"`
}
type report struct {
	Edits    []string      `json:"file_changes,omitempty"`
	Source   string        `json:"report_source"`
	Thread   string        `json:"thread_id"`
	Turn     string        `json:"turn_id"`
	Attempt  int           `json:"attempt"`
	Commands []observation `json:"commands"`
	Warnings []string      `json:"warnings,omitempty"`
	Observed []string      `json:"observed_files"`
	Verified bool          `json:"test_succeeded"`
	ID       string        `json:"task_id"`
	Status   string        `json:"status"`
	Summary  string        `json:"summary"`
	Files    []string      `json:"changed_files"`
	Tests    []string      `json:"tests"`
	Issues   []string      `json:"known_issues"`
	Exit     *int          `json:"observed_test_exit,omitempty"`
}
type task struct {
	ReviewMode        string `json:"review_mode,omitempty"`
	Dispatch          string `json:"dispatch,omitempty"`
	ReasonCode        string `json:"dispatch_reason,omitempty"`
	Recheck           int    `json:"recheck,omitempty"`
	initial, approved map[string]fileStamp
	Delivery          *deliveryPlan `json:"delivery,omitempty"`
	assignment
	ID        string   `json:"task_id"`
	State     string   `json:"state"`
	Round     int      `json:"reworks"`
	Snapshot  string   `json:"snapshot"`
	Head      string   `json:"head"`
	Dirty     []string `json:"existing_changes"`
	Report    *report  `json:"report,omitempty"`
	Review    *verdict `json:"review,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	seq       int
	original  string // local user request, never broadcast to peer
	baseline  string
	untracked baselineFiles

	acceptedAt string // identifies the immutable history file after rollover
}

func (t *task) attempt() int { return t.Round + 1 + t.Recheck }

// Checkpoints from before review modes always used strict review.
func (t *task) strict() bool { return t.ReviewMode != standardReview }

func (t *task) reworkLimitReached() bool { return t.strict() && t.Round >= maxFixes }

type job struct {
	kind, id, text string
	attempt        int
}

// A steer only supersedes the draft that was present when it was sent.
type turnDraft struct {
	finalAnswer  string
	stagedReport *report
	stagedReview *verdict
}

// All state transitions run on the local TUI bridge goroutine.
type loop struct {
	resuming, queueWarning, lastPeerName string
	deliveryUsed                         bool
	starts                               map[string]bool
	edits                                []string
	shipping                             string
	releaseDir                           string
	shipDeadline                         <-chan time.Time
	lastDelivery                         string

	journal          journal
	latest           *task
	transition       lifecycle
	pendingEvents    int
	fault            error
	pastTurns        map[string]bool
	alertAck         string
	alertRetries     int
	retryAfter       time.Time
	approvalDeadline <-chan time.Time
	reportRejected   bool
	commands         []observation
	lastIssue        string

	cfg                                               config
	lastTurn, lastState, lastSnapshot                 string
	log                                               func(string, object)
	server, ui                                        func([]byte)
	thread, turn, bind, pending, expected             string
	starting, canceled, interruptPending              bool
	approvals                                         map[string]bool
	deadline, taskDeadline, waitDeadline, ackDeadline <-chan time.Time
	conn                                              net.Conn
	peer                                              agent
	registry                                          map[string]agent
	tasks                                             map[string]*task
	waitingInput                                      map[string]string
	current                                           *task
	queue                                             []job
	human                                             [][]byte
	active                                            job
	seq                                               int
	seen                                              map[string]bool
	unacked                                           map[string]pendingPacket
	waitID                                            json.RawMessage
	user, mention                                     string
	audit                                             *audit
	steers                                            map[string]turnDraft
	turnDraft
}

func (l *loop) init() {
	l.pastTurns = map[string]bool{}
	l.registry = map[string]agent{}
	l.tasks = map[string]*task{}
	l.waitingInput = map[string]string{}
	l.seen = map[string]bool{}
	l.unacked = map[string]pendingPacket{}
	l.publish()
}

func encode(v any) []byte { b, _ := json.Marshal(v); return b }
func (l *loop) event(name string, data object) {
	if data == nil {
		data = object{}
	}
	data["thread"], data["turn"] = l.thread, l.turn
	if t := l.current; t != nil {
		data["task_id"], data["reworks"] = t.ID, t.Round
		data["attempt_id"], data["attempt"] = attemptKey(t), t.attempt()
	}
	l.log(name, data)
}
func (l *loop) notice(message string) {
	l.ui(encode(object{"method": "warning", "params": object{"threadId": l.thread, "message": "[codex-duo] " + message}}))
}
func (l *loop) rpc(method string, params object) string {
	l.seq++
	id := fmt.Sprintf("duo-%d", l.seq)
	l.server(encode(object{"method": method, "id": id, "params": params}))
	return string(encode(id))
}

func (l *loop) busy() bool { return l.shipping != "" || l.starting || l.turn != "" || l.pending != "" }

func (l *loop) begin(j job) {
	l.active = j
	l.deliveryUsed = false
	l.starts = map[string]bool{}
	l.commands, l.edits = nil, nil
	l.reportRejected = false
	l.starting, l.canceled, l.interruptPending = true, false, false
	l.user, l.mention, l.expected = "", "", ""
	l.audit, l.steers, l.turnDraft = nil, nil, turnDraft{}
	l.deadline = l.cfg.deadline()
	l.publish()
}
func (l *loop) started(id string) {
	if id == "" || id == l.turn || l.pastTurns[id] {
		return
	}
	if l.turn != "" || l.expected != "" && l.expected != id {
		l.event("turn.unexpected", object{"received": id})
		return
	}
	l.turn, l.starting = id, false
	l.approvals = map[string]bool{}
	l.deadline = l.cfg.deadline()
	if l.interruptPending {
		l.rpc("turn/interrupt", object{"threadId": l.thread, "turnId": id})
	}
	l.event("turn.started", object{"origin": l.active.kind})
	if l.active.kind == "work" && l.ownsTurn() && l.current.State == "STARTING" {
		l.change(l.current, "RUNNING", "worker turn started")
	}
	if l.active.kind == "alert" {
		l.ackAlert(l.active.id)
	}
	l.publish()
}

func (l *loop) interrupt(reason string) {
	if reason == "user canceled" {
		l.end("CANCELED", reason)
	} else if l.ownsTurn() {
		l.end("TIMEOUT", reason)
	}
	if l.busy() && !l.canceled {
		l.stopTurn()
	}
}
func (l *loop) ownsTurn() bool {
	t := l.current
	return t != nil && l.active.id == t.ID && (l.active.kind == "human" || l.active.attempt == t.attempt())
}
func (l *loop) stopTurn() {
	l.canceled = true
	l.interruptPending = l.starting
	l.deadline = nil
	if l.turn != "" {
		l.rpc("turn/interrupt", object{"threadId": l.thread, "turnId": l.turn})
	}
}
func (l *loop) end(state, reason string) {
	t := l.current
	if t == nil {
		return
	}
	if !l.change(t, state, reason) {
		return
	}
	l.finalize(t)
	if l.peer.Thread != "" {
		l.deliver("closed", object{"id": t.ID, "state": state, "snapshot": t.Snapshot, "reason": reason, "attempt": t.attempt()})
	}
}
func (l *loop) finalize(t *task) {
	state, reason := t.State, t.Reason
	if state != "PASS" && state != "REPORTED" {
		l.lastIssue = reason
	}
	if l.ownsTurn() && l.busy() && !l.canceled && (l.starting || l.turn != "" && !l.pastTurns[l.turn]) && l.active.kind != "human" {
		l.stopTurn()
	}
	l.lastState, l.lastSnapshot = state, t.Snapshot
	l.event("task.closed", object{"state": state, "reason": reason, "snapshot": t.Snapshot})
	if l.cfg.role == "worker" {
		l.notice(fmt.Sprintf("%s · %s · %s", t.ID, state, reason))
	}
	l.answerWait(false, state+" "+reason)
	self := l.registry[l.cfg.name]
	self.Last = t.ID + " " + state + " " + reason
	l.registry[self.Name] = self
	l.current = nil
	l.taskDeadline = nil
	l.publish()
}

func (l *loop) completed(status string) {
	// Never finalize a decision under an unresolved correction.
	for _, draft := range l.steers {
		l.supersede(draft)
	}
	l.lastTurn = status
	l.pastTurns[l.turn] = true
	l.approvalDeadline = nil
	l.event("turn.completed", object{"status": status, "origin": l.active.kind})
	ok := status == "completed" && !l.canceled && len(l.approvals) == 0
	l.pending, l.expected = "", ""
	l.starting, l.interruptPending = false, false
	l.deadline, l.approvals = nil, nil
	if t := l.current; t != nil && l.ownsTurn() {
		switch {
		case !ok:
			l.canceled = true
			state := "FAILED"
			if status == "interrupted" {
				state = "INTERRUPTED"
			}
			l.end(state, "turn "+status+" or outstanding input")
		case l.active.kind == "work":
			l.finishWork(t)
		case l.active.kind == "review":
			l.finishReview(t)
		}
	}
	l.turn = ""
	l.active = job{}
	l.audit, l.steers, l.turnDraft = nil, nil, turnDraft{}
	l.publish()
	l.drain()
}

func (l *loop) shutdown() {
	if l.conn != nil {
		l.conn.Close()
	}
}

func (l *loop) refresh(t *task) {
	if t == nil {
		return
	}
	if t.State == "STALE" {
		l.invalidateLast(t)
		return
	}
	if t.State != "PASS" || !t.strict() {
		return
	}
	c, err := l.journal.read()
	if err != nil {
		l.storeError(err)
		return
	}
	if c.Task.ID != t.ID {
		// A later assignment owns current.json. Read the archived fingerprint
		// (including a possible commit after PASS), never replay its actions.
		expected := t.Snapshot
		if t.acceptedAt != "" {
			prior, err := l.journal.readFile(l.journal.historyPath(t.acceptedAt))
			if err != nil || prior.Task.ID != t.ID || prior.Task.State != "PASS" ||
				prior.Task.Snapshot != t.Snapshot || prior.latest().Time != t.acceptedAt {
				t.State, t.Reason = "STALE", "cannot verify archived snapshot"
				l.invalidateLast(t)
				return
			}
			expected = prior.expectedSnapshot()
		}
		if s, err := capture(); err != nil || s.ID != expected {
			t.State, t.Reason = "STALE", "snapshot changed"
			l.invalidateLast(t)
		}
		return
	}
	if c.Notified == "" && len(c.Steps) > 0 {
		return
	}
	if s, e := capture(); e != nil || s.ID != c.expectedSnapshot() {
		if !l.change(t, "STALE", "snapshot changed") {
			return
		}
		l.lastState = "STALE"
		l.event("task.stale", object{"id": t.ID})
		l.invalidateLast(t)
	}
}
func (l *loop) invalidateLast(t *task) {
	for name, a := range l.registry {
		if strings.HasPrefix(a.Last, t.ID+" ") {
			a.Last = t.ID + " STALE"
			l.registry[name] = a
		}
	}
}
