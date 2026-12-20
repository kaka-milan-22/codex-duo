# Codex Duo v2.3.0

## Automatic delegation

Describe an engineering task in the Master TUI. The Master sets acceptance criteria and delegates to the Worker without requiring an @mention. The Worker implements and tests. The Master reads the changes, runs independent checks and can return blocking findings to the same Worker Thread for up to three rounds of rework.

Role Protocol v1 binds each Agent to its project, name, role and permission mode. The Runtime queues work when the Worker is busy or offline and wakes the Master for review when results arrive. A Worker report remains optional. Use `--no-auto-delegate` to require an explicit `@Worker` for assignment.

## Install on macOS Apple Silicon

Download the archive and SHA256SUMS into an empty directory. Compare the archive hash below, then run these commands.

```bash
shasum -a 256 -c SHA256SUMS &&
mkdir codex-duo-v2.3.0 &&
tar -xzf codex-duo-v2.3.0-darwin-arm64.tar.gz -C codex-duo-v2.3.0 &&
export PATH="$PWD/codex-duo-v2.3.0:$PATH" &&
codex-duo --version
```

| File | SHA-256 |
| --- | --- |
| codex-duo-v2.3.0-darwin-arm64.tar.gz | `4aad8ffd0a35226f9f3aa38feff44cd531bf407384d53e6acf85ee5aef700944` |
| codex-duo | `4dd3e29fb400c3745362893c8571a67d1088a6658625d6ba79960a5441577302` |

Use a signed-in standalone Codex CLI, Git and tmux. From a trusted Git project, run `codex-duo up --safe --master Kaka --worker Dev`. The default YOLO mode disables sandboxing and approvals. The binary is ad hoc signed and has no Apple notarization.

## Upgrade and verification

Finish pending work before restarting both Agents. Start fresh Threads when upgrading from v2.2. Attaching reconnects to the existing processes. Manual `--resume THREAD_ID` requires a matching local v2.3 role record.

The final build passed 10 live tasks across 9 isolated repositories, including two review failures followed by successful rework. All 96 lifecycle events were acknowledged. Git delivery used a local bare remote. Linux and full iTerm2 GUI restart remain unverified.
