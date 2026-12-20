# Codex Duo v2.2.0 验收报告

2026-12-20（UTC+8）。Go 回归和打包通过。双端及 GUI 来自开发期历史记录，本轮未重开 TUI 或发布。

## 当前源码实测

darwin/arm64，Go 1.27.4，cgo，Git 2.54.0。各命令独立执行，均 exit 0。

| 命令 | 结果 |
| --- | --- |
| `go test ./...` | PASS，36.973 s |
| `go test -race ./...` | PASS，104.045 s |
| `go vet ./...` | PASS |
| `go build ./...` | PASS，在项目外逐项校验 28 个源码、module 和 Schema 输入后执行，避免覆盖已有 Binary |
| `go test -count=1 -v ./...` | PASS，36.295 s。顶层 58 个，57 PASS、1 SKIP。子测试 41 个全过 |
| `DUO_LIVE_GUARD=1 go test -count=1 -v -run '^TestNativeWorkerGuard$' .` | PASS。独立 app-server 与临时 HOME，YOLO 和 safe 的未审核提交分别退出 1 和 128，均无 HEAD |
| `go mod verify` | PASS |

逐名比对 RUN、结果和源码。10 个父测试，leaf 88 PASS、1 SKIP。TestNativeWorkerGuard 原静默 return 改为 SKIP，单独探针不累加。nc 和 tmux 两项通过。

TestMain 仅 _verify-ref 分支提前返回。JournalCrashWindows/claimed 核对中断和通知后返回。CrashProcess 三个子进程预期退出 81。Go 仅选根包及 peer_darwin.go，过滤 peer_linux.go。testdata 的 TestAdult 和含 GOCACHE 条件 SKIP 的 TestReviewerPermissions 未运行。Linux 未验。

临时 git init 曾因继承 reference-transaction hook 退出 128。仅隔离 fixture 外部配置，保留被测 Hooks。pre-commit 篡改退出 128，pre-receive 拒绝退出 1。

## 十项验收

`uv run --no-project testdata/v2.2/check.py PRIVATE_CASE_DIRECTORY` 重验双端事件和收据。17 个任务、20 次审核，最终 11 PASS、3 INTERRUPTED、1 TIMEOUT、1 CANCELED、1 FAILED。186 个生命周期事件均有完整收据。Socket 发送与接收各 61，ACK 59。app-exit 和 crash 各缺最后一条 closed 的 Socket ACK，两例生命周期 ACK 均为 5/5。

| 项目 | 证据与边界 |
| --- | --- |
| 1. 自动收集 | v2.1 repro 中测试成功却 CANCELED，零审核。v2.2 rc 无 task_report，automatic 进入独立审核并 PASS，8/8 ACK。TestNoReportBusyAndDuplicate 通过 |
| 2. 拒报和证据不足 | RejectedReportFallback 覆盖拒报回退和警告，缺证阻止 PASS，无有效审核则 FAILED 并通知。RetriedTestEvidence 验证双方重试中断或无 exitCode 清除旧成功，重跑可恢复。实时拒报未验 |
| 3. 终态通知 | TerminalNotifications 覆盖 PASS、FAILED、CANCELED、TIMEOUT、INTERRUPTED、STALE 和重启去重。通知三次失败不伪造 ACK。历史 17 份收据，11 次 alert Turn，不能证明已读 |
| 4. 返工 | auto、final-auto、normal、detached 均为原 Worker Thread，两端测试 exit 1 → 0，独立 FAIL → PASS，各 16/16 ACK。前两例无 task_report。limit 四次 FAIL 后 FAILED，32/32 ACK |
| 5. 排队和恢复 | busy 等人工 Turn 结束，recover 换 Master 后复审离线结果，offline 双方中断。JournalCAS、JournalCrashWindows、CrashProcess 和 SocketRetryUsesSameID 验证持久化和重发 |
| 6. tmux | detached 在 RUNNING 时断开，后台已 PASS 且 pending=0。前后 Window、Pane、PID、Thread 及双端 start、thread.bound 一致。TestTmuxRefusesUnknownResources 通过 |
| 7. iTerm2 | detached 恢复后同 Window 两个原生 Tab 分别为 Master · A 和 Worker · B，均 done。v2.1 另见 working/idle、background/working、working/done。RegistryProjection 和 TargetNeverUsesFocus 验证状态及定位。应用重启和禁用 API 未验 |
| 8. Git 交付 | final-release 本地 bare 分支、Tag、Commit 一致，归档内容吻合，保留原暂存文件。reject 远端无 ref。早期 normal 虽 PASS，清理 AUTO_MERGE 时提交失败 128。新版隔离测试见下 |
| 9. Snapshot | drift 两个 Snapshot、17/17 ACK，STALE 后只复验一次、一个 Commit、零 push。PriorTaskSnapshot 核验普通和 post-commit 指纹。旧 PASS 漂移变 STALE，不改新任务、历史或收据 |
| 10. v2.1 回归 | `uv run --no-project testdata/check.py LOG_DIR` 复核 iterm、api、installed 三组消息、ACK、读文件、测试及 Snapshot。installed 恢复原 PID 与 Thread。连同 v2 四组和 v2.2 四组共 11 次历史比对均 exit 0 |

## 发布回归和归档

GrantScope 复现并修复 8 个误授权输入。闭合代码块及验收失败条件可在授权前，明确否定、引用和示例仍拒绝。PublicCommit 用临时身份验证配置漂移、环境覆盖和固定消息。commit-msg 注入任务 ID 退出 128，HEAD 未移动。

InitialManifest 验证完整读取和独立审核，默认保护原有 dirty 文件。拒绝 orphan 分支、非空 index、敏感路径和 symlink。新增文件、字节或 mode 漂移均 STALE。ReleaseControllerOffline 等核对 gh 参数、私有副本、摘要、目标、同名对象和错误 SHA，失败不重试。仅模拟远端，未真实上传。

本地 main 无 Commit、无 origin、index 为空，公开身份预检未通过。当前清单仅供复核，无法交付。40 个候选排除 3 个合成输出，新增 8 项共 45，含 9 个驱动。日志、数据库、registry、session、dist 和原始证据不入 Git。私有清单保留路径、mode 和 SHA-256。

归档只含 Binary、[MIT LICENSE](LICENSE) 和 THIRD_PARTY_NOTICES.txt。trimpath、gzip、SHA256SUMS、解压逐字节比对、Mach-O arm64、路径扫描、ad hoc 签名、版本与帮助检查通过。未做 Apple notarization。

| 文件 | 字节 | SHA-256 |
| --- | ---: | --- |
| codex-duo-v2.2.0-darwin-arm64.tar.gz | 3084230 | `81eb2d4d5da5823de6c733707d7cf665f14d2b5ebdfb3e9420be3a7754b17a74` |
| codex-duo | 7354770 | `2ff24729fe415b571f1150adc237783c5e75e37ca2f1da37afa92f781ceab6b1` |
