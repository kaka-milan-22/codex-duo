# Codex Duo 架构

## Role Protocol v1

`role.go` 是职责模板和身份的唯一来源。Agent ID 由 Project ID、启动角色和名称组成。Registry 的传输版本为 24，旧端无法识别新增终态 REPORTED。角色版本保持 v1。托管模式启动时已知同伴名称，手动模式可先离线。每次 Turn 从当前 Registry 读取状态，启动时的成员快照不决定路由。

核对 [Codex app-server 协议](https://developers.openai.com/codex/app-server/) 和 0.179.0 本机 `codex app-server generate-json-schema --experimental`。非 ephemeral `thread/start` 在已有 `developerInstructions` 之后追加 Duo 的应用角色说明和身份，按角色注册 Dynamic Tools。`thread/resume` 只对私有目录中有同项目、同名、同角色、同权限记录的 ID 重注入职责，复用 Codex 持久化的 Tools。恢复响应再核对 Thread、cwd 和权限。禁止用 path 或 history 替换协作来源。恢复时更新序列起点，防止消息和任务 ID 与旧进程冲突。`turn/start` 仅在 `additionalContext` 补实时成员、当前任务和路由提示。用户的 AGENTS.md 和全局配置保持原样。

Master 根据用户意图选择直接处理、用 `agent_send` 通信或用 `task_assign` 派单。`@Name` 指定接收方。双方在人工和自动 Turn 都能发消息，普通消息不创建任务或追加授权。Master 可在编辑后转派，同一人工 Turn 可派发多个不同任务并查询状态。一条交付授权只绑定第一个成功派发或入队的任务。严格审核期间，Master 的 fileChange 会阻止 PASS。

NATIVE 模式只启动 `codex app-server --stdio`，保留 TUI 的权限、审批和 cwd 字段。显式 `--safe` 固定 workspace-write / on-request，并校验绑定响应。两种模式均不注入全局 Git Hooks。只有显式指定正数 `--timeout` 时才为 Turn、审批和任务启动计时器。用户中断和队列取消独立于计时器。

## 排队和恢复

`dispatch.go` 在原有单活动任务之外维护最多 64 个尚未开始的请求。仅持 Master 锁的进程写入私有 `waiting.json`，记录任务边界、目标、授权和审核模式。原始用户文本只驻留内存，重启后依赖结构化任务说明和验收条件。离线或上一任务未结束时返回 QUEUED 和 ID，支持查询和取消，不声称已启动。命名任务不改投，未命名的首次离线请求等待第一个符合条件的 Worker。严格任务在出队执行时捕获新基线。绑定 Manifest 的发布需要立即核对，不能延迟入队。

先将 ASSIGNED 写入原 journal，再移除队头。若此时崩溃，对照当前任务 ID 去重。首次 ASSIGNED 或 QUEUED 尚未领取且原 PID 已退出时，允许同名 Worker 经 journal 锁核对后接续。STARTING 及以后不重放，返工仍绑定原 Worker。Worker 空闲时可以在等待验收期间接收独立人工 Turn。同一 Thread 的 Turn 仍串行。`turn/steer` 原样透传，按请求 ID 核对响应。被拒的补充指示保留已暂存的结果，接受后清除旧草稿。Turn 结束时仍未确认的补充指示也会使对应草稿失效。

## 进程与身份

```text
TUI A ⇄ Master bridge ⇄ app-server A
            ⇅ Unix socket + journal
TUI B ⇄ Worker bridge ⇄ app-server B
```

protocol.go 在 WebSocket 与 stdio 间转发 JSON-RPC，基于 Codex 0.179.0 experimental Schema。核对请求 ID、cwd 和启动模式后绑定非 ephemeral Thread，只采信对应 Turn 和 Attempt。link.go 按 UID 和项目路径隔离 Socket 与角色锁。Git worktree 内用根目录作为项目路径，其他情况用当前目录的物理路径。手动启动保留原 cwd。macOS 校验 PID 和 Binary 身份。两端的 `--safe` 选项须一致。exchange.go 核对两端 Thread 和消息 ID，入队后 ACK。每 15 秒可用原 ID 重发，最多两次。

tmux.go 用独立 Socket 和锁管理两个 Window。启动核对双方 PID 和 Thread，销毁前验证 owner、Session、Window、Pane。detach 保留 PTY。view.go 原子写出状态，iterm.go 按 Pane、Window 和 Session UUID 更新标题与 idle、working、waiting、background、done、error 状态，不回退到焦点窗口。

## 状态与证据

```text
ASSIGNED → QUEUED → STARTING → RUNNING → REPORT_PENDING
    → REVIEW_PENDING → REVIEWING → PASS / REPORTED
                             ↘ REWORK → ASSIGNED → QUEUED
```

Master 用 task_assign 派单，可用 task_wait 等待。Worker 未提交有效 task_report 时自动收集完整最终回答、fileChange 和 commandExecution，拒报附警告。完整报告写入 journal，Socket 只传唤醒通知。审核模式随队列和 journal 持久化。没有 `review_mode` 的旧记录沿用严格审核。

普通任务使用 `standard`。Runtime 不扫描 worktree，测试命令可选。Master 根据目标自行核验，review 可用 `PASS 原因`、`FAIL 返工要求`、`BLOCKED 原因`，也兼容原结构化结论。FAIL 返回原 Worker，BLOCKED 以 FAILED 结束。审核 Turn 正常结束且没有有效 task_review 时以 REPORTED 收尾，确认通知后可继续出队。该状态只表示收到报告，聊天内容不会被推断为 PASS。普通 PASS 和 REPORTED 都不能追加自动交付授权。

Master 的 `--strict-review`、单次 `review_existing=true` 或有效自动交付授权会选择 `strict`。双方以最近一次匹配测试为准，中断或缺 exitCode 清空旧成功。改动须双方测试通过，Master 另须读取指定文件。task_review 受 [Schema](review.schema.json) 约束，FAIL 须含阻塞项，最多返工三次。

journal.go 在锁内校验身份、状态和序号，经 fsync、rename 和目录同步更新 current.json，下一任务前归档。recovery.go 响应消息并每 600 ms 检查待办，按事件 ID 去重。生命周期收据独立于 Socket ACK。已领取且结果不明的执行或审核进入 INTERRUPTED。

普通 PASS 在审核 Thread 提示。异常终态、无法复验的 STALE 和交付结果触发通知 Turn。每次运行最多尝试三次，未确认可恢复。ACK 无法证明已读。

## 严格审核的 Snapshot 与自动交付

snapshot.go 哈希 HEAD、status、index、完整 diff、文件 mode 和字节。默认从审核正文和读取命令中省略未变的 untracked 基线。复验已有工作时，Master 可在 task_assign 指定 `review_existing=true` 将这些文件纳入审核。两种方式生成同一 Snapshot ID，保留基线缺失检查和交付归属。单文件和 Git metadata 各限 192 KiB，tracked patch 和合成新增文本各限 4 MiB。拒绝冲突、二进制、symlink 和敏感路径。无法无损传输的非 UTF-8 diff 会阻止审核。

审核 diff 在 192 KiB 以内时直接注入。超出时 reviewer.go 将同一 Snapshot 的 diff 按行分为最多 16 KiB 的页，超长行在 UTF-8 字符边界拆分。仅当前 Master 审核 Turn 可调用 `task_diff(task_id, page)`，页码从 1 开始。自动审核和 task_wait 共用该路径。页正文仅保存在当前 audit 内存中，Duo 的事件日志只记录页码、大小和 Snapshot。重复取页不能替代漏读的页。PASS 要求全部页已返回、独立读源码及复测证据有效，并在提交结论与 Turn 结束时复核 Snapshot。返工后重新计数。

漂移触发 STALE，普通同范围交付最多只读复验一次。旧任务按归档审核或 post-commit 指纹更新查询视图，不写当前 journal。

delivery.go 仅解析 Master 原始人工请求。普通交付按观测编辑或有效报告确认归属，既有 dirty 文件须不变。首发绑定分支、完整 Snapshot 和逐文件清单，Master 必须独立逐项读取和复测。Worker 自报无法授权。

command/exec 保留 Sandbox 和用户 Hooks。commit --only 限定路径，reference-transaction 核实父节点、路径、字节和可执行位。首发及 GitHub Release 在写入前锁定公开身份，更新 ref 和 push 前复核原始 Commit 的 author、committer、固定消息及头部。release.go 检查目标、权限、同名对象及分支和 Tag 的 SHA。按清单复验 Notes、checksum、归档成员和许可，传私有副本给 gh。每步先记录 RUNNING，失败或结果不明不重试。

信任同 UID 进程和本地配置。无独立 worktree 或文件锁，远端检查与发布仍有并发窗口。
