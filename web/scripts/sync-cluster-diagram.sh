#!/usr/bin/env bash
# Copies the EasyCore cluster diagram from EasyOpen5GS (its source) into this
# web app unchanged, so every product's HA page draws the very same diagram.
# The files and their SHA-256 are listed in the core's
# src/lib/cluster.shared.json (this copies every file listed there, then the
# list itself); src/lib/clustershared.test.ts fails when a copy drifts. Run
# it after the core's diagram changes:
#   web/scripts/sync-cluster-diagram.sh /path/to/EasyOpen5GS
set -euo pipefail
core="${1:?usage: sync-cluster-diagram.sh /path/to/EasyOpen5GS}"
web="$(cd "$(dirname "$0")/.." && pwd)"
manifest="$core/web/src/lib/cluster.shared.json"
mapfile -t files < <(node -e 'for (const f of Object.keys(JSON.parse(require("fs").readFileSync(process.argv[1], "utf8")).files)) console.log(f)' "$manifest")
for f in "${files[@]}" src/lib/cluster.shared.json; do
  mkdir -p "$(dirname "$web/$f")"
  cp "$core/web/$f" "$web/$f"
done
echo "synced ${#files[@]} files from $(git -C "$core" describe --tags --always 2>/dev/null || echo "$core")"
