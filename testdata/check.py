"""Verify V2's real gate.sh fixture using JSONL events, never the terminal display."""
import json
from pathlib import Path
import sys


def events(rows, kind):
    return [row for row in rows if row["event"] == kind]


def require(condition, description):
    if not condition:
        raise SystemExit("NO-GO: " + description)


def verify(directory, master="A", worker="B"):
    def load(name, role):
        rows = [json.loads(line) for line in (directory / (name + ".jsonl")).read_text().splitlines()]
        bindings = events(rows, "thread.bound")
        require(len(bindings) == 1, name + " must have one binding")
        thread = bindings[0]["thread"]
        require(thread and all(row["role"] == role and row["name"] == name and
                               row.get("thread", thread) in ("", thread) for row in rows), "identity mismatch")
        require(not events(rows, "transport.error"), "transport failure")
        return rows, thread

    a, left = load(master, "master")
    b, right = load(worker, "worker")
    require(left != right, "shared thread")
    for source, dest, peer in [(a, b, right), (b, a, left)]:
        ack = {row["id"] for row in events(source, "message.ack")}
        received = [row["id"] for row in events(dest, "message.received")]
        for msg in events(source, "message.sent"):
            require(msg["id"] in ack and received.count(msg["id"]) == 1 and msg["peer"] == peer,
                    "unacknowledged, duplicate or misrouted delivery")

    assigned = events(a, "task.assigned")
    require(len(assigned) == 1 and assigned[0]["target"] == worker, "expected one assignment")
    task = assigned[0]["task_id"]
    require(all(r.get("task_id", task) == task for r in a+b), "mixed tasks")
    decisions = events(a, "review.result")
    reports = events(b, "work.report")
    require([r["review"]["verdict"] for r in decisions] == ["FAIL", "PASS"], "missing FAIL -> PASS")
    require(len(reports) == 2 and len(events(a, "fix.sent")) == 1, "expected one rework")
    require(decisions[0]["snapshot"] != decisions[1]["snapshot"], "no updated snapshot")
    for i, code in enumerate((1, 0)):
        require(reports[i]["snapshot"] == decisions[i]["snapshot"], "different snapshot")
        for rows, outcome in [(a, decisions[i]), (b, reports[i])]:
            require(outcome["reworks"] == i and outcome["exit"] == code, "wrong attempt or test result")
            evidence = [r for r in events(rows, "command.completed") if r.get("reworks") == i]
            require(any(r["test"] and r["exit"] == code for r in evidence), "missing test execution")
            if rows is a:
                require(any(r["read"] and r["exit"] == 0 for r in evidence), "missing independent source read")
            for item in evidence:
                if outcome.get("turn"):
                    require(outcome["turn"] == item["turn"], "evidence from another turn")
                require(any(r["turn"] == item["turn"] and r["status"] == "completed"
                            for r in events(rows, "turn.completed")), "incomplete turn")
    for rows in (a, b):
        closed = events(rows, "task.closed")
        require(len(closed) == 1 and closed[0]["state"] == "PASS" and
                closed[0]["snapshot"] == decisions[1]["snapshot"], "missing matching acceptance")
    print("GO · historical FAIL → repair → PASS ·", task)
    if events(a, "task.stale"):
        print("STALE · later changes invalidated that acceptance")


if __name__ == "__main__":
    if len(sys.argv) not in (2, 4):
        raise SystemExit("usage: uv run --no-project testdata/check.py LOG_DIR [MASTER WORKER]")
    verify(Path(sys.argv[1]), *sys.argv[2:])
