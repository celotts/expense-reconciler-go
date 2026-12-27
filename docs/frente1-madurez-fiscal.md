# Frente 1 — Madurez fiscal (en archivos, falta prueba en vivo)

## Qué se implementó

1. **Sello CFDI con verificación criptográfica real** (`cfdi_seal.go`):
   cadena original CFDI 4.0 en el orden del Anexo 20, certificado X.509
   incluido en el XML, serie = NoCertificado, vigencia del certificado en
   la Fecha y firma RSA-SHA256 del Sello. SelloCFD debe coincidir con el
   Sello. Resultado persistido (`cfdi_seal_status/message`): inválido =
   requiere revisión, no deducible, IVA no acredita y el administrador
   no lo puede aprobar como gasto.
   - Límite honesto: el **SelloSAT no se verifica** (exige el certificado
     SAT/PAC, que no viene en el XML; no se descarga de URL inventada) y
     la cadena de confianza del certificado contra la raíz SAT tampoco.
     La vigencia sigue siendo la consulta SAT: sello verificado solo no
     deduce.
2. **Lista 69-B/EFOS con fuente configurable, fail-closed**: sin URL por
   defecto. El administrador importa en **Catálogos y 69-B** el archivo
   oficial que descargó (CSV con columnas RFC y Situación), o refresca
   desde `EFOS_69B_SOURCE_URL` si el operador configuró y verificó esa
   fuente. Se guarda hash, conteo y fecha. Sin lista o con lista vencida
   (`EFOS_69B_MAX_AGE_DAYS`, 35 por defecto) el emisor queda
   `sin_verificar`, nunca limpio. Presunto/definitivo bloquean
   deducibilidad y aprobación. Con `EFOS_69B_REQUIRED=true`, además, sin
   revisión limpia y vigente el CFDI no es deducible.
3. **Catálogos de onboarding** por empresa: cuentas contables,
   categorías, centros de costo y proveedores (RFC como código).
   Importación CSV todo-o-nada con errores por línea, plantilla
   descargable, alta/edición/desactivar-reactivar solo administrador,
   lectura para todos. Reimportar actualiza, no duplica. API:
   `GET/POST /api/catalogs`, `PUT /api/catalogs/{id}`,
   `POST /api/catalogs/import?kind=...`, `GET /api/catalogs/template?kind=...`,
   `GET /api/fiscal/efos`, `POST /api/fiscal/efos/import`,
   `POST /api/fiscal/efos/refresh`.
   - Límite: los campos cuenta/categoría/centro del comprobante siguen
     siendo texto; el catálogo es la fuente de códigos para capturar,
     todavía no se rechaza un código fuera de catálogo (para no romper
     datos existentes). No es ERP: sin saldos ni pólizas.
4. **Conciliación N-a-1 / 1-a-N con `allocated_cents`**: varios
   comprobantes contra un movimiento y un comprobante repartido entre
   movimientos, con monto parcial opcional por comprobante en pantalla
   y `allocations` en `POST /api/matches`. Topes en transacción con
   bloqueos: suma por comprobante ≤ total y suma por movimiento ≤ cargo.
   Comprobante/movimiento pasan a conciliado solo al completar; tablero,
   fuentes, lote y saldos suman lo asignado, no el total repetido.
   **Estado:** soportado en código/migración y pruebas; **pendiente validación en vivo** en piloto (flujo completo).

## Migración

`000019_frente1_fiscal_catalogos_asignacion` (aditiva): columnas de
sello/EFOS en documentos, `matches.allocated_cents` rellenado con el
total histórico, unicidad por pareja comprobante+movimiento, tablas
`catalog_items`, `efos_list_meta`, `efos_entries`. La demo resiembra
catálogos de ejemplo y **ninguna** lista 69-B inventada.

## Prueba para Carlos

```bash
cd ~/develop/go/expense-reconciler-go && gofmt -w test internal configs && go test ./... && make up && make demo-reset
```

Luego Cmd+Shift+R en http://localhost:8083, entrar como Admin Demo:

1. **Catálogos y 69-B**: se ven los catálogos demo; descargar una
   plantilla, importar un CSV con un renglón malo (debe rechazar todo) y
   uno bueno (reimportarlo no duplica). La lista 69-B debe decir que no
   hay lista importada y que nadie se marca limpio.
2. **Conciliación**: en el lote banco, marcar un comprobante listo,
   escribir un monto parcial menor a su total y conciliar contra un
   cargo: queda asignado parcial con falta visible; asignar el resto
   contra otro movimiento lo deja conciliado. Intentar asignar de más
   debe rechazarse con motivo.
3. **Comprobantes**: subir un XML CFDI real de prueba; en el detalle se
   ven Sello CFDI y Lista 69-B. Un XML alterado debe quedar en revisión
   con sello inválido.
