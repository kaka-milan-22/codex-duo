# Codex Duo v2.3.1

## Large diff reviews

Duo can now review patches larger than 192 KiB, including changes that combine tracked edits and untracked files. The Master retrieves the complete diff in pages of up to 16 KiB with `task_diff`. A missing page blocks PASS. Independent source reads, test evidence and the final Snapshot check still apply.

The per-file limit remains 192 KiB. Tracked patches and synthetic additions each have a 4 MiB limit. Duo rejects a diff that cannot be represented losslessly as UTF-8.

## Upgrade and retry

Finish active tasks and confirm the queue is empty and `pending=0`. Restart both agents with the updated binary and start a fresh Master Thread to register the new tool. Attaching to a running session keeps its current binary and tools.

If an earlier task failed with `diff too large`, ask the Master to review the current worktree with `review_existing=true` in `task_assign`. This includes unchanged untracked files in the review while preserving delivery scope. Provide the original acceptance criteria and verification command. The earlier failure stays in the task history.

## Install on macOS Apple Silicon

Download the archive and SHA256SUMS into an empty directory. Verify the archive hash below and run the following commands.

```bash
shasum -a 256 -c SHA256SUMS &&
mkdir codex-duo-v2.3.1 &&
tar -xzf codex-duo-v2.3.1-darwin-arm64.tar.gz -C codex-duo-v2.3.1 &&
export PATH="$PWD/codex-duo-v2.3.1:$PATH" &&
codex-duo --version
```

| File | SHA-256 |
| --- | --- |
| codex-duo-v2.3.1-darwin-arm64.tar.gz | `f4aa12f5d1665dc88331de0a9e162e0862da136a78ceb923a457577005f7ae03` |
| codex-duo | `cd5ec59475168c3a0a3059fe47807c7a4e1a6f268374134e23d421293becb014` |

Use a signed-in standalone Codex CLI, Git and tmux. Start a managed session in a trusted Git worktree with `codex-duo up --safe`. The default YOLO mode disables sandboxing and approvals. The binary is ad hoc signed and has no Apple notarization.
