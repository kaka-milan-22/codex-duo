# Codex Duo v2.2.0

## Features

Duo collects Worker results without `task_report`. The Master reviews independently and can request three rounds of rework. A journal queues reviews, recovers results and deduplicates notifications.

Review first-commit files and release inputs with the read-only `manifest` command, then authorize their digest. Duo checks the repository, tag and commit before publishing English notes, the ARM64 archive and SHA256SUMS. Ordinary grants attach no assets.

## Fixes

Rejected reports carry a warning. Missing evidence, interrupted retries and stale Snapshots block acceptance. A final grant can follow closed fences. Earlier denials still apply. Commit messages omit task IDs. Initial manifests and GitHub releases require a public handle and matching GitHub noreply address. Extra commit headers, including signatures, block these workflows.

## Install on macOS ARM64

Compare the archive hash below, then verify in an empty directory.

```bash
shasum -a 256 -c SHA256SUMS
mkdir codex-duo-v2.2.0
tar -xzf codex-duo-v2.2.0-darwin-arm64.tar.gz -C codex-duo-v2.2.0
./codex-duo-v2.2.0/codex-duo --version
export PATH="$PWD/codex-duo-v2.2.0:$PATH"
```

| File | SHA-256 |
| --- | --- |
| codex-duo-v2.2.0-darwin-arm64.tar.gz | `81eb2d4d5da5823de6c733707d7cf665f14d2b5ebdfb3e9420be3a7754b17a74` |
| codex-duo | `2ff24729fe415b571f1150adc237783c5e75e37ca2f1da37afa92f781ceab6b1` |

Use an authenticated standalone Codex CLI, Git and tmux. Run `codex-duo up --safe` in a trusted project. The default disables sandboxing and approvals. Finish pending work and restart both peers for protocol 22.

## Limits

Recovery requires the original worktree and journal. Delivery needs Git 2.54 hooks and protects existing edits. GitHub tests used mock responses. Linux and full iTerm2 restart remain unverified. The archive includes an ad hoc signed binary, MIT License and third-party notices. No Apple notarization.
