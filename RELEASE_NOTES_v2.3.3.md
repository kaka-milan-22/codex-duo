# Codex Duo v2.3.3

## Manage sessions across projects

Run `codex-duo status --all` from any directory to see your running sessions, including detached ones. Each entry shows the full project path, UI state, agent names, PIDs and status. Manual agents appear separately. Plain `status` and `down` still apply to the current project.

**`codex-duo down --all` interrupts active work in every managed session.** It leaves manual agents running. If a project is locked or Duo cannot verify session ownership, the command skips that project, continues with the others and exits with a nonzero status. Run `codex-duo status --all` again to check what remains.

## Work together in more directories

Start Duo in a regular directory or a Git worktree. Standard tasks can run without Git. Strict review and automatic delivery still require a Git worktree.

Both agents can exchange messages during a turn. The Master can delegate multiple tasks in one turn, and the Worker can accept direct requests while waiting for review. Use native `turn/steer` to update an active turn.

A standard review that ends with a reply and no formal decision now records `REPORTED`. Only an explicit strict `PASS` can trigger authorized automatic delivery. One delivery request covers the first successfully assigned or queued task in that turn.

## Upgrade

Peer Protocol 24 requires both agents to upgrade together. Use `codex-duo status` in each project to check for active tasks, pending delivery and queued work. When work is complete and `pending=0`, stop the session with `codex-duo down`. After installing v2.3.3, restart both agents with fresh threads. Attaching to an existing session keeps its old processes.

## Install on macOS Apple Silicon

Download both assets into an empty directory. Verify the archive before extracting it.

```bash
shasum -a 256 -c SHA256SUMS &&
mkdir codex-duo-v2.3.3 &&
tar -xzf codex-duo-v2.3.3-darwin-arm64.tar.gz -C codex-duo-v2.3.3 &&
export PATH="$PWD/codex-duo-v2.3.3:$PATH" &&
codex-duo --version &&
codex-duo doctor
```

| File | SHA-256 |
| --- | --- |
| codex-duo-v2.3.3-darwin-arm64.tar.gz | `222f1cb0b20c38f82eac64bc5b943f062bbd4d98c97f5e2aa132ef08c7e70e4e` |
| codex-duo | `b62485595be341a35ad073380b311c335a50e658f4b769337ed6b203cb0b6034` |

Use a signed-in standalone Codex CLI and tmux for managed sessions. The binary is ad hoc signed and has no Apple notarization.
