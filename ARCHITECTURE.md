# Codex Duo v2.2.0 架构

## 进程与身份

```text
TUI A ⇄ Master bridge ⇄ app-server A
            ⇅ Unix socket + journal
TUI B ⇄ Worker bridge ⇄ app-server B
```

protocol.go 在 WebSocket 与 stdio 间转发 JSON-RPC，基于 Codex 0.179.0 experimental Schema。核对请求 ID、cwd、权限后绑定非 ephemeral Thread，只采信对应 Turn 和 Attempt。link.go 按 UID 和 worktree 隔离 Socket 与角色锁。macOS 校验 PID 和 Binary 身份。协议 22 要求两端权限相同。exchange.go 核对两端 Thread 和消息 ID，入队后 ACK。每 15 秒可用原 ID 重发，最多两次。

tmux.go 用独立 Socket 和锁管理两个 Window。启动核对双方 PID 和 Thread，销毁前验证 owner、Session、Window、Pane。detach 保留 PTY。view.go 原子写出状态，iterm.go 按 Pane、Window 和 Session UUID 更新标题与 idle、working、waiting、background、done、error 状态，不回退到焦点窗口。

## 状态与证据

```text
ASSIGNED → QUEUED → STARTING → RUNNING → REPORT_PENDING
    → REVIEW_PENDING → REVIEWING → PASS
                             ↘ REWORK → ASSIGNED → QUEUED
```

Master 用 task_assign 派单，可用 task_wait 等待。Worker 未提交有效 task_report 时自动收集最终回答、fileChange 和 commandExecution，拒报附警告。双方以最近一次匹配测试为准，中断或缺 exitCode 清空旧成功。改动须双方测试通过，Master 另须读取指定文件。task_review 受 [Schema](review.schema.json) 约束，FAIL 须含阻塞项。无有效结论则 FAILED。

journal.go 在锁内校验身份、状态和序号，经 fsync、rename 和目录同步更新 current.json，下一任务前归档。recovery.go 响应消息并每 600 ms 检查待办，按事件 ID 去重。生命周期收据独立于 Socket ACK。已领取且结果不明的执行或审核进入 INTERRUPTED。

普通 PASS 在审核 Thread 提示。异常终态、无法复验的 STALE 和交付结果触发通知 Turn。每次运行最多尝试三次，未确认可恢复。ACK 无法证明已读。

## Snapshot 与交付

snapshot.go 哈希 HEAD、status、index、diff、文件 mode 和字节，未变的 untracked 基线只省略审核正文。单文件和审核 diff 各限 192 KiB，附加文本限 4 MiB。拒绝冲突、二进制、symlink 和敏感路径。漂移触发 STALE，普通同范围交付最多只读复验一次。旧任务按归档审核或 post-commit 指纹更新查询视图，不写当前 journal。

delivery.go 仅解析 Master 原始人工请求。普通交付按观测编辑或有效报告确认归属，既有 dirty 文件须不变。首发绑定分支、完整 Snapshot 和逐文件清单，Master 必须独立逐项读取和复测。Worker 自报无法授权。

command/exec 保留 Sandbox 和用户 Hooks。commit --only 限定路径，reference-transaction 核实父节点、路径、字节和可执行位。首发及 GitHub Release 在写入前锁定公开身份，更新 ref 和 push 前复核原始 Commit 的 author、committer、固定消息及头部。release.go 检查目标、权限、同名对象及分支和 Tag 的 SHA。按清单复验 Notes、checksum、归档成员和许可，传私有副本给 gh。每步先记录 RUNNING，失败或结果不明不重试。

信任同 UID 进程和本地配置。无独立 worktree 或文件锁，远端检查与发布仍有并发窗口。
