# Codex Duo 验收报告

## v2.3.3 · 跨项目 Session 管理

2026-12-20（UTC+8），darwin/arm64，Go 1.27.4，Codex CLI 0.179.0，tmux 3.8。以下测试在从 Git index 导出的源码上运行。

| 验证 | 结果 |
| --- | --- |
| `DUO_LIVE_GIT=1 go test -count=1 -v ./...` | 顶层 86 PASS，0 FAIL，0 SKIP |
| `DUO_LIVE_GIT=1 GORACE=atexit_sleep_ms=0 go test -race -count=1 -v ./...` | 顶层 86 PASS，0 FAIL，0 SKIP |
| `go vet ./...`、`go mod verify`、`gofmt -l *.go` | 通过，格式检查无输出 |
| `bash testdata/managed.sh` | 真实 Codex 和 tmux 验证双端启动、Session 复用、同名项目隔离、普通目录启动、按项目停止和失败清理 |
| macOS Apple Silicon 发布包 | 工作区和导出源码构建的 Binary 逐字节一致。校验归档内容、SHA256SUMS、ad hoc 签名、版本、`doctor` 和 Release Manifest。详见 [Release Notes](RELEASE_NOTES_v2.3.3.md) |

跨项目测试使用独立的 tmux Socket 和占位进程。覆盖同名目录、无在线 Session、重复停止、手动 Agent 保留、项目锁冲突、Session 替换、Pane PID 不匹配和 Manifest 异常。单个项目验证失败时，其他有效项目仍能正常停止。

本次未使用真实模型执行端到端任务对话。下方记录对应历史版本。

## v2.3.2 · 按需严格审核

2026-12-20（UTC+8），darwin/arm64，Go 1.27.4，Codex CLI 0.179.0。

| 验证 | 结果 |
| --- | --- |
| `DUO_LIVE_GIT=1 go test -count=1 -v ./...` | 顶层 78 PASS，0 FAIL，0 SKIP |
| `DUO_LIVE_GIT=1 GORACE=atexit_sleep_ms=0 go test -race -count=1 -v ./...` | 顶层 78 PASS，0 FAIL，0 SKIP。覆盖普通验收、显式严格审核、自动交付、排队恢复、原生权限透传和无定时器时的取消 |
| `go vet ./...`、`go mod verify`、`gofmt -l *.go` | 通过，格式检查无输出 |
| `bash testdata/managed.sh` | 真实 tmux 和 Codex TUI 完成双端启动、复用、模式冲突、重启和失败清理验证 |
| macOS Apple Silicon 发布包 | 解压后核对 Binary、LICENSE 和第三方声明。ad hoc 签名、SHA256SUMS、Release Manifest、`--version` 和 `doctor` 均通过。详见 [Release Notes](RELEASE_NOTES_v2.3.2.md) |

原生 Git 测试使用临时 HOME、CODEX_HOME 和本地 bare repo。两种启动方式下均无全局 Duo Git Hooks。允许写入的原生配置下成功执行 commit、branch、tag 和本地 push。普通任务覆盖超限二进制文件、中文与空格路径、symlink、HEAD 变更和超过三次返工。普通 PASS 无法追加自动交付。严格路径继续覆盖证据缺失、Diff 漏页、Snapshot 漂移、提交篡改和失败后禁止重复推送。

任务对话通过本地测试驱动模拟。回归测试未运行真实模型端到端任务，Git push 使用本地 bare repo，GitHub Release 流程使用离线响应。以下结果仅对应历史版本。

## v2.3.1

2026-12-20（UTC+8），darwin/arm64，Go 1.27.4。回归覆盖大 Diff 的采集、分发、独立复验和交付边界。归档与 Binary 的 SHA-256 见 [Release Notes](RELEASE_NOTES_v2.3.1.md)。

| 验证 | 结果 |
| --- | --- |
| `DUO_LIVE_GUARD=1 go test -count=1 -v ./...` | 从 Git index 导出源码后运行，顶层 71 PASS，0 FAIL，0 SKIP |
| `DUO_LIVE_GUARD=1 go test -race -count=1 -v ./...` | 顶层 71 PASS，0 FAIL，0 SKIP |
| `go vet ./...`、`go mod verify`、`gofmt -l *.go` | 通过，格式检查无输出 |
| macOS Apple Silicon 打包 | 工作目录与导出源码独立构建的 Binary 逐字节一致。通过 ad hoc 签名校验、SHA256SUMS 和 Release Manifest 校验 |

新增五项测试覆盖纯 tracked 大 Diff、已有改动与 untracked 新文件混合、192 KiB 边界、UTF-8 长行、4 MiB 上限和 `review_existing`。通过本地测试驱动模拟 Master 与 Worker，验证逐页重组、重复取页、漏页拒绝 PASS、错误任务和角色、task_wait 路径以及审核后 Snapshot 漂移。Native Worker Guard 在两种权限下均拒绝未审核的 commit。

本次未在发布 Binary 上重跑 v2.3.0 的完整双 TUI 场景，未验证 Linux。以下为历史版本记录。

---

# Codex Duo v2.3.0 验收报告

2026-12-20（UTC+8），darwin/arm64，Go 1.27.4，Codex CLI 0.179.0，Git 2.54.0，tmux 3.8。**GO**，范围为已测的本地 1 Master + 1 Worker 协作、手动恢复、tmux 和隔离 Git 交付。发布包及校验值见 [Release Notes](RELEASE_NOTES_v2.3.md)。

## 真实协作

所有任务都使用全新的临时 Git 仓库和真实原生 TUI、app-server、Dynamic Tools。`testdata/v2.3/first/` 为开发期第一轮，8 个任务全部通过，80/80 Lifecycle ACK。`final/` 为安装用 Binary，9 个独立仓库共 10 个任务，9 个自动派单和 1 个显式派单全部通过。12 次独立审核，2 次 FAIL 后返工，10 份 automatic 和 2 份 task_report，96/96 Lifecycle ACK。两轮共 18 个任务、4 次实际返工、176/176 ACK。收据表示程序已接收事件，不能证明用户已读。

下表中的目录均相对 `testdata/v2.3/final/`，原始 JSONL、收据、测试截图文本和合成文件只在本地保留。`verified.txt` 汇总两轮结果。完整 Task ID、Attempt、Thread、Turn、PID、Snapshot 和投递时间见每组 `Kaka.jsonl`、`Dev.jsonl`、`receipts.json`。原始输入是否包含前导 @ 见 `request.routing`，实际模式见 `task.assigned`。不采集完整用户输入到角色日志。

| 项目 | 实际结果和证据 |
| --- | --- |
| T01、T05 自定义角色 | PASS。`roles` 两次独立问答确认 Kaka / Dev 的职责、Agent ID、Project ID 和同伴，见 master-role.txt、worker-role.txt。两个原生 TUI 各自有独立 PID 与 Thread |
| T02 无 @ 开发 | PASS。`counter` 收到「实现一个并发安全的计数器，补充单元测试。」。Kaka 调用 agent_list 和 task_assign，Dev 写 counter.go、counter_test.go。双方的 `go test -race -count=1 ./...` 均退出 0。Master 没有 file.change |
| T03 简单问答 | PASS。`roles/question.txt` 中 Kaka 直接解释 Mutex 与 RWMutex，恢复前的原始日志 Kaka1.jsonl 没有派单 |
| T04 显式派单 | PASS。`explicit` 禁用自动派单后，Kaka 直接写 NOTES.md。接着 `@Dev` 显式任务由 Dev 修改 gate.sh，Kaka 审核 |
| T06、T07 自动返工和独立性 | PASS。`repair` 和 `delivery` 都以无 @ 的两阶段实验开始。按测试要求先保留 `-gt 18` 边界缺陷，Worker 和 Master 各自运行真实 `sh acceptance.sh`，均退出 1。Master 读取文件并提交阻塞项，原 Dev Thread 修改为 `-ge 18`，两个测试退出 0。两次审核绑定不同 Snapshot，没有模拟 verdict。这是受控缺陷，不是随机缺陷检出率测试 |
| T08 无报告 | PASS。`repair`、`managed`、`busy`、`delivery` 用 V2.2 shim 仅从 Worker 的 thread/start 移除 task_report。零次调用，报告及审核自动生成。对照组 `counter`、`roles` 正常提交补充报告 |
| T09 无轮询 | PASS。`counter` 的派单 Turn 在 14:23:49 结束，直到 14:25:58 由事件启动 Review，期间没有 agent_list、task_status 或等待 Turn |
| T10 Master 忙碌 | PASS。`busy` 用另一个人工计时诊断占用 Master。14:28:00 收到 action.queued，原 Turn 结束后 14:28:31 自动审核。计时命令只用于模拟并发的人工工作，不判断完成状态 |
| T11 离线和排队 | PASS。`offline` 先单启 Master，request.queued 后才启动 Dev，实际执行一次。`queue` 第二项文档请求在第一项执行时入队。first.json 对应首次验收，确认后第二项才开始。未领取时进程重绑和崩溃窗口另有 Go 测试 |
| T12 Thread 恢复 | PASS。`roles` 终止两个隔离进程后使用各自 `--resume`，新 PID、原 Thread、角色诊断正确，并成功完成新的无 @ 任务。外部路径、错误名称、角色或模式由 Go 测试拒绝 |
| T13 Detach / Attach | PASS。`managed`、`delivery` 在 RUNNING 时真实 detach，后台通知及审核继续，恢复后 PID、Thread 不变，对比 attached.txt、detached.txt、restored.txt |
| T14 Git 授权 | PASS。`delivery` 在末行附加 `交付：commit push`，只有 Master 的 PASS 后出现 stage、commit 和 push。临时 bare 的 refs/heads/main 与交付 Commit `3ebb0795335c4b59e79b681477d8957f4bf20a0f` 完全一致 |
| T15 权限边界 | PASS。`--safe` 的 thread.bound 为 workspaceWrite / on-request，默认 dangerFullAccess / never。Native guard 使用隔离 app-server，两种模式下 Worker 提交退出 128 和 1，HEAD 均不存在。Worker 不能调用 task_review 由 Go 测试验证。`options.log` 确认托管开关及冲突拒绝 |

安装后另在隔离项目用 `Lead` 和 `Dev` 两个手动 Session 实测双向 agent_send，各一收一发、各一条 ACK，未产生任务，见 `messages/`。`post-install.txt` 是 PATH 入口的托管双端启动、复用和关闭。只清理测试专属 Session。

## 构建与回归

Baseline 来自 `77dbe5f` 的项目外归档。普通测试 37.867 s，Race 103.530 s，Vet、Build 均成功。当前源码的检查如下。

| 命令 | 结果 |
| --- | --- |
| `go test ./...` | PASS，42.550 s |
| `go test -race ./...` | PASS，106.674 s |
| `go vet ./...`、`go mod verify` | PASS |
| `go build ./...` | PASS。为保护 PATH 所指旧 Binary，逐项核对 31 个构建与测试输入后在独立目录执行 |
| `go test -count=1 -v ./...` | 顶层 65 PASS，0 FAIL，1 SKIP，子测试 45 PASS |
| `DUO_LIVE_GUARD=1 go test -count=1 -v -run '^TestNativeWorkerGuard$' .` | 唯一默认 SKIP 单独通过 |
| `bash testdata/managed.sh` | 自定义名称、两个同名目录隔离、重复 up、权限、重启、局部启动失败清理均通过 |

V2.2 旧版测试保留。新增测试覆盖 Role 配置、权限和恢复、重复与离线请求、入队取消、领取前后崩溃、手动 Turn 隔离、审核者写入拒绝、协议不匹配。发布回归中同名 Release 的 fixture 跟随当前版本。`history` 复核 V2 loop、V2.1 iterm / api / installed 和 V2.2 原 17 个任务，保留历史预期的异常和失败。

## 复验与边界

从源码根目录运行以下命令。`live.py` 会启动一对真实 CLI 并消耗 Codex 配额。`delivery` 使用 YOLO 和一次隔离的本地 Git push，`counter`、`offline` 也使用 YOLO。其他用例使用 `--safe`。仅在可信环境运行。

```bash
uv run --offline --no-project --with pyte testdata/v2.3/live.py "$(command -v codex-duo)" repair
uv run --offline --no-project testdata/v2.3/check.py repair "替换为第一行输出目录"
```

将第二条命令的最后一个参数换成第一行输出的目录。可选 case 为 roles、counter、repair、delivery、managed、busy、offline、queue、explicit。`pyte` 只为真实测试 PTY 保存诊断文本，程序和校验器不按终端文本决定任务完成。验收依赖真实模型行为，测试指令相同也可能产生不同计划。

**NOT VERIFIED**　iTerm2 3.7.10 未运行。Doctor 验证 it2、标题辅助模块和 Hooks 配置，未实测本版 GUI、状态点、完整应用重启或 GUI API 故障。Linux、由本版 Duo 自动向 GitHub 发布 Release、升级前 Thread 跨版本恢复未验证。V2.2 发布后的本地旧审核因开发改动显示 STALE，符合预期。

**安装与回滚**　`~/.local/bin/codex-duo` 仍指向项目根目录的 Binary。使用 `go build -trimpath -buildvcs=false -ldflags="-s -w -buildid="`，两次构建逐字节一致，Mach-O arm64 和 ad hoc 签名通过。SHA-256 为 `4dd3e29fb400c3745362893c8571a67d1088a6658625d6ba79960a5441577302`。安装前备份校验 V2.2。切换前后原 Session 两个 PID、Thread 均不变。待任务结束并由使用者关闭旧 Session 后，可在项目根目录回滚。

```bash
backup="$HOME/.local/share/codex-duo/backups/v2.2.0-2ff24729fe41"
(cd "$backup" && shasum -a 256 -c SHA256SUMS) &&
  install -m 0755 "$backup/codex-duo" dist/duo-rollback &&
  mv dist/duo-rollback ./codex-duo &&
  codex-duo --version
```

---

# Codex Duo v2.2.0 验收报告

2026-12-20（UTC+8）。Go 回归和打包通过。双端及 GUI 来自开发期历史记录，本轮未重开 TUI 或发布。

## V2.2 历史源码实测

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
