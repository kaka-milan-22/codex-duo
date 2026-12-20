# Codex Duo v2.3.2

在同一个 Git worktree 中，用两个独立的原生 Codex TUI 完成开发和审核。你只需向 Master 描述需求。Master 负责规划和独立验收，Worker 负责实现、测试和返工。**v2.3 默认启用自动派单，无需输入 `@Worker`。**

**v2.3.2** 默认沿用 Codex 权限和审批设置。普通任务由 Master 自主选择验证方式，需要严格审核时加 `--strict-review`。升级后请用同一版本重启两端，并创建新 Thread。

[下载 macOS Apple Silicon v2.3.2](https://github.com/kaka-milan-22/codex-duo/releases/download/v2.3.2/codex-duo-v2.3.2-darwin-arm64.tar.gz) · [校验文件](https://github.com/kaka-milan-22/codex-duo/releases/download/v2.3.2/SHA256SUMS) · [Release Notes](RELEASE_NOTES_v2.3.2.md) · [验收报告](TEST_REPORT.md)

## 常用命令

在目标 Git worktree 里执行。两个 Codex TUI 都打开时，可以另开一个终端进入同一项目管理 Session。

| 操作 | 命令 | 效果 |
| --- | --- | --- |
| 启动 | `codex-duo up` | 默认 Master 为 A、Worker 为 B。重复执行会复用现有 Session |
| 指定角色名称 | `codex-duo up --master Kaka --worker Dev` | 向 Kaka 描述需求，由 Dev 执行 |
| 查看状态 | `codex-duo status` | 查看连接状态、PID、Thread、队列、最近任务和交付结果 |
| 暂时离开 | `codex-duo detach` | 断开界面，两个 Agent 继续在后台运行 |
| 重新连接 | `codex-duo attach` | 在 tmux 外的终端恢复原界面。换终端前先 detach |
| 停止 | `codex-duo down` | 关闭当前项目的托管 Session 和两个 Agent，**会中断正在执行的任务** |
| 检查环境 | `codex-duo doctor` | 检查 Codex CLI、Git、tmux 和 iTerm2 集成 |
| 查看版本和帮助 | `codex-duo --version`、`codex-duo --help`、`codex-duo up --help` | 查看版本、命令入口和启动参数 |

启动选项可以组合使用。`--safe` 固定两端权限，`--strict-review` 启用严格审核，`--no-auto-delegate` 只在显式指定 `@Worker` 时派单。更改已有 Session 的启动选项时，先确认任务和交付已结束、队列为空，再执行 `down` 和带新选项的 `up`。

### 怎么确认已经停止

执行 `codex-duo down` 后再运行 `codex-duo status`。看到 `Managed Duo OFFLINE` 就表示托管 Session 已停止。`UI · detached` 表示界面已断开，后台仍在运行。

离线时仍会显示最近一次任务记录。`RUNNING → INTERRUPTED` 表示该次执行曾被中断，Duo 不会自动重跑。`pending=0` 表示没有待确认事件，排队任务另看 `Queued` 行。

### 为什么 tmux ls 看不到 Duo

每个 worktree 有独立的 tmux Socket。`tmux ls` 和 `tmux -CC ls` 默认查询另一个 Socket，即使显示 `no server running`，Duo 也可能仍在运行。日常用 `codex-duo status` 查看，用 `codex-duo attach` 连接。

需要直接查询 tmux 时，从 `status` 输出的 `/tmp/codex-duo-v2-…/run-…` 路径中取上级目录，将末尾的 `run-…` 换成 `tmux.sock`，再用 `tmux -S <Socket 路径> list-sessions`。

## 安装

需要已登录的 standalone Codex CLI 和 Git。一键启动还需要 tmux。手动双终端模式可以不安装 tmux。以下命令将 Binary 安装到独立版本目录，只调整当前 Shell 的 PATH，保留旧版入口。

```bash
(
  base=https://github.com/kaka-milan-22/codex-duo/releases/download/v2.3.2
  archive=codex-duo-v2.3.2-darwin-arm64.tar.gz
  dest="$HOME/.local/share/codex-duo/v2.3.2"
  tmp=$(mktemp -d) &&
  cd "$tmp" &&
  curl -fLO "$base/$archive" &&
  curl -fLO "$base/SHA256SUMS" &&
  shasum -a 256 -c SHA256SUMS &&
  mkdir -p "$dest" &&
  tar -xzf "$archive" -C "$dest"
) &&
export PATH="$HOME/.local/share/codex-duo/v2.3.2:$PATH" &&
codex-duo --version &&
codex-duo doctor
```

归档 SHA-256 为 `9e4b207b9edc0dfb66fbcbc4f00e60f0bee76f54b938f6952956694ba9eeb1ee`。Binary 使用 ad hoc 签名，未经 Apple 公证。要在新 Shell 中使用此版本，可将上面的 `export PATH=…` 单独写入自己的 Shell 配置。

### 从源码构建

macOS ARM64 需要 Go 1.23+、cgo 和 Xcode Command Line Tools。在源码根目录执行以下命令。

```bash
go build -trimpath -buildvcs=false -o dist/local/codex-duo .
export PATH="$PWD/dist/local:$PATH"
codex-duo --version
```

## 快速开始

在目标 Git 项目根目录启动。默认 NATIVE 模式沿用 Codex 的权限、Sandbox 和审批设置，允许在 TUI 中调整。需要固定两端为 workspace-write 和 on-request 时加 `--safe`。

```bash
codex-duo up --master Kaka --worker Dev
```

在 Kaka 的输入框直接描述需求。

| 输入示例 | 处理方式 |
| --- | --- |
| 实现一个并发安全的计数器，补充单元测试。 | Kaka 定义验收条件并派给 Dev。Dev 实现和测试后，Kaka 独立读代码并复测 |
| Go 中 Mutex 和 RWMutex 有什么区别？ | Kaka 直接回答 |
| `@Dev 修复边界条件` | 显式指定 Dev，名称区分大小写，后接空格 |
| 查看当前任务进度 | Kaka 查询已有任务状态 |

派单后可继续与 Kaka 对话。即使 Dev 没调用 `task_report`，Runtime 也会收集执行结果并通知 Kaka。只有 Master 能提交最终 PASS。需要 Master 亲自实现时，请说明接管范围。

| 审核方式 | 触发条件 | 验收行为 |
| --- | --- | --- |
| 普通审核 | 默认 | Master 自主选择验证方式。无需 Snapshot、固定测试命令或逐项 findings。FAIL 退回原 Worker，无固定返工次数。遇到需人工介入的问题，可用 BLOCKED 结束 |
| 严格审核 | `codex-duo up --strict-review`，或手动给 `master` 加同名参数 | 按 Snapshot 独立读源码、复测并提交结构化结论，最多返工三次 |
| 单次严格审核 | 派单时显式复验 `review_existing=true` 或在任务中授权自动交付 | 仅当前任务使用严格审核。只有带交付授权的任务才触发自动交付 |

普通 PASS 只记录本次验收结论，后续修改 worktree 不会使它变为 STALE。Duo 不给普通命令注入 Git Hooks，手动 Git 操作、部署和其他工具仍遵守用户授权、项目指令和 Codex 权限。

仅显式派单时使用 `codex-duo up --no-auto-delegate`。手动模式给 `master` 同名参数即可。

## 启动与恢复

**升级到 v2.3.2**　两端通信协议升级到 23，不能和旧版配对。先用 `codex-duo status` 确认任务和交付已结束、队列为空且 `pending=0`，再在原项目执行 `codex-duo down`。确认 `codex-duo --version` 为 v2.3.2 后，按原名称执行 `codex-duo up`。手动模式请重启两端并创建新 Thread，以注册新版工具。`attach` 只会连接已有进程。

默认名称为 A、B。手动模式在 Git 根目录的两个终端分别运行 `codex-duo master --name A --safe` 和 `codex-duo worker --name B --safe`。

每个项目同一时间只执行一项。Worker 忙碌时新任务排队，离线时已接收的请求等待原名 Worker 回来。首次手动启动、尚无已知 Worker 时，未指定名称的任务可排给同项目同权限的首个 Worker。请只在可信 worktree 使用。未知 @名称会报错。可让 Master 通过 `task_cancel` 取消指定 Task ID。已开始的任务发生异常时请核实已有副作用，程序不会自动重跑。

手动模式可用 `codex-duo master --name Kaka --safe --resume THREAD_ID` 或 `codex-duo worker --name Dev --safe --resume THREAD_ID`。从 `status` 取各自的 ID。仅接受本版已登记且项目、名称、角色和权限匹配的 Thread。`/resume` 同样核对，外部 Thread 和 fork 不绑定协作。恢复依赖本机保留的 Codex 历史及私有临时目录。

iTerm2 显示两个原生 Tab，关闭可能删除 Window。标题适配依赖 it2、Python API 和 uv 缓存的 iterm2 2.33。done 表示 Turn 结束。嵌套 tmux 或非 TTY 时 up 只启动 Session。

默认不为 Turn、任务或等待审批设置超时。手动模式可为两端指定 `--timeout 30m`。消息 ACK、`task_wait` 和自动交付命令仍有各自的超时。日志和收据须保密。

## 严格审核与大 Diff 复验

超过 192 KiB 的 Diff 由 Master 通过 `task_diff` 分页读取。全部页返回并通过独立验收后才能 PASS。单文件仍限 192 KiB，tracked patch 与合成新增文本各限 4 MiB。旧版 Thread 没有新工具，升级后请新建 Master Thread。

若旧任务因 `diff too large` 失败，先等在途任务结束，核对最新 worktree，再向 Master 发送以下请求，补上原验收条件和测试命令。

> 只读复验现有实现。派单时设置 `review_existing=true`，包括已存在的 untracked 文件。核对完整 Diff、源码和测试，独立复测。禁止重复开发、提交或发布。

新任务审核当前 Snapshot，保留旧任务的失败记录。该选项不改变既有文件的交付归属。

## Git 交付

只有明确授权的自动交付才使用 Duo 的交付控制器。自动 commit 通过 Git 2.54 配置式 Hook 校验提交内容，保留用户已有 Hooks。任务可以直接这样写

```text
修复并发写入问题，补充测试并回归。
交付：commit push
```

人工请求末行独立写 `交付：commit` 或 `交付：commit push`。也可在原审核 Thread 对最近一次严格审核的 PASS 追加交付授权，前提是它仍是最新任务。普通 PASS 没有可交付的 Snapshot，无法事后追加自动交付。闭合代码块可在前，块内、缩进、引用、示例或否定冲突无效。已有 dirty 文件重叠时停止。commit 后加 `tag v1 local-release` 可归档源码。普通 release 生成说明，无资产。

首发清单和 GitHub Release 要求 Git 明确配置公开 handle 及匹配的 GitHub noreply，author 与 committer 须一致。清单绑定固定消息和身份摘要 `public_identity_sha256`，即 `name <email>` 无换行的 SHA-256。为空仅供检查，身份变更须重新生成、授权和审核。额外 Commit 头部（含签名）会阻止自动交付。

```bash
codex-duo manifest --initial --release v2.3.2 --repo OWNER/REPO
```

在根目录将输出保存到项目外私有文件。核对路径、mode 和 SHA-256，用 `shasum -a 256` 对含末尾换行的文件计算摘要。首发要求无 refs、空 index、完整源码只读复验。带资产发布需匹配的 github.com origin、gh 写权限、`RELEASE_NOTES_v2.3.2.md` 和 `dist/v2.3.2/` 下的归档及 SHA256SUMS。确认后替换占位符，在新任务末尾写两行。

```text
首发发布清单：OWNER/REPO SHA256
交付：commit push tag v2.3.2 release
```

仅首发用 `manifest --initial`、`首发清单：SHA256` 和 `交付：commit`。常规带资产发布去掉 `--initial`，用 `发布清单：OWNER/REPO SHA256`。失败不自动重推。

[架构](ARCHITECTURE.md) · [验收](TEST_REPORT.md) · [变更](CHANGELOG.md) · [MIT](LICENSE) · [第三方声明](THIRD_PARTY_NOTICES.txt)
