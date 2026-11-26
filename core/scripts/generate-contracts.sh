#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

HOF="$("$ROOT_DIR/scripts/ensure-hof.sh")"

"$ROOT_DIR/scripts/generate-protobuf.sh"

# The Protos database's Swarmion genesis schema and its sq table models.
"$HOF" gen internal/db/contracts/sql/protos/genesis.cue \
  -T internal/db/contracts/hof/sql.tmpl:contract=internal/db/genesis/schema_sql --no-format
mv internal/db/genesis/schema_sql internal/db/genesis/schema.sql
"$HOF" gen internal/db/contracts/sql/protos/genesis.cue \
  -T internal/db/contracts/hof/go_sq_models.tmpl:contract=internal/db/models.go --no-format

gofmt -w internal/db/models.go
