# Codex Duo v2.2.0

同一 Git worktree 内使用两个原生 Codex TUI。Worker 自动汇报，Master 独立验收。

## macOS ARM64 安装

需要已登录的 standalone Codex CLI 和 Git，托管模式另需 tmux。在空目录放入两个资产，核对[英文 Release Notes](RELEASE_NOTES_v2.2.md) 中的 SHA-256。Binary 采用 ad hoc 签名，未做 notarization。

```bash
shasum -a 256 -c SHA256SUMS
mkdir codex-duo-v2.2.0
tar -xzf codex-duo-v2.2.0-darwin-arm64.tar.gz -C codex-duo-v2.2.0
./codex-duo-v2.2.0/codex-duo --version
export PATH="$PWD/codex-duo-v2.2.0:$PATH"
```

源码构建需 Go 1.23+、cgo 和 Xcode Command Line Tools。运行 `go test -count=1 -v ./...` 和 `go build -trimpath -buildvcs=false -o dist/local/codex-duo .`。

## 启动与恢复

**默认 YOLO 关闭 Sandbox 和审批。** 在可信项目运行 `codex-duo doctor`，然后用 `codex-duo up --safe` 启用 workspace-write 和 on-request。默认名称 A、B，可加 `--master Lead --worker Dev`。手动模式在 Git 根目录的两个终端分别运行 `codex-duo master --name A --safe` 和 `codex-duo worker --name B --safe`。

在 A 输入 `@B 修复边界条件并运行 go test -count=1 -v ./...`。开头名称区分大小写，后接空格。用 agent_list 查看在线端，task_status 核实结果。一次限一个任务，FAIL 返回原 Worker Thread，最多返工三次。

| codex-duo 子命令 | 行为 |
| --- | --- |
| status | 查看 PID、Thread、Attempt、报告来源与交付结果。pending=0 表示无待确认事件 |
| detach / attach | 断开或恢复客户端，保留任务。重复 up 复用 Session |
| down | 终止托管 Session 和在途工作 |
| version / --version | 输出版本，完整入口见 --help |

iTerm2 显示两个原生 Tab，关闭可能删除 Window。标题适配依赖 it2、Python API 和 uv 缓存的 iterm2 2.33。done 表示 Turn 结束。嵌套 tmux 或非 TTY 时 up 只启动 Session。

手动模式可用原项目、名称和权限重启 Master 恢复审核。task_cancel 取消任务，`--timeout` 默认 30m。日志和收据须保密。升级或回滚先结束在途任务，再用同一 Binary 和相同权限重启两端。v2.1 内存任务无法迁移。

## Git 交付

默认只审核。用 Git 2.54 配置式 Hooks。人工请求末行独立写 `交付：commit` 或 `交付：commit push`，也可在原审核 Thread 对最新 PASS 单独授权普通交付。闭合代码块可在前，块内、缩进、引用、示例或否定冲突无效。已有 dirty 文件重叠时停止。commit 后加 `tag v1 local-release` 可归档源码。普通 release 生成说明，无资产。

首发清单和 GitHub Release 要求 Git 明确配置公开 handle 及匹配的 GitHub noreply，author 与 committer 须一致。清单绑定固定消息和身份摘要 `public_identity_sha256`，即 `name <email>` 无换行的 SHA-256。为空仅供检查，身份变更须重新生成、授权和审核。额外 Commit 头部（含签名）会阻止自动交付。

```bash
codex-duo manifest --initial --release v2.2.0 --repo OWNER/REPO
```

在根目录将输出保存到项目外私有文件。核对路径、mode 和 SHA-256，用 `shasum -a 256` 对含末尾换行的文件计算摘要。首发要求无 refs、空 index、完整源码只读复验。带资产发布需匹配的 github.com origin、gh 写权限、英文 Notes 和 `dist/v2.2.0/` 下的归档及 SHA256SUMS。确认后替换占位符，在新任务末尾写两行。

```text
首发发布清单：OWNER/REPO SHA256
交付：commit push tag v2.2.0 release
```

仅首发用 `manifest --initial`、`首发清单：SHA256` 和 `交付：commit`。常规带资产发布去掉 `--initial`，用 `发布清单：OWNER/REPO SHA256`。失败不自动重推。

[架构](ARCHITECTURE.md) · [验收](TEST_REPORT.md) · [变更](CHANGELOG.md) · [MIT](LICENSE) · [第三方声明](THIRD_PARTY_NOTICES.txt)
