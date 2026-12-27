#!/bin/sh
# Prueba de restauración AISLADA: contenedor PostgreSQL temporal y carpeta
# temporal para archivos. Nunca escribe en la base ni en el volumen reales.
# Uso: sh scripts/restore-test.sh backups/expense-AAAAMMDD-HHMMSS [--verify-only]
set -eu
cd "$(dirname "$0")/.."
backup=${1:-}
[ -n "$backup" ] && [ -d "$backup" ] || { echo "Uso: make restore-test BACKUP=backups/expense-AAAAMMDD-HHMMSS" >&2; exit 1; }
for f in database.sql files.tar.gz manifest.txt SHA256SUMS; do
  [ -s "$backup/$f" ] || { echo "Falta o está vacío: $backup/$f" >&2; exit 1; }
done
grep -qx 'formato=expense-reconciler-backup-v1' "$backup/manifest.txt" || { echo "Formato de respaldo no reconocido." >&2; exit 1; }

echo "Verificando SHA-256..."
if command -v shasum >/dev/null 2>&1; then (cd "$backup" && shasum -a 256 -c SHA256SUMS);
else (cd "$backup" && sha256sum -c SHA256SUMS); fi

# Ninguna ruta del tar puede salir de la carpeta destino, y ningún
# enlace puede redirigir la extracción fuera: solo archivos y carpetas.
# (Un symlink a /Users/... seguido de un archivo bajo él escribiría en
# la Mac al probar la restauración; el SHA solo prueba integridad,
# no que el respaldo sea tuyo: restaura solo respaldos propios.)
if tar -tzf "$backup/files.tar.gz" | grep -Eq '(^/|(^|/)\.\.(/|$))'; then
  echo "El archivo de originales contiene rutas inseguras." >&2; exit 1
fi
if tar -tvzf "$backup/files.tar.gz" | grep -Ev '^(-|d)' >/dev/null; then
  echo "El archivo de originales contiene enlaces o dispositivos; se rechaza." >&2; exit 1
fi
file_count=$(tar -tzf "$backup/files.tar.gz" | awk 'substr($0,length($0),1) != "/" {n++} END {print n+0}')
manifest_count=$(sed -n 's/^cantidad_archivos=//p' "$backup/manifest.txt")
[ "$file_count" = "$manifest_count" ] || { echo "Cantidad de archivos no coincide: tar=$file_count manifiesto=$manifest_count" >&2; exit 1; }
if [ "${2:-}" = "--verify-only" ]; then
  echo "PASS verificación: hashes correctos y $file_count archivo(s) originales."
  exit 0
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/expense-restore-test.XXXXXX")
container="expense-restore-test-$$"
cleanup() {
  docker rm -f "$container" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT INT TERM
mkdir -p "$tmp/files"
tar -xzf "$backup/files.tar.gz" -C "$tmp/files"
restored_files=$(find "$tmp/files" -type f | wc -l | tr -d ' ')
[ "$restored_files" = "$file_count" ] || { echo "Archivos restaurados=$restored_files, esperados=$file_count" >&2; exit 1; }

echo "Restaurando base en PostgreSQL temporal aislado..."
docker run -d --rm --name "$container" \
  -e POSTGRES_PASSWORD=restore-test-only \
  -e POSTGRES_USER=expense -e POSTGRES_DB=expense_restore \
  postgres:16-alpine >/dev/null
i=0
until docker exec "$container" pg_isready -U expense -d expense_restore >/dev/null 2>&1; do
  i=$((i+1)); [ "$i" -lt 30 ] || { echo "PostgreSQL temporal no arrancó." >&2; exit 1; }
  sleep 1
done
docker exec -i "$container" psql -v ON_ERROR_STOP=1 -U expense -d expense_restore < "$backup/database.sql" >/dev/null
counts=$(docker exec "$container" psql -At -U expense -d expense_restore -c \
  "SELECT 'empresas='||count(*) FROM tenants UNION ALL SELECT 'usuarios='||count(*) FROM users UNION ALL SELECT 'comprobantes='||count(*) FROM documents UNION ALL SELECT 'estados_cuenta='||count(*) FROM bank_statements")
echo "$counts"
echo "PASS restauración aislada: base restaurada y $restored_files archivo(s) originales extraídos."
echo "No se tocaron la base ni los archivos reales."
