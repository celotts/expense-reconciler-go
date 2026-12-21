#!/bin/sh
# Compatibilidad: respaldo completo DB+archivos y prueba aislada.
set -eu
cd "$(dirname "$0")/.."
out=$(sh scripts/backup.sh "${1:-}")
echo "$out"
backup=$(printf '%s\n' "$out" | sed -n 's/^Respaldo completo: //p')
sh scripts/restore-test.sh "$backup"
