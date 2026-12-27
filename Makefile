.PHONY: up up-ia cliente down down-ia logs logs-ia ps ps-ia test test-cover vet fmt backup backup-verify restore restore-test limpiar-tickets limpiar-datos demo-reset demo-reset-dry demo-limpiar-tickets demo-limpiar-tickets-dry vuln

COMPOSE = docker compose --env-file .env -f deployments/docker-compose.yml
COMPOSE_IA = docker compose --env-file .env -f deployments/docker-compose.yml -f deployments/docker-compose.ia.yml

.env:
	cp .env.example .env
	@echo "Se creó .env desde .env.example (revisa JWT_SECRET antes de producción)."

up: .env
	@if ! grep -qi '^SEED_DEMO=true' .env; then echo "Aviso: SEED_DEMO no está en true en .env (falta o está en false), el acceso demo no existirá y entrarás a tu empresa real. Para la demo local pon SEED_DEMO=true y APP_ENV=local, luego make demo-reset."; fi
	$(COMPOSE) up --build -d
	@echo "App en http://localhost:8083  (base de datos en localhost:5436)"

# Todo-en-uno para cliente: app + PostgreSQL + Ollama en contenedor.
# Primera vez descarga el modelo de visión (qwen3.5:4b, aprox. 3.4 GB)
# al volumen expense_ollama_models; puede tardar según la conexión.
# Después el modelo queda en el volumen y no se vuelve a descargar.
up-ia: .env
	@if grep -qi '^SEED_DEMO=false' .env; then echo "Aviso: SEED_DEMO=false en .env, el acceso demo no existirá ni se anunciará en el login."; fi
	@echo "Todo-en-uno: app + PostgreSQL + Ollama. Primera vez: descarga del modelo (aprox. 3.4 GB), paciencia."
	$(COMPOSE_IA) up --build -d
	@echo "App en http://localhost:8083  (base en localhost:5436, Ollama interno; diagnóstico en localhost:11435)"

# Alias para entrega a cliente: mismo todo-en-uno.
cliente: up-ia

down:
	$(COMPOSE) down

# Apaga también Ollama, sin borrar volúmenes (datos ni modelo).
down-ia:
	$(COMPOSE_IA) down

logs:
	$(COMPOSE) logs -f

logs-ia:
	$(COMPOSE_IA) logs -f

ps:
	$(COMPOSE) ps

ps-ia:
	$(COMPOSE_IA) ps

# Las pruebas viven en test/ (espejo del proyecto, ver test/README.md).
test:
	go test ./...

test-cover:
	go test -coverpkg=./... ./test/...

vet:
	go vet ./...

fmt:
	gofmt -w .

# Respaldo COMPLETO: base de datos + archivos originales + SHA-256.
# BACKUP_EXTERNAL=/ruta opcional copia la carpeta fuera del proyecto.
backup: .env
	sh scripts/backup.sh "$(BACKUP_EXTERNAL)"

backup-verify:
	@test -n "$(BACKUP)" || (echo "Uso: make backup-verify BACKUP=backups/expense-AAAAMMDD-HHMMSS" && exit 1)
	sh scripts/restore-test.sh "$(BACKUP)" --verify-only

# Restauración de prueba AISLADA: no toca base ni archivos reales.
restore-test:
	@test -n "$(BACKUP)" || (echo "Uso: make restore-test BACKUP=backups/expense-AAAAMMDD-HHMMSS" && exit 1)
	sh scripts/restore-test.sh "$(BACKUP)"

# Restauración REAL destructiva: exige confirmación y crea respaldo previo.
restore: .env
	@test -n "$(BACKUP)" || (echo "Uso: CONFIRMAR_RESTORE=si make restore BACKUP=backups/expense-AAAAMMDD-HHMMSS" && exit 1)
	CONFIRMAR_RESTORE="$(CONFIRMAR_RESTORE)" sh scripts/restore.sh "$(BACKUP)"

# Solo desarrollo: borra tickets/documentos y lo que solo existe por ellos:
# conciliaciones, movimientos, hallazgos (000010), reversos (000011) y
# solicitudes no-duplicado (000012).
# Lista explícita sin CASCADE para no llevarse lotes, periodos ni saldos.
# Conserva empresa, usuarios, contraseñas, fuentes, lotes, periodos y saldos.
limpiar-tickets: .env
	@grep -Eqi '^APP_ENV=(local|test)[[:space:]]*$$' .env || (echo "ABORTA: limpiar-tickets solo con APP_ENV=local o test en .env (nunca contra cliente/producción)." && exit 1)
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} -c "TRUNCATE duplicate_reviews, period_adjustments, document_findings, matches, bank_transactions, bank_statements, documents;"
	@echo "Tickets limpios. Conservé empresa, usuarios, fuentes, lotes, periodos, saldos, catálogos y lista 69-B."

# Solo desarrollo: deja la operación vacía para repetir el ejercicio.
# Incluye las tablas hijas de 000010/000011/000012 (sin ellas el TRUNCATE
# fallaba por FK). Conserva empresa, usuarios y contraseñas.
limpiar-datos: .env
	@grep -Eqi '^APP_ENV=(local|test)[[:space:]]*$$' .env || (echo "ABORTA: limpiar-datos solo con APP_ENV=local o test en .env (nunca contra cliente/producción)." && exit 1)
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} -c "TRUNCATE duplicate_reviews, period_adjustments, document_findings, matches, bank_transactions, bank_statements, documents, period_balances, annual_closes, accounting_periods, batches, funding_sources, catalog_items, efos_entries, efos_list_meta;"
	@echo "Datos operativos limpios (incluye catálogos y lista 69-B). Conservé empresa, usuarios y contraseñas."

# Demo reiniciable: borra y resiembra SOLO la empresa demo (guardas en el
# script y el SQL). Exige SEED_DEMO=true; nunca con datos reales.
demo-reset: .env
	CONFIRMAR_DEMO=reiniciar-demo sh scripts/demo-reset.sh

demo-reset-dry: .env
	sh scripts/demo-reset.sh --dry-run

# Borra solo comprobantes tipo ticket y sus relaciones/archivos de Empresa Demo.
# Conserva otros comprobantes, movimientos bancarios, estados de cuenta y periodos.
demo-limpiar-tickets-dry:
	@test -f .env || (echo "Falta .env. No hago nada." && exit 1)
	$(COMPOSE) run --rm --no-deps --build api limpiar-tickets-demo --dry-run

demo-limpiar-tickets:
	@test -f .env || (echo "Falta .env. No hago nada." && exit 1)
	@test "$(CONFIRMAR_DEMO_TICKETS)" = "si" || (echo "Para borrar tickets de Empresa Demo: CONFIRMAR_DEMO_TICKETS=si make demo-limpiar-tickets" && exit 1)
	$(COMPOSE) run --rm --no-deps --build api limpiar-tickets-demo

# Antes de entregar a cliente: vulnerabilidades conocidas en dependencias.
vuln:
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...
