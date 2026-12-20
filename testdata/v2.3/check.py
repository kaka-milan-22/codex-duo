"""Cross-check live.py evidence. Run with a case name and its private output directory."""

import json
import sys
from pathlib import Path

if not __debug__ or len(sys.argv) != 3:
    raise SystemExit("usage: uv run --no-project check.py CASE DIRECTORY")
case = sys.argv[1]
base = Path(sys.argv[2])


def read(name):
    return [
        json.loads(row) for row in (base / (name + ".jsonl")).read_text().splitlines()
    ]


def rows(log, event, **match):
    return [
        r
        for r in log
        if r["event"] == event and all(r.get(k) == v for k, v in match.items())
    ]


def one(log, event, **match):
    items = rows(log, event, **match)
    assert len(items) == 1, (event, match, len(items))
    return items[0]


a, b = read("Kaka"), read("Dev")
safe = case not in ("counter", "delivery", "offline")
for name, role, stream in [("Kaka", "master", a), ("Dev", "worker", b)]:
    event = one(stream, "role.initialized")
    assert event["agent_id"] == event["project_id"] + "/" + role + "/" + name
    assert event["protocol_version"] == 1 and event["role"] == role
    assert event["auto_delegate"] == (case != "explicit")
    binding = one(stream, "thread.bound")
    assert binding["thread"] == event["thread"]
    if safe:
        assert binding["sandbox"] == "workspaceWrite"
        assert binding["approval"] == "on-request"
    else:
        assert one(stream, "start")["mode"] == "NATIVE"
    if case == "roles":
        before = read(name + "1")
        assert one(before, "thread.bound")["thread"] == binding["thread"]
        assert (
            one(before, "role.initialized")["agent_id"] == event["agent_id"]
            and event["resumed"]
        )
        assert not rows(before, "tool", tool="task_assign")
        assert not rows(before, "task.assigned")
    assert not rows(stream, "transport.error")
assert a[0]["project_id"] == b[0]["project_id"]
assert one(a, "thread.bound")["thread"] != one(b, "thread.bound")["thread"]
assert not rows(b, "tool", tool="task_review") and not rows(
    b, "tool", tool="task_assign"
)
assignments = rows(a, "task.assigned")
calls = rows(a, "tool", tool="task_assign")
assert len(assignments) == len(calls) == (2 if case == "queue" else 1)
for call in calls:
    assert one(a, "turn.started", turn=call["turn"])["origin"] == "human"
    assert not any(
        e["time"] > call["time"]
        and e["turn"] == call["turn"]
        and e["tool"] in ("task_status", "agent_list", "task_wait")
        for e in rows(a, "tool")
    )
assert rows(a, "request.routing")[-1]["mention"] == (
    "Dev" if case == "explicit" else ""
)
if case == "busy":
    wait = one(a, "action.queued", kind="review")
    assert one(a, "turn.started", turn=wait["turn"])["origin"] == "human"
    assert (
        wait["time"]
        < one(a, "turn.completed", turn=wait["turn"])["time"]
        < one(a, "review.started")["time"]
    )
if case in ("offline", "queue"):
    admitted = one(a, "request.queued")
    assert admitted["offline"] == (case == "offline")
    assert (
        admitted["request_id"] == assignments[-1]["task_id"]
        and admitted["time"] < assignments[-1]["time"]
    )
if case in ("delivery", "managed"):
    assert "UI · detached" in (base / "detached.txt").read_text()
    for agent in (a, b):
        bind = one(agent, "thread.bound")
        for name in ("attached", "detached", "restored"):
            text = (base / (name + ".txt")).read_text()
            assert bind["thread"] in text and "pid=" + str(bind["agent_pid"]) in text
    assert "review=PASS" in (base / "restored.txt").read_text()
    assert "review=RUNNING" in (base / "detached.txt").read_text()
if case in ("delivery", "repair", "busy", "managed"):
    assert (base / "filter.log").read_text().count("removed task_report") == 1
    assert not rows(b, "tool", tool="task_report")
if case == "queue":
    assert rows(a, "notification.acknowledged")[0]["time"] < assignments[1]["time"]
books = ["first.json", "receipts.json"] if case == "queue" else ["receipts.json"]
for i, path in enumerate(books):
    c = json.loads((base / path).read_text())
    t = c["task"]
    tid = t["task_id"]
    dispatch = assignments[i]
    assert dispatch["task_id"] == tid and dispatch["owner"] == "Dev"
    assert (
        dispatch["dispatch"]
        == t["dispatch"]
        == ("explicit" if case == "explicit" else "automatic")
    )
    assert (
        t["state"] == "PASS" and t["review"]["verdict"] == "PASS" and c["notified_at"]
    )
    expected = ["FAIL", "PASS"] if case in ("delivery", "repair") else ["PASS"]
    decisions = rows(a, "review.result", task_id=tid)
    assert [r["review"]["verdict"] for r in decisions] == expected
    assert (
        len(c["results"]) == len(decisions) == len(rows(b, "work.started", task_id=tid))
    )
    assert not rows(a, "file.change", task_id=tid)
    if case != "explicit":
        assert not rows(a, "file.change")
    for attempt, (r, review) in enumerate(zip(c["results"], decisions), 1):
        assert r["attempt"] == attempt
        assert r["thread_id"] == c["worker_thread"] == one(b, "thread.bound")["thread"]
        assert (
            review["thread"] == c["review_thread"] == one(a, "thread.bound")["thread"]
        )
        assert review["attempt_id"] == tid + "/" + str(attempt)
        assert rows(b, "file.change", turn=r["turn_id"], status="completed")
        assert (
            one(b, "work.report", turn=r["turn_id"])["snapshot"] == review["snapshot"]
        )
        assert (
            one(a, "review.started", attempt_id=review["attempt_id"])["snapshot"]
            == review["snapshot"]
        )
        assert rows(a, "command.completed", turn=review["turn"], read=True, exit=0)
        for stream, turn in ((b, r["turn_id"]), (a, review["turn"])):
            test = rows(stream, "command.completed", turn=turn, test=True)[-1]
            assert (
                test["exit"]
                == review["exit"]
                == (0 if expected[attempt - 1] == "PASS" else 1)
            )
        if case in ("delivery", "repair", "busy", "managed"):
            assert r["report_source"] == "automatic"
    assert decisions[-1]["snapshot"] == t["snapshot"]
    if len(expected) > 1:
        assert decisions[0]["snapshot"] != decisions[-1]["snapshot"]
    assert len(c["events"]) == len(rows(a, "lifecycle.acknowledged", task_id=tid))
    for seq, e in enumerate(c["events"], 1):
        assert e["sequence"] == seq and e["event_id"] == tid + ":" + str(seq)
        assert e["delivered_at"] and e["acknowledged_at"]
        data = one(a, "lifecycle.acknowledged", event_id=e["event_id"])
        assert all(data.get(k) == v for k, v in e.items())
        one(a + b, "lifecycle.persisted", event_id=e["event_id"])
    one(a, "notification.acknowledged", task_id=tid, state="PASS")
    if case == "delivery":
        steps = c["delivery_steps"]
        assert [s["phase"] for s in steps] == ["stage", "commit", "push"]
        assert all(s["result"] == "SUCCEEDED" and s["exit"] == 0 for s in steps)
        assert (
            steps[-2]["commit"]
            == steps[-1]["commit"]
            == (base / "refs.txt").read_text().split()[0]
        )
    else:
        assert not c.get("delivery_steps")
    print(
        case,
        tid,
        t["dispatch"],
        "→".join(expected),
        "ACK",
        len(c["events"]),
        "reports",
        [r["report_source"] for r in c["results"]],
    )
