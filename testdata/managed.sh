#!/bin/bash
# Real tmux + real Codex lifecycle regression. No GUI, prompts, or existing repo edits.
set -eu
for tool in git go tmux codex mktemp dirname mkdir grep chmod; do
  command -v "$tool" >/dev/null || { echo "missing $tool" >&2; exit 1; }
done
cd "$(dirname "$0")/.."
base=$(mktemp -d /tmp/duo21-live-XXXXXXXX)
bin="$base/codex-duo"
go build -o "$bin" .
echo "temporary repos: $base"
mkdir -p "$base/left/demo project/nested" "$base/right/demo project" "$base/plain folder" "$base/fail" "$base/stub"
left="$base/left/demo project"
right="$base/right/demo project"
for repo in "$left" "$right" "$base/fail"; do git -C "$repo" init -q; done
cleanup() {
  for repo in "$left" "$right" "$base/fail" "$base/plain folder"; do
    (cd "$repo"; "$bin" down) || true
  done
}
trap cleanup EXIT
cd "$left/nested"
"$bin" up --master Lead --worker Dev --safe </dev/null >"$base/start"
cat "$base/start"
one=$("$bin" status)
echo "$one" | grep -F 'Master · Lead'
echo "$one" | grep -F 'Worker · Dev'
echo "$one" | grep -F 'workspace-write / on-request'
cd "$left"
"$bin" up </dev/null >"$base/reuse"
test "$one" = "$("$bin" status)"
if "$bin" up --worker Other </dev/null >"$base/unexpected"; then exit 1; fi
"$bin" detach
cd "$right"
"$bin" up --strict-review </dev/null >"$base/second"
two=$("$bin" status)
echo "$two"
echo "$two" | grep -F 'NATIVE · strict-review=true'
if "$bin" up --strict-review=false </dev/null >"$base/conflict"; then exit 1; fi
test "$one" != "$two"
"$bin" down
cd "$left"
test "$one" = "$("$bin" status)"
"$bin" down
"$bin" up --safe </dev/null >"$base/restart"
"$bin" down
echo 'PASS: custom names, native, safe, strict review, reuse, canonical roots, two projects and scoped down'
cd "$base/plain folder"
"$bin" up </dev/null >"$base/plain-start"
"$bin" status | grep -F 'NATIVE · strict-review=false'
"$bin" detach
"$bin" down
"$bin" status | grep -F OFFLINE
test ! -e .git
echo 'PASS: non-Git project, native startup, status, detach and down'
# Only this isolated test repository uses an intentionally failing Codex executable.
printf '%s\n' '#!/bin/sh' 'exit 45' >"$base/stub/codex"
chmod +x "$base/stub/codex"
cd "$base/fail"
if PATH="$base/stub:$PATH" "$bin" up --safe </dev/null >"$base/failure" 2>&1; then exit 1; fi
cat "$base/failure"
"$bin" status | grep -F OFFLINE
echo 'PASS: failed startup did not leave a managed session'
