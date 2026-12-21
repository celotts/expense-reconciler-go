#!/bin/sh
# Restauración REAL (destructiva). Solo con confirmación explícita y después
# de crear un respaldo de seguridad del estado actual.
# Uso: CONFIRMAR_RESTORE=si make restore BACKUP=backups/expense-...
set -eu
cd "$(dirname "$0")/.."
backup=${1:-}
[ "${CONFIRMAR_RESTORE:-}" = "si" ] || { echo "Restauración cancelada: falta CONFIRMAR_RESTORE=si" >&2; exit 1; }
[ -n "$backup" ] && [ -d "$backup" ] || { echo "Uso: CONFIRMAR_RESTORE=si make restore BACKUP=backups/expense-AAAAMMDD-HHMMSS" >&2; exit 1; }
sh scripts/restore-test.sh "$backup" --verify-only

compose() { docker compose --env-file .env -f deployments/docker-compose.yml "$@"; }
echo "Creando respaldo de seguridad del estado actual..."
sh scripts/backup.sh
echo "Deteniendo la app para restaurar..."
compose stop api
# Si algo falla, la app queda detenida a propósito: no debe operar sobre
# una restauración a medias. Revisa el error antes de make up.
compose exec -T postgres psql -v ON_ERROR_STOP=1 \
  -U "${POSTGRES_USER:-expense}" -d "${POSTGRES_DB:-expense}" < "$backup/database.sql" >/dev/null
compose run --rm --no-deps --entrypoint sh api -c \
  'find /data/files -mindepth 1 -maxdepth 1 -exec rm -rf {} + && tar -xzf - -C /data/files' < "$backup/files.tar.gz"
compose up -d api
echo "Restauración real terminada desde $backup"
