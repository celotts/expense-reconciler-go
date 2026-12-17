#!/bin/sh
# Respaldo + prueba de restauración en base temporal (no toca la real).
# Uso: sh scripts/respaldo-y-restore-test.sh [carpeta-externa]
set -eu
cd "$(dirname "$0")/.."
mkdir -p backups
FILE="backups/gastos-$(date +%Y%m%d-%H%M%S).sql"
docker compose --env-file .env -f deployments/docker-compose.yml exec -T postgres \
  pg_dump -U "${POSTGRES_USER:-gastos}" "${POSTGRES_DB:-gastos}" > "$FILE"
echo "Respaldo: $FILE"
if [ "${1:-}" != "" ]; then cp "$FILE" "$1"/ && echo "Copia externa: $1/$(basename "$FILE")"; fi
docker compose --env-file .env -f deployments/docker-compose.yml exec -T postgres \
  psql -U "${POSTGRES_USER:-gastos}" -d postgres -c "DROP DATABASE IF EXISTS gastos_restore_test" -c "CREATE DATABASE gastos_restore_test"
docker compose --env-file .env -f deployments/docker-compose.yml exec -T postgres \
  psql -U "${POSTGRES_USER:-gastos}" -d gastos_restore_test < "$FILE" >/dev/null
docker compose --env-file .env -f deployments/docker-compose.yml exec -T postgres \
  psql -U "${POSTGRES_USER:-gastos}" -d gastos_restore_test -t -c "SELECT 'restore-test OK, comprobantes=' || count(*) FROM documents"
docker compose --env-file .env -f deployments/docker-compose.yml exec -T postgres \
  psql -U "${POSTGRES_USER:-gastos}" -d postgres -c "DROP DATABASE gastos_restore_test"
