#!/bin/sh
# Reinicia SOLO la empresa demo. Uso:
#   CONFIRMAR_DEMO=reiniciar-demo sh scripts/demo-reset.sh
#   sh scripts/demo-reset.sh --dry-run   (solo cuenta, no borra)
set -eu
cd "$(dirname "$0")/.."

if [ ! -f .env ]; then
  echo "Falta .env en la raíz del proyecto. No hago nada." >&2; exit 1
fi
if ! grep -Eqi '^APP_ENV=(local|test)[[:space:]]*$' .env; then
  echo "APP_ENV no es local ni test en .env: la demo no se reinicia fuera de ambientes de prueba." >&2
  exit 1
fi
if ! grep -qi '^SEED_DEMO=true' .env; then
  echo "SEED_DEMO no está en true en .env (falta la línea o está en false): la demo NO se generó y seguirás entrando a tu empresa real." >&2
  echo "Para la demo local: pon SEED_DEMO=true y APP_ENV=local en .env, corre make up (siembra empresa y usuarios demo) y luego make demo-reset." >&2
  exit 1
fi
DB_NAME=$(grep -i '^POSTGRES_DB=' .env | tail -1 | cut -d= -f2- | tr -d ' \r')
DB_USER=$(grep -i '^POSTGRES_USER=' .env | tail -1 | cut -d= -f2- | tr -d ' \r')
DB_NAME=${DB_NAME:-expense}; DB_USER=${DB_USER:-expense}
# Van sin comillas en $PSQL: solo nombres simples, nada de inyección
# de argumentos desde un .env alterado.
case "$DB_NAME" in *[!A-Za-z0-9_]*) echo "POSTGRES_DB no válido." >&2; exit 1;; esac
case "$DB_USER" in *[!A-Za-z0-9_]*) echo "POSTGRES_USER no válido." >&2; exit 1;; esac
case "$DB_NAME" in
  *prod*|*produccion*|*production*)
    echo "POSTGRES_DB parece de producción ($DB_NAME). No hago nada." >&2; exit 1 ;;
esac

COMPOSE="docker compose --env-file .env -f deployments/docker-compose.yml"
PSQL="$COMPOSE exec -T postgres psql -U $DB_USER -d $DB_NAME -v ON_ERROR_STOP=1"

if [ "${1:-}" = "--dry-run" ]; then
  $PSQL -c "SELECT t.name, (SELECT count(*) FROM documents d WHERE d.tenant_id=t.id) AS comprobantes,
                   (SELECT count(*) FROM bank_transactions x WHERE x.tenant_id=t.id) AS movimientos
            FROM tenants t WHERE t.rfc='DEM010101AAA';"
  echo "Dry-run: no se borró nada."
  exit 0
fi

if [ "${CONFIRMAR_DEMO:-}" != "reiniciar-demo" ]; then
  echo "Para reiniciar la demo: CONFIRMAR_DEMO=reiniciar-demo sh scripts/demo-reset.sh" >&2
  echo "Esto borra y resiembra SOLO la empresa demo (DEM010101AAA); tus empresas reales no se tocan." >&2
  exit 1
fi

# Los originales demo sembrados por SQL no tienen archivo (storage_path='').
# Si en la demo se subieron archivos a mano, quedan en el volumen bajo el
# tenant demo: se listan para borrarlos a mano, nunca se borra en automático.
echo "Reiniciando demo…"
$PSQL < scripts/demo-reset.sql
echo "Listo. Entra con las cuentas demo de siempre (solo local, SEED_DEMO=true)."
echo "Tablero esperado: banco cuadra en \$66,591.00; caja efectivo \$4,330.00, por reponer \$470.00."
