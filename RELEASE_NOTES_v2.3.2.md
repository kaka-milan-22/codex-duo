# Codex Duo v2.3.2

## Native Codex settings

Duo now inherits your Codex sandbox and approval settings by default. Check your active profile before starting a session. Use `--safe` to pin both agents to `workspace-write` with `on-request` approvals.

Duo no longer injects Git hooks into every shell command or adds blanket restrictions on tools and deployments to the role prompts. Your Codex permissions, project instructions and existing Git hooks still apply. The default 30-minute timeout for turns, tasks and approvals is disabled. In manual mode, pass `--timeout 30m` to both agents to restore it.

## Choose how to review work

The Master still delegates engineering work to the Worker and independently reviews the result. Standard review lets the Master choose how to verify the work. Large files, binary assets and filenames with spaces no longer prevent standard assignments. The Master can request further fixes or stop with `BLOCKED` when human input is needed.

Run `codex-duo up --strict-review` to require Snapshot checks, independent verification and structured findings for every assignment. In manual mode, pass the flag to the Master. Explicit re-reviews with `review_existing=true` and authorized automatic delivery also select strict review for that task.

**Request automatic delivery when assigning the task.** A standard PASS has no verified Snapshot and cannot be used for a later automatic commit or push. A strict PASS can still receive a follow-up delivery grant in the original review Thread.

## Upgrade

Peer protocol 23 requires both agents to run the same version. Check `codex-duo status` for active work, pending delivery and queued tasks. Once everything is complete and `pending=0`, run `codex-duo down` in the project. Start both agents with the new binary and fresh Threads to register the updated tools. Attaching to an existing session keeps the old processes.

## Install on macOS Apple Silicon

Download the archive and `SHA256SUMS` into an empty directory. Verify the checksum before extracting.

```bash
shasum -a 256 -c SHA256SUMS &&
mkdir codex-duo-v2.3.2 &&
tar -xzf codex-duo-v2.3.2-darwin-arm64.tar.gz -C codex-duo-v2.3.2 &&
export PATH="$PWD/codex-duo-v2.3.2:$PATH" &&
codex-duo --version &&
codex-duo doctor
```

| File | SHA-256 |
| --- | --- |
| codex-duo-v2.3.2-darwin-arm64.tar.gz | `9e4b207b9edc0dfb66fbcbc4f00e60f0bee76f54b938f6952956694ba9eeb1ee` |
| codex-duo | `e3f507be035b26901c864574b2831dbea2078064ac8954e03b5edd1c84fe8b0a` |

Use a signed-in standalone Codex CLI, Git and tmux. Run `codex-duo up` in a trusted Git worktree. The binary is ad hoc signed and has no Apple notarization.
