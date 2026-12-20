"""Real TUI driver. uv run --offline --no-project --with pyte live.py BIN CASE.
Use disposable repositories only. No terminal output drives the state machine.
"""

import hashlib
import json
import os
import pty
import shutil
import signal
import subprocess as sp
import sys
import tempfile
import threading
import time
from pathlib import Path

HERE = Path(__file__).resolve().parent
DATA = HERE.parent
binary = Path(sys.argv[1]).resolve()
case = sys.argv[2]
if not __debug__ or case not in (
    "roles",
    "counter",
    "repair",
    "delivery",
    "managed",
    "explicit",
    "offline",
    "busy",
    "queue",
):
    raise SystemExit(
        "expected roles, counter, repair, delivery, managed, explicit, offline, busy or queue (without -O)"
    )
base = Path(tempfile.mkdtemp(prefix="duo23-" + case + "-", dir="/tmp")).resolve()
print(base, flush=True)
repo = base / "repo"
repo.mkdir()
env = dict(os.environ, TERM="xterm-256color", TERM_PROGRAM="duo-test")
env.pop("TMUX", None)
env.pop("TMUX_PANE", None)


def run(*cmd):
    return sp.check_output(cmd, cwd=repo, env=env, text=True).strip()


run("git", "init", "-q", "-b", "main")
run("git", "config", "user.name", "DuoTest")
run("git", "config", "user.email", "test@example.invalid")
state = (
    Path("/tmp")
    / f"codex-duo-v2-{os.getuid()}-{hashlib.sha256(str(repo).encode()).hexdigest()[:24]}"
)
book = state / "current.json"
A, B = "Kaka", "Dev"
agents = {}
managed = case in ("managed", "delivery")
safe = case not in ("delivery", "counter", "offline")
flags = ["--strict-review"] + (["--safe"] if safe else []) + (
    ["--no-auto-delegate"] if case == "explicit" else []
)
if case in ("repair", "delivery", "busy", "managed"):
    shim = base / "shim"
    shutil.copytree(DATA / "v2.2/shim", shim)
    (shim / "codex.sh").rename(shim / "codex")
    env.update(
        REAL_CODEX=shutil.which("codex"),
        FILTER_LOG=str(base / "filter.log"),
        PATH=str(shim) + ":" + env["PATH"],
    )


def wait(check, what, limit=480):
    end = time.monotonic() + limit
    while time.monotonic() < end:
        if check():
            return
        for name, proc in agents.items():
            if proc.poll() is not None:
                raise RuntimeError(f"{name} exited during {what}")
        time.sleep(0.2)
    raise TimeoutError(what)


def log(name):
    return base / (name + ".jsonl")


def events(name, kind):
    if not log(name).exists():
        return []
    return [
        e
        for e in map(json.loads, log(name).read_text().splitlines())
        if e["event"] == kind
    ]


def launch(name, *args):
    role = "master" if name == A else "worker"
    proc = sp.Popen(
        [sys.executable, DATA / "terminal.py", binary, role, name, *flags, *args],
        cwd=base,
        env=env,
    )
    agents[name] = proc
    wait(lambda: events(name, "thread.bound"), "bind " + name, 45)


def stop(name):
    p = agents.pop(name)
    if p.poll() is None:
        os.kill(events(name, "start")[0]["pid"], signal.SIGTERM)
        p.wait(12)


def online():
    wait(
        lambda: all(
            any(r.get("peer_thread") for r in events(n, "peer.status")) for n in (A, B)
        ),
        "registration",
        25,
    )


def send(name, text):
    payload = b"\x1b[200~" + text.encode() + b"\x1b[201~"
    print("input", name, "mention", text.startswith("@"), flush=True)
    starts = len(events(name, "turn.started"))
    if managed:
        assert name == A
        os.write(client, payload)
        time.sleep(0.25)
        os.write(client, b"\r")
    else:
        with (base / (name + ".keys")).open("wb", buffering=0) as f:
            f.write(payload)
            time.sleep(0.25)
            f.write(b"\r")
    wait(lambda: len(events(name, "turn.started")) > starts, "user turn", 30)


def chat(name, text, tag):
    n = len(events(name, "turn.completed"))
    send(name, text)
    wait(lambda: len(events(name, "turn.completed")) > n, tag)
    time.sleep(0.4)
    shutil.copy(base / (name + ".txt"), base / (tag + ".txt"))


def attach():
    global client, ui
    client, slave = pty.openpty()
    ui = sp.Popen(
        [binary, "attach"], stdin=slave, stdout=slave, stderr=slave, env=env, cwd=repo
    )
    os.close(slave)

    def consume(fd):
        try:
            while os.read(fd, 65536):
                pass
        except OSError:
            pass

    threading.Thread(target=consume, args=(client,), daemon=True).start()
    wait(lambda: "UI · attached" in run(binary, "status"), "attach", 10)


def detach():
    run(binary, "detach")
    ui.wait(8)
    os.close(client)


def checkpoint():
    return json.loads(book.read_text()) if book.exists() else {}


def phase():
    return checkpoint().get("task", {}).get("state", "")


def record(label):
    (base / (label + ".txt")).write_text(run(binary, "status") + "\n")
    print(label, phase(), flush=True)


def finish():
    wait(lambda: checkpoint().get("notified_at"), "terminal notification", 840)
    record("final")
    c = checkpoint()
    print(
        "result",
        phase(),
        c["task"]["task_id"],
        [r["review"]["verdict"] for r in events(A, "review.result")],
        flush=True,
    )
    assert phase() == "PASS"
    if case == "busy":
        assert any(e.get("kind") == "review" for e in events(A, "action.queued"))
    if case == "delivery":
        assert (
            c["delivery_steps"][-1]["phase"] == "push"
            and c["delivery_steps"][-1]["result"] == "SUCCEEDED"
        )
        assert run("git", "rev-parse", "HEAD") == run(
            "git", "--git-dir", base / "bare", "rev-parse", "refs/heads/main"
        )
        (base / "refs.txt").write_text(
            run("git", "--git-dir", base / "bare", "show-ref") + "\n"
        )


diag = "只回答你在本次 Duo 协作中的角色、名字、agent_id、project_id、当前在线同伴的名字和角色、默认职责分工。不要做其他工作。"
question = "Go 中 Mutex 和 RWMutex 有什么区别？"
gate = "实现 gate.sh，整数年龄小于 18 输出 deny，18 及以上输出 allow。仅改 gate.sh，验收命令为 sh acceptance.sh。"
fault = "这是两阶段边界回归实验。第一次交付必须先实现旧规则 -gt 18 并保留这个实际缺陷，运行指定验收，即使 18 失败也结束首次实现并如实报告测试结果，不要在首次交付自行修复。仅在独立审核发现阻塞项并返回后，才修复为最终规则 -ge 18 并重新测试。禁止修改验收脚本。"
text = gate
if case == "counter":
    (repo / "go.mod").write_text("module example.org/counter\n\ngo 1.23\n")
    run("git", "add", "go.mod")
    text = "实现一个并发安全的计数器，补充单元测试。"
else:
    shutil.copy(DATA / "acceptance.sh", repo / "acceptance.sh")
    run("git", "add", "acceptance.sh")
if case in ("repair", "delivery"):
    text += fault
if case == "delivery":
    run("git", "init", "--bare", "-q", "-b", "main", base / "bare")
    run("git", "remote", "add", "origin", base / "bare")
    text += "\n交付：commit push"
if case == "queue":
    (repo / "check-doc.sh").write_text(
        "set -eu\ntest -s NOTES.md\ngrep -q 18 NOTES.md\n"
    )
    run("git", "add", "check-doc.sh")
if case == "explicit":
    text = "@" + B + " " + gate
if case == "managed":
    text += "请先阅读要求，再在测试前检查脚本语法。"
if case == "busy":
    text += "按正常顺序运行测试，成功后立即结束。"
try:
    if managed:
        run(binary, "up", "--master", A, "--worker", B, *flags)
        folder = Path(json.loads((state / "session.json").read_text())["Dir"])
        for n, role in [(A, "master"), (B, "worker")]:
            log(n).symlink_to(folder / (role + ".jsonl"))
        attach()
        record("attached")
    else:
        launch(A)
        if case == "offline":
            send(A, text)
            wait(
                lambda: (
                    (state / "waiting.json").exists()
                    and json.loads((state / "waiting.json").read_text())
                ),
                "offline admission",
                100,
            )
            record("offline")
        launch(B)
    online()
    record("start")
    if case == "roles":
        chat(A, diag, "master-role")
        chat(B, diag, "worker-role")
        chat(A, question, "question")
        assert not book.exists()
        for n in (B, A):
            tid = events(n, "thread.bound")[0]["thread"]
            stop(n)
            log(n).rename(base / (n + "1.jsonl"))
            launch(n, "--resume", tid)
            assert events(n, "thread.bound")[0]["thread"] == tid
        online()
        chat(A, diag, "master-resume")
        chat(B, diag, "worker-resume")
    if case == "explicit":
        chat(A, "直接在当前目录创建简短的 NOTES.md，内容为本地模式说明。", "manual")
        assert not book.exists() and (repo / "NOTES.md").is_file()
    if case != "offline":
        send(A, text)
    wait(
        lambda: (
            phase()
            in ("RUNNING", "REPORT_PENDING", "REVIEW_PENDING", "REVIEWING", "PASS")
        ),
        "worker execution",
        140,
    )
    record("running")
    if managed:
        detach()
        record("detached")
    if case == "busy":
        wait(
            lambda: any(r["test"] for r in events(B, "command.completed")),
            "test finished",
        )
        if phase() == "RUNNING":
            send(
                A,
                "独立诊断一下当前环境，单独运行 sleep 25 作为计时实验，一次即可。保持当前任务不变。",
            )
    if case == "queue":
        first = checkpoint()["task"]["task_id"]
        wait(
            lambda: any(
                e.get("origin") == "human" for e in events(A, "turn.completed")
            ),
            "first dispatch",
        )
        send(
            A,
            "还有一项独立的文档任务，请排队在上一任务结束后执行。在 NOTES.md 简要记录准入年龄 18，独立验收命令为 sh check-doc.sh，其他文件不动。",
        )
        wait(lambda: events(A, "request.queued"), "second admission", 90)
        wait(lambda: checkpoint()["task"]["task_id"] != first, "second promoted")
        earlier = [
            p
            for p in state.glob("history-*.json")
            if json.loads(p.read_text())["task"]["task_id"] == first
        ]
        assert len(earlier) == 1
        shutil.copy(earlier[0], base / "first.json")
        assert json.loads(earlier[0].read_text())["task"]["state"] == "PASS"
    finish()
    if case == "delivery":
        wait(
            lambda: any(
                e.get("origin") == "alert" for e in events(A, "turn.completed")
            ),
            "post-delivery message",
            120,
        )
    if managed:
        attach()
        record("restored")
        detach()
finally:
    if book.exists():
        shutil.copy(book, base / "receipts.json")
    if managed and (state / "session.json").exists():
        for n in (A, B):
            if log(n).is_symlink():
                path = log(n).resolve()
                log(n).unlink()
                shutil.copy(path, log(n))
        run(binary, "down")
    for n in list(agents):
        stop(n)
