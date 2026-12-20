#!/bin/sh
if [ "$1" = app-server ]; then
  exec uv run --offline --no-project "$(dirname "$0")/filter.py" "$@"
fi
exec "$REAL_CODEX" "$@"
