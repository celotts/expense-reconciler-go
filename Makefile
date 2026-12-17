.PHONY: up down logs ps test vet fmt backup restore limpiar-tickets limpiar-datos

COMPOSE = docker compose --env-file .env -f deployments/docker-compose.yml

.env:
	cp .env.example .env
	@echo "Se creó .env desde .env.example (revisa JWT_SECRET antes de producción)."

up: .env
	@if grep -qi '^SEED_DEMO=false' .env; then echo "Aviso: SEED_DEMO=false en .env, el acceso demo no existirá ni se anunciará en el login. Para desarrollo local pon SEED_DEMO=true."; fi
	$(COMPOSE) up --build -d
	@echo "App en http://localhost:8083  (base de datos en localhost:5436)"

down:
	$(COMPOSE) down

logs:
	$(COMPOSE) logs -f

ps:
	$(COMPOSE) ps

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

# Solo desarrollo: borra tickets, movimientos, conciliaciones y auditoría.
# Conserva empresa, usuarios, contraseñas, fuentes y lotes.
limpiar-tickets: .env
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} -c "TRUNCATE matches, bank_transactions, documents;"
	@echo "Tickets limpios. Conservé usuarios, fuentes y lotes."

# Solo desarrollo: deja la operación vacía para repetir el ejercicio.
# Conserva empresa, usuarios y contraseñas.
limpiar-datos: .env
	$(COMPOSE) exec -T postgres psql -U $${POSTGRES_USER:-expense} -d $${POSTGRES_DB:-expense} -c "TRUNCATE matches, bank_transactions, documents, batches, funding_sources;"
	@echo "Datos operativos limpios. Conservé empresa, usuarios y contraseñas."
