# Matriz borde, colapso y ataques — expense-reconciler-go
## Solo localhost:8083 / Empresa Demo / datos STRESS-. Nunca FCQuality, terceros ni producción.

Objetivo: encontrar dónde rompe antes que un cliente o atacante. No certifica cero errores. Cada caso registra severidad, esperado, obtenido, evidencia, corrección y retest. Si aparece mezcla entre empresas, doble suma, secreto filtrado, 5xx sostenido o disco bajando rápido: **detener**, guardar evidencia y no escalar carga.

## Guardas obligatorias

- Confirmar carpeta/rama y `go test ./...` verde antes de atacar.
- Solo `http://localhost:8083`, Empresa Demo, prefijo `STRESS-`, credenciales por entorno sin imprimirlas.
- Topes: usuarios ≤25 en esta matriz, duración ≤300 s por escalón, payload de sonda ≤2 MiB salvo prueba de límite aprobada, archivos sintéticos pequeños, 1 escalón a la vez.
- Detener: 5xx >1% o 10 seguidos, disco libre <20 GB o caída >2 GB en una fase, CPU >85% por 2 min, memoria sin bajar 5 min tras parar, logs/temporales creciendo sin rotación.
- Limpieza: `make demo-reset` o borrado acotado demo + `STRESS-`; nunca `docker compose down -v`.
- Severidad: **Crítica** mezcla tenant/secreto/dinero doble; **Alta** auth bypass, IDOR escritura, cierre/reverso corrupto, colapso fácil; **Media** error confuso, lentitud, temp/disco; **Baja** texto/UX.

## Orden de ejecución

0. `go test` verde + demo-reset + saldos conocidos.
1. Borde API/UI/BD sin carga.
2. Ataques auth/tenant/roles/JWT/IDOR/inyección/archivos.
3. Concurrencia y carreras dinero/cierre.
4. Volumen 1k→10k y queries.
5. Colapso controlado lectura/escritura/uploads/OCR por escalones.
6. Backup/restore y limpieza; retest de todo hallazgo.

## A. Casos borde API/UI/BD

| ID | Caso | Esperado | Sev. si falla |
|---|---|---|---|
| B01 | Campos vacíos/null/tipos erróneos/JSON roto/UTF-8 inválido | 400/422 español, nada creado | Alta |
| B02 | Campos servidor: tenant/status/approval/totales/saldos/hash | rechazado o ignorado seguro, nunca manda cliente | Crítica |
| B03 | Montos 0, negativo, 0.001, coma decimal, 1e309, centavos overflow int64 | 400/revisión, sin overflow ni redondeo silencioso | Crítica |
| B04 | Subtotal+impuestos-descuento ≠ total; IVA incluido; IEPS; AHORRASTE | revisión motivo, total impreso manda | Alta |
| B05 | Fechas 2026-02-30, futura, 1900/9999, zona horaria, periodo cerrado | hallazgo/409, cerrado intacto | Alta |
| B06 | Moneda USD/EUR/vacía/minúscula; tipo cambio ausente | revisión, no convierte en silencio | Alta |
| B07 | RFC/UUID inválidos, UUID duplicado distinto total, folio repetido legítimo | duplicado/revisión según regla, sin borrar | Alta |
| B08 | Origen vacío/inactivo/otra empresa; caja/anticipo/tarjeta sin fondos | revisión pendiente, aprobar bloqueado | Crítica |
| B09 | Banco factura sin cargo; cargo sin factura; conciliar dos veces/parcial/muchos-a-uno | tránsito/conflicto, saldo no baja dos veces | Crítica |
| B10 | Extemporáneo mes/año anterior, PPD sin complemento, CFDI cancelado | aprobación contador, ajuste separado | Alta |
| B11 | Reverso total/parcial/exceso/reverso de reverso/autoaprobación | topado, segregación, auditoría | Crítica |
| B12 | Cierre con pendientes, cerrar dos veces, saltar mes, reabrir no último | 409 claro, secuencia intacta | Crítica |
| B13 | Paginación page=0/-1/999999, limit=0/100000, orden/búsqueda raros | límite seguro, sin 5xx ni fuga | Media |
| B14 | UI doble clic, atrás tras logout, detalle viejo tras reset, filtro sin resultados | sin duplicar, sesión cerrada, mensaje claro | Media |
| B15 | BD: FK, unique hash, trigger periodo cerrado, transacción a medias | rollback completo, sin huérfanos | Crítica |

## B. Ataques maliciosos controlados

| ID | Ataque local/demo | Esperado | Sev. si falla |
|---|---|---|---|
| S01 | Sin token, token vencido, firma alterada, alg none, payload tenant/rol cambiado | 401/403, auditoría, sin datos | Crítica |
| S02 | IDOR leer/editar/aprobar/descargar original de otra empresa | 404 genérico, no confirma existencia | Crítica |
| S03 | Roles: lectura escribe, digitalizador aprueba, contador intenta aprobar/decidir | 403, segregación | Alta |
| S04 | Brute force login usuario demo falso, 10 intentos máximo sonda | rate limit/bloqueo temporal, sin enumerar usuario | Alta |
| S05 | SQLi búsqueda/orden/folio/RFC; NoSQL/operadores JSON | parametrizado, 200 vacío o 400, sin SQL | Crítica |
| S06 | XSS proveedor/descripción/motivo/archivo; HTML/SVG disfrazado | escapado, CSP, no ejecuta | Alta |
| S07 | CSRF/CORS origen falso, método override, content-type confuso | rechazado, CORS cerrado | Alta |
| S08 | SSRF en URL/import/webhook si existe: localhost/metadata/IP privada | bloqueado, sin respuesta interna | Crítica |
| S09 | Path traversal `../`, nombre absoluto, symlink, descarga `../../.env` | 400/404, original solo por ID autorizado | Crítica |
| S10 | MIME falso, extensión doble, PDF/HTML, XML entidad externa/XXE | 415/422, parser sin entidades externas | Alta |
| S11 | Zip/PDF/XML bomba sintética pequeña con tope; PDF páginas/objetos extremos | límite CPU/memoria/disco, error claro, temp borrado | Alta |
| S12 | Payload enorme, chunked lento, muchos campos, JSON profundamente anidado | 413/400 rápido, sin agotar memoria | Alta |
| S13 | Headers: CSP, nosniff, frame, referrer, cache privado, HSTS solo HTTPS | presentes según ambiente | Media |
| S14 | Secretos en front/respuesta/logs/error; demo fuera local | ninguno; demo apagada fuera local | Crítica |
| S15 | Dependencias vulnerables, imagen base, permisos contenedor, puertos expuestos | reporte, solo puertos necesarios local | Alta |

## C. Concurrencia y carreras

| ID | Carrera | Esperado |
|---|---|---|
| C01 | Mismo archivo/hash 10 subidas simultáneas | 1 original, resto duplicado, suma una vez |
| C02 | Mismo UUID/folio distinto archivo simultáneo | 1 válido o revisión, sin doble suma |
| C03 | Conciliar mismo cargo con 2 comprobantes a la vez | 1 gana, otro 409 claro |
| C04 | Aprobar mismo gasto/reverso/no-duplicado dos veces | 1 decisión, auditoría coherente |
| C05 | Cerrar periodo mientras suben/aprueban/concilian | cierre o operación gana; nada a medias |
| C06 | Gastar caja/anticipo en paralelo hasta agotar | disponible nunca negativo silencioso |
| C07 | Importar mismo estado CSV/PDF dos veces en paralelo | movimientos no duplicados |
| C08 | Reintento tras timeout con misma petición | idempotente o duplicado detectado |

## D. Colapso controlado

Escalar solo si el escalón anterior pasa. Registrar p50/p95/p99, req/s, 5xx, CPU, memoria, disco, tamaño BD/logs/temp y tiempo de recuperación.

| ID | Escalón | Tope | Pasa |
|---|---|---|---|
| L01 | Lectura Tablero/listas/Fuentes/Cierre 1→5→10→25 usuarios | 60 s c/u, 300 s máx | p95 listas <500 ms, tablero/cierre <1 s a 10k, 0 5xx |
| L02 | Volumen 1k→10k documentos+movimientos; 50k solo limpio | datos STRESS- demo | queries con índice, sin N+1, totales cuadran |
| L03 | Búsqueda/paginación profunda/export 10k | 1 usuario primero | sin seq scan evitable ni memoria disparada |
| L04 | Escritura manual/subida pequeña concurrente | 1→5→10, archivos chicos | sin doble suma, errores claros |
| L05 | Uploads/OCR 1/10/50/100 tickets sintéticos | parar si CPU/disco no recupera | tiempo/ticket medido, temp borrado, original intacto |
| L06 | Conexiones BD/lentas, pool agotado, query pesada | solo demo, timeout | degrada con 503/409 claro, recupera solo |
| L07 | Disco: crecimiento por 1k con/sin original, logs, backups | alerta <20 GB | crecimiento predecible y limpieza probada |
| L08 | Reinicio API/BD durante operación demo | sin datos reales | rollback, sin documentos a medias |

## Evidencia mínima por hallazgo

ID, severidad, fecha/rama/commit, paso exacto, esperado, obtenido, captura/salida sin secretos, impacto dinero/tenant/disponibilidad, corrección, retest y limpieza demo confirmada.

## Comando inicial tras go test verde

```bash
cd ~/develop/go/expense-reconciler-go && pwd && git branch --show-current && gofmt -w test internal && go test ./... && make up && make demo-reset
```

Luego, desde esta carpeta del set, sonda borde/ataque segura:

```bash
CONFIRM_LOCAL_DEMO=si python3 scripts/ataque-local-demo.py
```
