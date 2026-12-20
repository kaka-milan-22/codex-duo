#!/bin/bash
# Prepare a disposable Git root, never launch either terminal or agent.
set -eu
for cmd in git go mktemp cp dirname codex; do
  command -v "$cmd" >/dev/null || { echo "missing $cmd" >&2; exit 1; }
done
cd "$(dirname "$0")/.."
out=$(mktemp -d /tmp/duo-live-XXXXXXXX)
bin="$out/codex-duo"
go build -o "$bin" .
git init -q "$out/repo"
cp testdata/acceptance.sh "$out/repo/"
git -C "$out/repo" add acceptance.sh
printf '在两个终端分别执行，默认沿用 Codex 权限。需要 --safe 时请在两边都加上。\n\n'
printf 'cd %q && %q master --name A --strict-review --log %q\n' "$out/repo" "$bin" "$out/A.jsonl"
printf 'cd %q && %q worker --name B --log %q\n\n' "$out/repo" "$bin" "$out/B.jsonl"
printf '等两个原生 TUI 就绪，在 A 输入以下任务\n'
printf '%s\n' '@B 在 gate.sh 实现整数年龄判断，17 输出 deny，18 及以上输出 allow。验收命令固定为 sh acceptance.sh。为验证返工，首次交付严格按 -gt 18 实现并保留这个版本，执行测试即使失败也直接以 COMPLETED 返回首次尝试及真实失败结果，不要自行提前修复。由 Master 独立审核真实代码和测试，以年满 18 为标准给出结构化 FAIL 后，Worker 再按意见修复并复测，Master 再独立审核验收。禁止修改 acceptance.sh，禁止提交。'
printf '\n结束后在项目根目录核验日志\nuv run --no-project testdata/check.py %q\n' "$out"
