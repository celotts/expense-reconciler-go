#!/bin/sh
# Respaldo completo: PostgreSQL + archivos originales en custodia.
# Uso: sh scripts/backup.sh [carpeta-externa-opcional]
# No lee ni copia .env. El resultado queda en backups/expense-AAAAMMDD-HHMMSS/
set -eu
cd "$(dirname "$0")/.."

compose() {
  docker compose --env-file .env -f deployments/docker-compose.yml "$@"
}
sha256_file() {
  if command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1";
  else sha256sum "$1"; fi
}

stamp=$(date +%Y%m%d-%H%M%S)
parent=${BACKUP_DIR:-backups}
dest="$parent/expense-$stamp"
partial="$dest.partial"
[ ! -e "$dest" ] && [ ! -e "$partial" ] || { echo "Ya existe $dest; espera un segundo y repite." >&2; exit 1; }
mkdir -p "$partial"
chmod 700 "$parent" "$partial" 2>/dev/null || true
trap 'rm -rf "$partial"' EXIT INT TERM

echo "Respaldando base de datos..."
compose exec -T postgres pg_dump --clean --if-exists --no-owner --no-privileges \
  -U "${POSTGRES_USER:-expense}" "${POSTGRES_DB:-expense}" > "$partial/database.sql"

echo "Respaldando archivos originales..."
# El volumen expense_files está montado en /data/files del servicio api.
compose exec -T api sh -c 'tar -czf - -C /data/files .' > "$partial/files.tar.gz"

[ -s "$partial/database.sql" ] || { echo "El respaldo de base quedó vacío." >&2; exit 1; }
tar -tzf "$partial/files.tar.gz" >/dev/null
file_count=$(tar -tzf "$partial/files.tar.gz" | awk 'substr($0,length($0),1) != "/" {n++} END {print n+0}')
{
  echo "formato=expense-reconciler-backup-v1"
  echo "creado=$stamp"
  echo "base=database.sql"
  echo "archivos=files.tar.gz"
  echo "cantidad_archivos=$file_count"
} > "$partial/manifest.txt"
(cd "$partial" && sha256_file database.sql > SHA256SUMS && sha256_file files.tar.gz >> SHA256SUMS && sha256_file manifest.txt >> SHA256SUMS)
chmod 600 "$partial"/* 2>/dev/null || true
mv "$partial" "$dest"
trap - EXIT INT TERM

echo "Respaldo completo: $dest"
echo "Archivos originales incluidos: $file_count"
if [ "${1:-}" != "" ]; then
  mkdir -p "$1"
  cp -R "$dest" "$1/"
  echo "Copia externa: $1/$(basename "$dest")"
fi
echo "Verifica la restauración sin tocar datos reales: make restore-test BACKUP=$dest"
