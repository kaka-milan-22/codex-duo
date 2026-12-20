package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
)

type rpcMessage struct {
	ID     json.RawMessage
	Method string
	Params struct {
		ThreadID, TurnID, ExpectedTurnID, Tool, Path string
		History                                      json.RawMessage
		Ephemeral                                    bool
		Arguments                                    json.RawMessage
		Input                                        []struct{ Type, Text string }
		Turn                                         struct{ ID, Status string }
		Item                                         reviewItem
	}
	Result struct {
		ExitCode *int
		Stdout   *string
		Thread   struct {
			ID, Cwd   string
			Ephemeral bool
		}
		Turn           struct{ ID string }
		Sandbox        struct{ Type string }
		ApprovalPolicy any
	}
	Error json.RawMessage
}

func modify(b []byte, change func(object)) []byte {
	var r map[string]json.RawMessage
	_ = json.Unmarshal(b, &r)
	var p object
	_ = json.Unmarshal(r["params"], &p)
	if p == nil {
		p = object{}
	}
	change(p)
	r["params"] = encode(p)
	return encode(r)
}

// An explicit --safe pins the thread policy, but never the user's cwd.
func keepSafePolicy(p object) {
	delete(p, "permissions")
	delete(p, "sandboxPolicy")
	delete(p, "approvalPolicy")
}

var mentionPattern = regexp.MustCompile(`^[ \t]*@([A-Za-z0-9][A-Za-z0-9_-]{0,31})[ \t]+[^\s]`)

func mention(s string) string {
	if match := mentionPattern.FindStringSubmatch(s); match != nil {
		return match[1]
	}
	return ""
}

func (l *loop) fromUI(b []byte) {
	var m rpcMessage
	if json.Unmarshal(b, &m) != nil {
		l.server(b)
		return
	}
	id, p := string(m.ID), m.Params
	if m.Method == "" && l.approvals[id] {
		delete(l.approvals, id)
		l.event("approval.answered", nil)
		if len(l.approvals) == 0 && !l.canceled {
			l.deadline = l.cfg.deadline()
			l.approvalDeadline = nil
			if l.ownsTurn() && l.current.State == "WAITING" {
				next := "RUNNING"
				if l.cfg.role == "master" {
					next = "REVIEWING"
				}
				l.change(l.current, next, "input received")
			}
		}
		l.publish()
	}
	switch m.Method {
	case "thread/start":
		if !p.Ephemeral {
			b = l.configureThread(b, id, "")
		}
	case "thread/resume", "thread/fork":
		if m.Method == "thread/resume" && p.Path == "" && (len(p.History) == 0 || string(p.History) == "null") && l.cfg.ownsThread(p.ThreadID) {
			b = l.configureThread(b, id, p.ThreadID)
		} else {
			l.event("thread.external", object{"method": m.Method})
			l.detach()
			l.notice("外部或不匹配的 Thread 不参与协作，使用 /new 重新加入")
		}
	case "thread/settings/update":
		if l.cfg.safe && l.thread != "" && p.ThreadID == l.thread {
			b = modify(b, keepSafePolicy)
		}
	case "turn/start":
		if l.thread != "" && p.ThreadID == l.thread {
			if l.busy() {
				l.human = append(l.human, b)
				l.event("user.queued", nil)
				return
			}
			var input strings.Builder
			for _, i := range p.Input {
				if i.Type == "text" {
					input.WriteString(i.Text + "\n")
				}
			}
			granted := l.extendDelivery(input.String())
			l.begin(job{kind: "human"})
			l.user = input.String()
			l.mention = mention(l.user)
			l.pending = id
			l.event("request.routing", object{"mention": l.mention, "auto_delegate": !l.cfg.noAuto, "peer": l.peerState(), "extended_delivery": granted})
			ctx := l.turnContext("human")
			if granted {
				ctx += "\nDelivery authorization is recorded for the approved snapshot. Only acknowledge it, do not run commands. Duo will report actual delivery results separately."
			} else if l.cfg.role == "master" && deliveryOnly(l.user) {
				ctx += "\nDuo could not attach this delivery directive. A standalone grant requires an eligible strict PASS in this thread. Explain that no automatic delivery was authorized. Do not run delivery commands or assign this directive."
				l.notice("无法追加自动交付。需在原审核 Thread 中有符合条件的严格审核 PASS。")
			} else if l.cfg.role == "master" && (l.cfg.strictReview || parseGrant(l.user) != nil) {
				ctx += "\nFor strict review include one exact test_command for changes. Keep delivery commands out of assignments. A delivery grant applies to the first assignment only. Duo handles authorized delivery after strict PASS."
			}
			if n := l.mention; n != "" {
				if err := l.resolve(n); err != nil && !(l.cfg.role == "master" && l.knownWorker(n)) {
					l.notice(err.Error())
					ctx += "\nTell user: " + err.Error() + ". Do not delegate or do it yourself."
				} else if l.cfg.role == "master" {
					ctx += "\nAddress @" + n + ". Use agent_send for conversation or task_assign for delegated work, according to the user's request."
				} else {
					ctx += "\nSend this human message with agent_send targeting " + n + "."
				}
			}
			b = modify(b, func(p object) {
				if l.cfg.safe {
					keepSafePolicy(p)
				}
				ac, _ := p["additionalContext"].(object)
				if ac == nil {
					ac = object{}
				}
				ac["codex-duo"] = object{"kind": "application", "value": ctx}
				p["additionalContext"] = ac
			})
		}
	case "turn/interrupt", "thread/rollback", "thread/unsubscribe":
		if l.thread != "" && p.ThreadID == l.thread && (p.TurnID == "" || p.TurnID == l.turn) {
			l.canceled = true
			if l.ownsTurn() && (p.TurnID == "" || p.TurnID == l.turn) {
				if m.Method == "turn/interrupt" {
					l.end("CANCELED", "user turn/interrupt")
				} else {
					l.end("INTERRUPTED", "thread changed: "+m.Method)
				}
			}
		}
	case "turn/steer":
		if id != "" && l.thread != "" && p.ThreadID == l.thread && l.turn != "" && (p.ExpectedTurnID == "" || p.ExpectedTurnID == l.turn) && l.ownsTurn() {
			if l.steers == nil {
				l.steers = make(map[string]turnDraft)
			}
			l.steers[id] = l.turnDraft
		}
	}
	l.server(b)
}

func (l *loop) supersede(d turnDraft) {
	if l.stagedReport == d.stagedReport {
		l.stagedReport = nil
	}
	if l.stagedReview == d.stagedReview {
		l.stagedReview = nil
	}
	if l.finalAnswer == d.finalAnswer {
		l.finalAnswer = ""
	}
}

func (l *loop) detach() {
	l.end("INTERRUPTED", "thread switched")
	l.thread, l.turn, l.pending, l.bind, l.expected = "", "", "", "", ""
	l.starting, l.canceled, l.interruptPending = false, false, false
	l.approvalDeadline = nil
	l.deadline, l.approvals, l.queue, l.audit = nil, nil, nil, nil
	l.active = job{}
	l.steers, l.turnDraft = nil, turnDraft{}
	for _, b := range l.human {
		var m rpcMessage
		json.Unmarshal(b, &m)
		l.ui(encode(object{"id": m.ID, "error": object{"code": -32000, "message": "thread switched, resubmit input"}}))
	}
	l.human = nil
	l.publish()
}

func (l *loop) fromServer(b []byte) {
	var m rpcMessage
	if json.Unmarshal(b, &m) != nil {
		l.ui(b)
		return
	}
	id, p := string(m.ID), m.Params
	if m.Method == "" && id != "" {
		if draft, ok := l.steers[id]; ok {
			delete(l.steers, id)
			if len(m.Error) == 0 {
				l.supersede(draft)
				l.event("user.steer", nil)
			}
		}
		if id == l.shipping {
			l.delivered(m.Result.ExitCode, "command failed or denied by app-server", m.Result.Stdout)
			l.publish()
			return
		}
		if id == l.bind {
			resume := l.resuming
			l.bind, l.resuming = "", ""
			t := m.Result.Thread
			root, _ := filepath.EvalSymlinks(t.Cwd)
			policyOK := !l.cfg.safe || m.Result.Sandbox.Type == "workspaceWrite" && m.Result.ApprovalPolicy == "on-request"
			if (resume == "" || resume == t.ID) && !t.Ephemeral && t.ID != "" && root == l.cfg.workingDir() && root != "" && policyOK {
				l.thread = t.ID
				l.boundRole(resume != "")
				l.event("thread.bound", object{"sandbox": m.Result.Sandbox.Type, "approval": m.Result.ApprovalPolicy})
				l.publish()
			} else {
				l.event("unavailable", object{"sandbox": m.Result.Sandbox.Type, "approval": m.Result.ApprovalPolicy})
				l.notice("当前目录或权限不匹配，未连接另一侧")
			}
		}
		if id == l.pending {
			l.pending = ""
			l.expected = m.Result.Turn.ID
			if len(m.Error) > 0 || l.expected == "" || l.turn != "" && l.turn != l.expected {
				l.starting = false
				l.event("turn.rejected", nil)
				if l.ownsTurn() {
					l.end("FAILED", "turn rejected or wrong turn ID")
				}
				l.notice("Turn 启动失败")
				l.deadline = nil
				l.publish()
				l.drain()
			} else if l.starting && l.starts[l.expected] {
				l.started(l.expected)
			}

		}
		if strings.HasPrefix(id, `"duo-`) {
			return
		}
	}
	active := l.thread != "" && p.ThreadID == l.thread
	if m.Method == "item/tool/call" && duoTool(p.Tool) {
		if !active || l.turn == "" || p.TurnID != l.turn || l.canceled {
			l.reply(m.ID, false, "unbound or canceled turn")
			return
		}
		l.call(m)
		return
	}
	l.ui(b)
	if !active {
		return
	}
	switch m.Method {
	case "item/started", "item/completed":
		if p.TurnID != "" && p.TurnID == l.turn && !l.canceled {
			if m.Method == "item/completed" && p.Item.Type == "fileChange" {
				for _, f := range p.Item.Changes {
					name := f.Path
					if filepath.IsAbs(name) {
						name, _ = filepath.Rel(l.cfg.root, name)
					}
					if reportablePath(name) {
						l.event("file.change", object{"file": name, "status": p.Item.Status, "origin": l.active.kind})
						if l.audit != nil && p.Item.Status == "completed" {
							l.edits = append(l.edits, name)
						}
					}
				}
			}
		}
		if m.Method == "item/started" {
			return
		}
		if l.audit != nil && l.turn != "" && l.turn == p.TurnID && !l.canceled {
			l.audit.record(p.Item)
			if p.Item.Type == "agentMessage" && (p.Item.Phase == "final_answer" || p.Item.Phase == "") {
				l.finalAnswer = p.Item.Text
			}
			if p.Item.Type == "commandExecution" {
				o := observation{Turn: l.turn, Thread: l.thread, Role: l.cfg.role, Test: exactCommand(p.Item.Command, l.audit.test), Status: p.Item.Status, Exit: p.Item.ExitCode}
				l.commands = append(l.commands, o)
				l.recordCommand(o)
				l.event("command.completed", object{"read": exactCommand(p.Item.Command, l.audit.read), "test": exactCommand(p.Item.Command, l.audit.test), "exit": p.Item.ExitCode})
			}
		}
	case "turn/started":
		if l.starting && !l.pastTurns[p.Turn.ID] {
			if l.expected == "" {
				l.starts[p.Turn.ID] = true
			} else if l.expected == p.Turn.ID {
				l.started(p.Turn.ID)
			}
		}
	case "turn/completed":
		if l.turn != "" && p.Turn.ID == l.turn {
			l.completed(p.Turn.Status)
		}
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval", "item/tool/requestUserInput", "mcpServer/elicitation/request":
		if l.turn != "" && (p.TurnID == "" || p.TurnID == l.turn) {
			if len(l.approvals) == 0 {
				l.approvalDeadline = l.cfg.deadline()
				if l.ownsTurn() && (l.current.State == "RUNNING" || l.current.State == "REVIEWING") {
					l.change(l.current, "WAITING", m.Method)
				}
			}
			l.approvals[id] = true
			l.deadline = nil
			l.publish()
			l.event("approval.waiting", object{"method": m.Method})
		}
	}
}
