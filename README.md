# Expense Reconciler Go

Migración a Go de `expense-reconciler-mvp` (Python, intacto): **la evidencia
de que el cierre mensual del cliente está bien**, para el contador. Cadena de
custodia: archivo → hash SHA-256 → lectura → muestra determinista del 5% →
veredicto firmado → informe de cierre. Una foto de ticket **nunca
auto-aprueba**; sin evidencia de muestra no se afirma exactitud alguna
(intervalo de Wilson, veredicto global = peor origen, nunca promedio).
Reutiliza patrones probados de gastos-reconciler-go sin copiar datos ni
secretos; lo distinto aquí es la custodia para el cierre mensual.

## Levantar (Docker obligatorio)

```bash
make up        # crea .env si falta, levanta Postgres 16 + API
```

- App y API: http://localhost:8083
- Base de datos (host): `localhost:5436`
- Salud: http://localhost:8083/health
- `make down` apaga sin borrar volúmenes. `make logs`, `make ps`,
  `make backup`, `make restore FILE=backups/...sql`, `make test`, `make vet`.
  Solo desarrollo: `make limpiar-tickets` (conserva usuarios, fuentes y
  lotes) y `make limpiar-datos` (conserva empresa, usuarios y contraseñas).

### Todo-en-uno para cliente (IA en contenedor)

Para entregar al cliente sin depender del Ollama de una Mac:

```bash
make up-ia     # o el alias: make cliente
```

Levanta **todo junto**: app Go (front incluido) + PostgreSQL + Ollama
en contenedor, con la API hablando con la IA por la red interna
(`OLLAMA_URL=http://ollama:11434`, sin importar lo que traiga `.env`).
El `make up` ligero de siempre no cambia: sigue usando el Ollama local
de la Mac.

- **Primera vez:** descarga la imagen de Ollama y el modelo de visión
  `qwen3.5:4b` (**aprox. 3.4 GB**) al volumen
  `expense_ollama_models`. Puede tardar varios minutos según la
  conexión; la API espera a que el modelo termine de bajar
  (servicio `ollama-pull`) antes de arrancar.
- **Después:** el modelo vive en el volumen, así que apagar y volver a
  levantar no lo descarga otra vez. Solo se borra si se elimina el
  volumen a propósito (`docker compose down -v`, no usar con datos de
  cliente).
- **Equipo:** mínimo 8 GB de RAM, recomendado 16 GB. Sin GPU la lectura
  funciona por CPU, más lenta; una lectura a la vez a propósito.
- Ollama no se expone a la red: solo escucha en `127.0.0.1:11435` para
  diagnóstico local. La app sigue en http://localhost:8083.
- `make ps-ia`, `make logs-ia` y `make down-ia` para el conjunto
  completo; `make down-ia` apaga sin borrar datos ni modelo.
- En cliente real: `SEED_DEMO=false`, `JWT_SECRET` y contraseña de la
  base propios, y respaldo probado antes de operar.

## Usuarios demo (SEED_DEMO=true, idempotente)

En desarrollo local `.env.example` ya trae `SEED_DEMO=true`, así que al
levantar con `make up` la demo se siembra sola. Si tu `.env` ya existía
con `SEED_DEMO=false`, cámbialo a `true` y vuelve a correr `make up`
(el seed es idempotente: crea la demo si falta, sin duplicar). En
producción debe ir `SEED_DEMO=false`; con `false` el login ya no muestra
las credenciales demo.

| Rol | Correo | Contraseña |
|---|---|---|
| admin | admin@demo.local | Admin123! |
| contador | contador@demo.local | Contador123! |
| digitalizador | digitalizador@demo.local | Digital123! |
| aprobador | aprobador@demo.local | Aprobador123! |
| lectura | lectura@demo.local | Lectura123! |

La demo trae banco + caja chica, un lote del periodo actual, un CFDI y un
comprobante manual ya conciliados, uno pendiente, un duplicado por
contenido, uno que requiere revisión y movimientos sin conciliar.

## Roles

- **digitalizador**: sube y captura comprobantes, corrige datos, consulta.
- **aprobador**: no decide aprobaciones ni firma la revisión de muestra; solo el administrador decide.
- **lectura**: solo consulta, no modifica nada.
- **contador**: concilia (manual/automática/grupo), importa el banco,
  cierra/reabre lotes y exporta; solicita reversos y «No es duplicado»,
  pero no decide aprobaciones.
- **admin**: todo lo anterior, más usuarios, fuentes de fondos y la
  decisión de aprobaciones, «No es duplicado», reversos y muestra.

## Reglas clave

- El `tenant_id` sale solo del JWT; datos de otra empresa responden 404.
- Montos siempre en centavos enteros (`*_cents`), fechas `YYYY-MM-DD`.
- Original guardado byte por byte en el volumen de archivos con SHA-256;
  subir el mismo archivo otra vez responde 409. Duplicado por contenido
  (emisor + UUID/folio + total + fecha) queda marcado `duplicado`.
- CFDI XML se parsea de verdad (UUID, RFCs, fecha, subtotal, impuestos,
  descuento, total, moneda, conceptos, forma y método de pago PUE/PPD,
  uso CFDI y retenciones ISR/IVA del total). El RFC receptor se valida
  contra el RFC de la empresa: si no coincide, queda en revisión y no
  deducible. PPD sin complemento queda marcado «falta complemento».
  Estado CFDI local vigente/cancelado/desconocido editable por contador
  (sin validación SAT en línea). PDF de factura: primero se lee el texto
  embebido con `pdftotext` y un parser determinista (emisor/RFC, receptor,
  folio, UUID, fecha, subtotal, IVA/IEPS, descuento y total etiquetado),
  sin IA. Solo si el PDF es escaneado (sin texto útil) se rinde a imagen
  —primera y última página, 300 dpi— y va a Ollama con un reintento
  enfocado en el bloque de totales. Imagen sin Ollama queda
  `requiere_revision` pendiente de captura: nunca se inventan datos.
  Con `OLLAMA_URL`/`OLLAMA_MODEL` se intenta leer con el modelo local y,
  si falla, también queda pendiente con el motivo preciso. En el detalle de un comprobante en
  revisión, **«Volver a leer con IA»** (`POST /api/documents/{id}/reprocess`)
  relee el original ya guardado sin volver a subirlo (no choca con el
  duplicado por hash) y sin alterarlo; solo actualiza datos si la lectura
  trae total, si no, el comprobante queda como estaba con el motivo.
- Puerta aritmética: subtotal + impuestos − descuento − retenciones
  ISR/IVA = total (tolerancia 1 centavo); si no cuadra,
  `requiere_revision` con motivo en español.
- Clasificación contable por comprobante: cuenta, centro de costo,
  categoría, deducible sí/no con motivo, IVA acreditable y no
  acreditable. Ticket sin CFDI = no deducible por defecto. Exportable en
  conciliación y en «Clasificación contable» (`type=accounting`).
- Política y aprobación: responsable que gastó, estado
  pendiente/aprobado/rechazado con aprobador, fecha y motivo. Arriba del
  límite de la empresa (Usuarios → Empresa, $5,000 por defecto, 0 = todo
  exige) decide solo el administrador; nadie aprueba lo que capturó y el
  contador no decide aprobaciones.
- Caja chica: fondo fijo en la fuente; Panel y Fuentes muestran
  comprobado, por comprobar y por reponer (fondo − comprobado), y gastos
  por responsable en la conciliación formal.
- Conciliación bancaria formal por lote: saldo inicial + abonos − cargos
  = saldo final calculado, contra saldo del estado si se captura al crear
  el lote, con partidas en tránsito (movimientos sin conciliar y
  comprobantes sin cargo) y explicación en español. Visible en
  Conciliación y en detalle de lote; el cierre la deja en auditoría.
- CSV del banco flexible (fecha/descripción/cargo/abono/monto/saldo/
  referencia, `dd/mm/yyyy` o `yyyy-mm-dd`), duplicados por hash de fila.
- Conciliación exacta o con tolerancia, con puntaje y explicación en
  español; varios comprobantes contra un movimiento (la suma no puede
  superar el cargo); deshacer; sin doble conciliación aunque haya
  concurrencia (locks + único por comprobante).
- Cierre de lote solo si cuadra (diferencia cero, sin pendientes ni
  revisiones) o con autorización (`override`) y motivo de contador/admin.
  Folio por empresa `LOT-AAAA-MM-NNN`; lote complementario y reapertura
  quedan auditados en español legible (`GET /api/audit`).
- Refresh token rotativo guardado hasheado; cerrar sesión revoca también
  el access token; sesiones por dispositivo listables y revocables.
- Rate limit, CSP/headers de seguridad, subida máxima 15 MB por archivo
  (XML/PDF/JPG/PNG/WEBP), nombres de archivo seguros.

## API (resumen)

`POST /api/auth/{login,register,refresh,logout}`, `GET /api/auth/sessions`,
`DELETE /api/auth/sessions/{id}`, `GET /api/me`, `GET /api/dashboard`,
CRUD `/api/funding-sources`, `/api/batches` (+ `close`/`reopen`/
`complementary`), `/api/documents` (+ `manual`, `upload`, `{id}/original`),
`/api/transactions` (+ `import`), `/api/matches` (+ `suggestions`, `auto`),
`/api/users`, `/api/audit`, `GET /api/export?format=csv|xlsx&type=reconciliation|pending|differences|accounting|periodo|manifiesto`,
`GET /api/pilot/{package,diagnostics,checklist}` (solo admin/contador: ZIP de salida completa con originales y manifiesto SHA-256, diagnóstico sin secretos y checklist del piloto; ver `docs/piloto-salida-y-soporte.md`),
`GET /api/operation/checklist` (onboarding con estado real, todos los roles),
`GET /api/operation/summary` (resumen/recordatorios admin+contador; contador
prepara, no decide), `POST /api/approvals/batch-approve` (lote seguro solo
admin: máx. 20 gastos por aprobar puros, fail-closed; ver
`docs/operacion-sin-friccion.md`),
`POST /api/documents/{id}/approval`, `GET /api/batches/{id}/bank-reconciliation`,
`GET /health`.

## Desarrollo y pruebas

```bash
go test ./...   # unitarias: dinero, reglas, CFDI, CSV, XLSX
TEST_DATABASE_URL=postgres://... go test ./test/integration/ -v
```

La integración levanta la app contra Postgres real y cubre aislamiento
entre empresas, RBAC, puerta aritmética, duplicados, CFDI, CSV duplicado,
conciliación automática/manual/grupo/deshacer, concurrencia de doble
conciliación, cierre con diferencia, refresh/logout y seed idempotente.

## Límites honestos del MVP

- Sin OCR propio: tickets en imagen/PDF requieren captura manual u Ollama.
- Sin validación contra el SAT ni descarga de CFDI; el XML se lee tal cual
  y el estado vigente/cancelado lo marca el contador a mano.
- Una moneda por comprobante sin conversión; el banco se compara por cargos.
- Exportación XLSX mínima generada a mano (sin estilos).

## Manual de uso paso a paso

### A. Cuando el sistema inicia vacío

1. Deja Ollama encendido en la Mac. El modelo de visión configurado por
   defecto es `qwen3.5:4b`; debe existir en `ollama list`. (O usa
   `make up-ia` y Ollama va en contenedor, sin instalar nada en la Mac.)
2. Levanta la app con `make up` (o `make up-ia`) y abre http://localhost:8083.
   Recarga fuerte con Cmd + Shift + R si el navegador muestra una versión vieja.
3. Entra con tu usuario.
4. **Fuentes**: crea una fuente por cada cuenta de donde sale el dinero
   (banco, tarjeta o caja chica). En desarrollo el saldo inicial puede ser
   0.00; con datos reales pon el saldo al iniciar el periodo.
5. **Lotes**: crea un lote por periodo y por fuente. Selecciona el banco
   correcto. El total esperado es opcional: úsalo solo si ya sabes cuánto
   debe sumar el lote, por ejemplo el total del estado de cuenta.
6. Toca **Trabajar aquí** en el lote.
7. **Comprobantes**: sube los tickets, fotos, PDF o CFDI XML y toca
   **Subir al lote**. Verás una barra de progreso; al llegar a 100% la
   lectura con IA continúa ticket por ticket.
8. Al terminar, revisa el **resumen de lectura**: cantidad total, leídos
   sin error, incompletos o por revisar (con el dato que falta), duplicados
   y errores con su motivo. Cada renglón tiene **Ver y corregir**.

### B. Cuando ya hay datos

1. En el **Panel**, cada tarjeta es clicable y lleva a su detalle:
   conciliado/diferencias a Conciliación, por conciliar/revisión/duplicados
   a Comprobantes filtrados, lotes abiertos a Lotes y totales a su lista.
2. Corrige primero los comprobantes en **Requiere revisión**: abre el
   detalle, compara los datos con el original intacto y corrige lo que
   falte. Si la lectura falló, usa **Volver a leer con IA**; relee el
   original guardado sin volver a subirlo ni alterarlo.
3. **Movimientos**: importa el CSV del banco del mismo periodo y la misma
   fuente del lote, o captura movimientos a mano.
4. **Conciliación**: ejecuta la conciliación automática, acepta las
   sugerencias correctas y cruza a mano lo que falte. Revisa diferencias:
   comprobantes sin movimiento y movimientos sin comprobante.
5. Revisa la **conciliación bancaria formal** arriba de Conciliación:
   saldo inicial + abonos − cargos debe dar el saldo del estado; las
   partidas en tránsito explican la diferencia.
6. Clasifica cada comprobante en su detalle (cuenta, centro de costo,
   deducible, IVA acreditable); los gastos arriba del límite los decide
   solo el administrador (nunca quien lo capturó; el contador no decide).
7. Cuando cuadre, **cierra el lote** y exporta CSV o XLSX para el contador,
   incluida la clasificación contable desde el detalle del lote.
8. Si tienes varios bancos, repite el flujo con un lote separado por cada
   fuente; no mezcles tickets ni estados de cuenta de cuentas distintas.

### C. Errores frecuentes

- **409 al subir**: el mismo archivo ya existe (mismo contenido). No se
  guarda otra copia; el resumen de lectura lo muestra como error/duplicado.
- **Ollama error 400**: el modelo sí puede estar descargado; revisa el
  detalle que muestra el motivo de revisión y que `OLLAMA_MODEL` en `.env`
  sea un modelo con visión existente en `ollama list`.
- **Aviso CSP de fuentes de Google**: la app no carga fuentes externas;
  si aparece, viene de una extensión del navegador y no afecta la lectura.
- **Limpiar datos de desarrollo**: se pueden vaciar lotes, comprobantes,
  movimientos y fuentes conservando usuarios y contraseñas. En desarrollo
  el respaldo es opcional; con datos reales o de cliente, `make backup`
  es obligatorio antes de borrar.

## Seguridad alta y normativa MX

Matriz completa de la auditoría 2026-12-16 (corregido, verificado y riesgos
residuales): [docs/seguridad-matriz.md](docs/seguridad-matriz.md). Nadie
garantiza 100% absoluto; con HTTPS el servidor se niega a arrancar con
secreto demo o SEED_DEMO=true, y los puertos locales solo escuchan en
127.0.0.1.

- Cierre de sesión por inactividad: 15 minutos (`SESSION_IDLE_MINUTES`), aviso 1 minuto antes en pantalla, actividad real reinicia; el servidor revoca la sesión. Expiración absoluta 12 h (`SESSION_ABSOLUTE_HOURS`), acceso 15 min.
- Bloqueo tras 5 intentos fallidos por 15 min; contraseña mínima 10 con mayúscula, minúscula, número y símbolo. Sesiones listables y revocables.
- Auditoría inmutable con quién, qué, cuándo, IP y cadena hash; segregación admin/contador/aprobador/digitalizador/lectura; empresa siempre desde JWT.
- Matriz honesta SAT/CFDI, LFPDPPP, conservación y control interno: `docs/normativa-mx-y-control-interno.md`. No se afirma certificación ni cumplimiento legal total; sin validación SAT en línea todavía.
- Respaldo con restore-test: `sh scripts/respaldo-y-restore-test.sh [carpeta-externa]`. En producción: HTTPS con dominio, MFA y copia externa contratada.

## Activación por cliente (apagado en desarrollo)

Todo esto viene **apagado por defecto** y no bloquea `http://localhost:8083`. En Usuarios, el admin ve el estado de cada interruptor y qué falta para encenderlo.

Orden seguro por cliente:
1. **MFA**: cada admin/contador enrola su MFA en Usuarios → Mi MFA y guarda códigos de recuperación. Solo después poner `MFA_REQUIRED_ROLES=admin,contador` y reiniciar.
2. **SAT**: poner `SAT_VALIDATION_ENABLED=true`. Consulta pública de vigencia con UUID/RFC/total, sin cuenta ni e.firma. Si el SAT cae, queda `sin_verificar` y no bloquea. Descarga masiva de CFDI sí requiere credenciales del cliente y queda fuera.
3. **Póliza**: en Conciliación, botones Póliza CONTPAQi / Aspel COI. Si falta cuenta contable, descarga reporte de faltantes sin inventar cuentas. Validar formato con el contador del cliente antes de importar en producción.
4. **HTTPS**: con dominio y certificado, montar cert/clave y poner `TLS_CERT_FILE`, `TLS_KEY_FILE` y `FORCE_HTTPS=true`. Prueba local con certificado temporal es posible sin compra.
5. **Respaldo externo**: conectar destino y poner `BACKUP_EXTERNAL_DIR=/ruta/externa`; correr `sh scripts/respaldo-y-restore-test.sh "$BACKUP_EXTERNAL_DIR"` y verificar restore-test antes de datos reales.


## Cadena de custodia y cierre mensual

- Cada comprobante guarda origen (`cfdi`/`pdf`/`foto`/`manual`), huella
  SHA-256 y original byte por byte con vista previa y zoom.
- Lectura automática entra a la **muestra determinista del 5%** decidida
  por hash de contenido (`spot_check_required`); nadie la elige a mano.
- Quien revisa firma veredicto correcto/incorrecto
  (`POST /api/documents/{id}/spot-check`); sale del token y nadie se
  revisa a sí mismo. Incorrecto manda a revisión.
- **Foto nunca auto-aprueba**: lectura automática de imagen siempre queda
  en revisión hasta confirmarla contra el original.
- Ticket de otro periodo queda **extemporáneo** con su periodo contable
  visible; el ajuste va en lote complementario, no en silencio.
- Informe de cierre: `GET /api/batches/{id}/custody-report` con los tres
  orígenes aunque estén vacíos, intervalo de Wilson por origen y
  veredicto (no cerrar si faltan muestras o revisiones).
- Extractor Ollama **apagado por defecto** (`OLLAMA_URL=off`); se enciende
  cuando se necesite. Gate aritmético con TOTAL impreso como ancla.

## Matriz de paridad Python → Go

| Python (expense-reconciler-mvp) | Go (este repo) | Estado |
|---|---|---|
| Cadena de custodia cierre mensual | Muestra 5%, veredicto firmado, informe Wilson | ✅ primera entrega |
| Original byte por byte + SHA-256 | Volumen + huella + vista previa/zoom | ✅ |
| Lotes folio/periodo/extemporáneo/complementario | Lotes LOT-AAAA-MM-NNN + extemporáneo + complementario | ✅ |
| Multi-empresa company_id JWT | tenant_id solo desde JWT, otra empresa 404 | ✅ |
| Roles admin/contador/aprobador/digitalizador/lectura | Mismos roles con segregación | ✅ |
| Auditor legible en español inmutable | Bitácora legible + cadena hash + trigger | ✅ |
| Precisión OCR / foto no auto-aprueba | Foto siempre a revisión; Ollama opcional apagado | ✅ |
| CFDI 4.0 estricto (feat/cfdi-40-parser) | 4.0 obligatorio, anti-XXE, IVA/IEPS separados, régimen | ✅ homologado |
| Conciliación banco, cierre | Matching, conciliación formal | ✅ |
| Pantallas Scan/ReviewQueue/Cierre/Categorías | Flujo Comprobantes/Conciliación; sin pantallas dedicadas | ⏳ falta |
| Payment sources/allocations (3D), bancos/estados, copiloto IA | Fuentes/movimientos parciales; sin copiloto | ⏳ falta |
| pgvector / búsqueda semántica | — | ⏳ pendiente, sin uso en cierre |
| Muestra/veredicto en front dedicado | Botones en detalle; informe por API | ⏳ pantalla de cierre dedicada |
| Empaquetado escritorio sin Docker | Docker obligatorio | ⏳ pendiente (bloqueo adopción) |
| Fase 3 despacho/clientes por usuario | Multi-empresa ya presente | ⚠️ validar con contador real |

Pendientes honestos: pantalla dedicada de informe de cierre en front,
pgvector, empaquetado sin Docker y validación con un contador real.
No se afirma exactitud de lectura sin muestra firmada.

Comparativa completa contra la rama: `docs/comparativa-python-feat-cfdi-40-parser.md`.
