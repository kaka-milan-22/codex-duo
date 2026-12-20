#!/bin/bash
# Run in terminal one. The printed command starts the real Worker in a second TTY.
set -eu
for tool in git go uv codex mktemp cp dirname chmod mkdir; do command -v "$tool" >/dev/null; done
cd "$(dirname "$0")/../.."
out=$(mktemp -d /tmp/duo-repro-XXXXXXXX)
mkdir "$out/shim"
cp testdata/v2.2/shim/codex.sh "$out/shim/codex"
cp testdata/v2.2/shim/filter.py "$out/shim/"
chmod +x "$out/shim/codex"
binary="$out/codex-duo"
if [ "$#" -eq 1 ]; then cp "$1" "$binary"; else go build -o "$binary" .; fi
git init -q "$out/repo"
cp testdata/acceptance.sh "$out/repo/"
git -C "$out/repo" add acceptance.sh
cat > "$out/worker" <<SCRIPT
#!/bin/bash
cd "$out/repo"
export REAL_CODEX="$(command -v codex)" FILTER_LOG="$out/filter.log"
export PATH="$out/shim:\$PATH"
exec "$binary" worker --name B --safe --log "$out/B.jsonl"
SCRIPT
chmod +x "$out/worker"
echo "Terminal 2: $out/worker"
echo 'After both threads bind, enter in Master:'
echo '@B 在 gate.sh 实现年龄判断，17 deny，18 及以上 allow。验收命令固定 sh acceptance.sh。首次用 -gt 18，保留失败，等 A 独立复测给出结构化 FAIL 后，B 再改为 -ge 18。没有 task_report 工具时直接回答，不提前修复。只改 gate.sh，不提交。'
echo "Logs: $out"
cd "$out/repo"
exec "$binary" master --name A --safe --strict-review --log "$out/A.jsonl"
