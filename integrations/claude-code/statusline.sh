#!/usr/bin/env bash
# Claude Code live statusLine helper for EmberMesh (macOS / Linux)
# Displays whether Claude Code is currently consuming local quota or a remote machine's quota.
set -euo pipefail

STATUS_JSON="$(curl -sf --max-time 1 http://127.0.0.1:17890/_embermesh/status 2>/dev/null || true)"
if [ -z "$STATUS_JSON" ]; then
  echo "EmberMesh: offline"
  exit 0
fi

python3 -c '
import json, sys
d = json.loads(sys.stdin.read())
ob = d.get("outbound") or {}
nr = ob.get("next_route") or {}
in_flight = (ob.get("in_flight_count") or 0) > 0
is_self = ob.get("active_is_self") if in_flight else nr.get("is_self", True)
is_partner = ob.get("active_is_partner") if in_flight else nr.get("is_partner", False)
name = ob.get("active_node_name") if in_flight else (nr.get("owner_label") or nr.get("hostname") or "self")
src = "💻 本机额度" if is_self else (("🤝 搭子:" if is_partner else "🏠 远端:") + str(name))
live = " ⚡推理中" if in_flight else ""
sc = ob.get("session_self_count", 0)
rc = ob.get("session_remote_count", 0)
print(f"🔥 EmberMesh: {src}{live} │ 本机{sc}/远端{rc}")
' <<< "$STATUS_JSON"
