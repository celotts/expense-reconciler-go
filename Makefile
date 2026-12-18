.PHONY: up up-ia cliente down down-ia logs logs-ia ps ps-ia test vet fmt backup restore limpiar-tickets limpiar-datos

COMPOSE = docker compose --env-file .env -f deployments/docker-compose.yml
COMPOSE_IA = docker compose --env-file .env -f deployments/docker-compose.yml -f deployments/docker-compose.ia.yml

.env:
	cp .env.example .env
	@echo "Se creó .env desde .env.example (revisa JWT_SECRET antes de producción)."

up: .env
	@if grep -qi '^SEED_DEMO=false' .env; then echo "Aviso: SEED_DEMO=false en .env, el acceso demo no existirá ni se anunciará en el login. Para desarrollo local pon SEED_DEMO=true."; fi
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

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

backup: .env
	mkdir -p backups
	$(COMPOSE) exec -T postgres pg_dump -U $${POSTGRES_USER:-expense} $${POSTGRES_DB:-expense} > backups/gastos-$$(date +%Y%m%d-%H%M%S).sql
	@echo "Respaldo guardado en backups/"

restore: .env
	@test -n "$(FILE)" || (echo "Uso: make restore FILE=backups/gastos-AAAAMMDD-HHMMSS.sql" && exit 1)
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} < $(FILE)

# Solo desarrollo: borra tickets/documentos y lo que solo existe por ellos:
# conciliaciones, movimientos, hallazgos (000010) y reversos (000011).
# Lista explícita sin CASCADE para no llevarse lotes, periodos ni saldos.
# Conserva empresa, usuarios, contraseñas, fuentes, lotes, periodos y saldos.
limpiar-tickets: .env
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} -c "TRUNCATE period_adjustments, document_findings, matches, bank_transactions, documents;"
	@echo "Tickets limpios. Conservé empresa, usuarios, fuentes, lotes, periodos y saldos."

# Solo desarrollo: deja la operación vacía para repetir el ejercicio.
# Conserva empresa, usuarios y contraseñas.
limpiar-datos: .env
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} -c "TRUNCATE matches, bank_transactions, documents, batches, funding_sources;"
	@echo "Datos operativos limpios. Conservé empresa, usuarios y contraseñas."
