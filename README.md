# Codex Duo v2.3.1

在同一个 Git worktree 中，用两个独立的原生 Codex TUI 完成开发和审核。你只需向 Master 描述需求。Master 负责规划和独立验收，Worker 负责实现、测试和返工。**v2.3 默认启用自动派单，无需输入 `@Worker`。**

[下载 macOS Apple Silicon 版本](https://github.com/kaka-milan-22/codex-duo/releases/download/v2.3.1/codex-duo-v2.3.1-darwin-arm64.tar.gz) · [校验文件](https://github.com/kaka-milan-22/codex-duo/releases/download/v2.3.1/SHA256SUMS) · [Release Notes](RELEASE_NOTES_v2.3.1.md) · [验收报告](TEST_REPORT.md)

## 安装

需要已登录的 standalone Codex CLI 和 Git。一键启动还需要 tmux。手动双终端模式可以不安装 tmux。以下命令将 Binary 安装到独立版本目录，只调整当前 Shell 的 PATH，保留旧版入口。

```bash
(
  base=https://github.com/kaka-milan-22/codex-duo/releases/download/v2.3.1
  archive=codex-duo-v2.3.1-darwin-arm64.tar.gz
  dest="$HOME/.local/share/codex-duo/v2.3.1"
  tmp=$(mktemp -d) &&
  cd "$tmp" &&
  curl -fLO "$base/$archive" &&
  curl -fLO "$base/SHA256SUMS" &&
  shasum -a 256 -c SHA256SUMS &&
  mkdir -p "$dest" &&
  tar -xzf "$archive" -C "$dest"
) &&
export PATH="$HOME/.local/share/codex-duo/v2.3.1:$PATH" &&
codex-duo --version &&
codex-duo doctor
```

归档 SHA-256 为 `f4aa12f5d1665dc88331de0a9e162e0862da136a78ceb923a457577005f7ae03`。Binary 使用 ad hoc 签名，未经 Apple 公证。要在新 Shell 中使用此版本，可将上面的 `export PATH=…` 单独写入自己的 Shell 配置。

<details>
<summary>从源码构建</summary>

macOS ARM64 需要 Go 1.23+、cgo 和 Xcode Command Line Tools。在源码根目录执行以下命令。

```bash
go build -trimpath -buildvcs=false -o dist/local/codex-duo .
export PATH="$PWD/dist/local:$PATH"
codex-duo --version
```

</details>

## 快速开始

在目标 Git 项目根目录启动。**默认 YOLO 会关闭 Codex Sandbox 和审批**，首次使用建议加 `--safe`。两个 Agent 会同时启用 workspace-write 和 on-request。

```bash
codex-duo up --master Kaka --worker Dev --safe
```

在 Kaka 的输入框直接描述需求。

| 输入示例 | 处理方式 |
| --- | --- |
| 实现一个并发安全的计数器，补充单元测试。 | Kaka 定义验收条件并派给 Dev。Dev 实现和测试后，Kaka 独立读代码并复测 |
| Go 中 Mutex 和 RWMutex 有什么区别？ | Kaka 直接回答 |
| `@Dev 修复边界条件` | 显式指定 Dev，名称区分大小写，后接空格 |
| 查看当前任务进度 | Kaka 查询已有任务状态 |

派单后可继续与 Kaka 对话。即使 Dev 没调用 `task_report`，Runtime 也会收集执行证据并通知 Kaka。审核失败会将阻塞项发回原 Worker Thread，最多返工三次。只有 Master 能提交最终 PASS。需要 Master 亲自实现时，请说明接管范围。

用 `codex-duo up --no-auto-delegate` 启动仅显式派单的 Session。手动模式给 `master` 同名参数即可。选项在启动时确定，已有 Session 需在所有任务和交付结束后重启才能改变。`--safe` 与这些选项可组合。

## 启动与恢复

**从 v2.2 升级**　安装新 Binary 会保留正在运行的进程。`attach` 只恢复原进程。用 `codex-duo status` 确认任务和交付已结束、队列为空、`pending=0` 后，在原项目执行 `codex-duo down`，再以原名称和权限运行 `codex-duo up`。手动启动的两端应自行退出后使用相同版本重开。v2.2 的 Thread 没有新版角色记录，请新建 Thread。

默认名称为 A、B。手动模式在 Git 根目录的两个终端分别运行 `codex-duo master --name A --safe` 和 `codex-duo worker --name B --safe`。

每个项目同一时间只执行一项。Worker 忙碌时新任务排队，离线时已接收的请求等待原名 Worker 回来。首次手动启动、尚无已知 Worker 时，未指定名称的任务可排给同项目同权限的首个 Worker。请只在可信 worktree 使用。未知 @名称会报错。可让 Master 通过 `task_cancel` 取消指定 Task ID。已开始的任务发生异常时请核实已有副作用，程序不会自动重跑。

手动模式可用 `codex-duo master --name Kaka --safe --resume THREAD_ID` 或 `codex-duo worker --name Dev --safe --resume THREAD_ID`。从 `status` 取各自的 ID。仅接受本版已登记且项目、名称、角色和权限匹配的 Thread。`/resume` 同样核对，外部 Thread 和 fork 不绑定协作。恢复依赖本机保留的 Codex 历史及私有临时目录。

| codex-duo 子命令 | 行为 |
| --- | --- |
| status | 查看 PID、Thread、Attempt、报告来源与交付结果。pending=0 表示无待确认事件 |
| detach / attach | 断开或恢复客户端，保留任务。重复 up 复用 Session |
| down | 终止托管 Session 和在途工作 |
| version / --version | 输出版本，完整入口见 --help |

iTerm2 显示两个原生 Tab，关闭可能删除 Window。标题适配依赖 it2、Python API 和 uv 缓存的 iterm2 2.33。done 表示 Turn 结束。嵌套 tmux 或非 TTY 时 up 只启动 Session。

`--timeout` 默认 30m。日志和收据须保密。

## 大 Diff 复验

超过 192 KiB 的 Diff 由 Master 通过 `task_diff` 分页读取。全部页返回并通过独立验收后才能 PASS。单文件仍限 192 KiB，tracked patch 与合成新增文本各限 4 MiB。旧版 Thread 没有新工具，升级后请新建 Master Thread。

若旧任务因 `diff too large` 失败，先等在途任务结束，核对最新 worktree，再向 Master 发送以下请求，补上原验收条件和测试命令。

> 只读复验现有实现。派单时设置 `review_existing=true`，包括已存在的 untracked 文件。核对完整 Diff、源码和测试，独立复测。禁止重复开发、提交或发布。

新任务审核当前 Snapshot，保留旧任务的失败记录。该选项不改变既有文件的交付归属。

## Git 交付

默认只审核。自动派单和显式派单共用 Git 2.54 配置式 Hooks。无需 @，例如

```text
修复并发写入问题，补充测试并回归。
交付：commit push
```

人工请求末行独立写 `交付：commit` 或 `交付：commit push`，也可在原审核 Thread 对最新 PASS 单独授权普通交付。闭合代码块可在前，块内、缩进、引用、示例或否定冲突无效。已有 dirty 文件重叠时停止。commit 后加 `tag v1 local-release` 可归档源码。普通 release 生成说明，无资产。

首发清单和 GitHub Release 要求 Git 明确配置公开 handle 及匹配的 GitHub noreply，author 与 committer 须一致。清单绑定固定消息和身份摘要 `public_identity_sha256`，即 `name <email>` 无换行的 SHA-256。为空仅供检查，身份变更须重新生成、授权和审核。额外 Commit 头部（含签名）会阻止自动交付。

```bash
codex-duo manifest --initial --release v2.3.1 --repo OWNER/REPO
```

在根目录将输出保存到项目外私有文件。核对路径、mode 和 SHA-256，用 `shasum -a 256` 对含末尾换行的文件计算摘要。首发要求无 refs、空 index、完整源码只读复验。带资产发布需匹配的 github.com origin、gh 写权限、`RELEASE_NOTES_v2.3.1.md` 和 `dist/v2.3.1/` 下的归档及 SHA256SUMS。确认后替换占位符，在新任务末尾写两行。

```text
首发发布清单：OWNER/REPO SHA256
交付：commit push tag v2.3.1 release
```

仅首发用 `manifest --initial`、`首发清单：SHA256` 和 `交付：commit`。常规带资产发布去掉 `--initial`，用 `发布清单：OWNER/REPO SHA256`。失败不自动重推。

[架构](ARCHITECTURE.md) · [验收](TEST_REPORT.md) · [变更](CHANGELOG.md) · [MIT](LICENSE) · [第三方声明](THIRD_PARTY_NOTICES.txt)
