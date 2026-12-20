# Changelog

## v2.3.3 · 2026-12-20

新增 `codex-duo status --all` 和 `codex-duo down --all`。可在任意目录查看当前用户所有项目的 Session，批量停止时只关闭托管 Session，手动启动的 Agent 继续运行。

普通目录和 Git 子目录均可启动。双方在任意 Turn 都能用 `agent_send` 对话，`@Worker` 可以只发消息。Master 可以在编辑后移交工作，同一 Turn 可派发多个不同任务并查询状态。Worker 等待验收时可接收新请求，执行和审核期间支持原生 `turn/steer`。

自动报告保留完整最终回答。普通审核没有正式结论时记为 `REPORTED`，不触发交付。严格审核仍要求明确结论。同一条交付授权只用于首个成功派发或入队的任务。通信协议升级到 24，需同步重启两端。

## v2.3.2 · 2026-12-20

默认沿用 Codex 权限和审批设置，保留显式 `--safe`。移除角色 Prompt 对普通功能的统一禁令、全局 Git Hooks 和默认 30 分钟超时。

普通派单保留 Worker 执行、Master 验收和返工，验证方式按任务选择。启动时加 `--strict-review`、显式复验已有工作或授权自动交付时，启用原有 Snapshot、独立测试和结构化审核。普通 PASS 不支持事后追加自动交付。

两端通信协议升级到 23。升级前请先结束在途任务，使用同一版本重启两端并新建 Thread。详见 [Release Notes](RELEASE_NOTES_v2.3.2.md) 和 [常用命令](README.md#常用命令)。

## v2.3.1 · 2026-12-20

修复 tracked Diff 或合并后的审核 Diff 超过 192 KiB 时任务失败的问题。Master 逐页读取大 Diff，漏页阻止 PASS。用 `review_existing=true` 可复验当前 worktree 中已有的 untracked 文件。升级后需新建 Master Thread 注册 `task_diff`。

单文件仍限 192 KiB。tracked patch 和合成新增文本各限 4 MiB。详见 [Release Notes](RELEASE_NOTES_v2.3.1.md)。

## v2.3.0 · 2026-12-20

Role Protocol v1 在新建和恢复 Thread 时绑定身份与职责。Master 默认将工程任务交给 Worker，独立审核后按授权交付。保留显式 `@Worker`，支持 `--no-auto-delegate`。

新增持久化等待队列、离线等待和手动 `--resume THREAD_ID`。审核 Turn 修改文件会阻止 PASS。派单后由事件唤醒审核，避免持续轮询。

升级时请先完成在途任务，再用新版重启两端并新建 Thread。见[安装和升级](README.md)、[验收报告](TEST_REPORT.md)和[英文说明](RELEASE_NOTES_v2.3.md)。

## v2.2.0 · 2026-12-20

新增自动报告、独立复测、三轮返工、持久化 ACK、排队恢复、通知去重、`--version` 和 `manifest`。

修复缺报告误取消、拒报警告遗漏、重试缺 exitCode 或旧 Snapshot 漂移仍显示 PASS。末行授权可跟在闭合代码块后，保留块外否定语义。首发及 GitHub Release 校验公开身份，提交说明移除任务标识。

首发与带资产发布须独立审核清单。协议 22 需重启两端。归档含 [MIT License](LICENSE) 与第三方声明。见[英文说明](RELEASE_NOTES_v2.2.md)。
