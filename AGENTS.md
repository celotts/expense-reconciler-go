# AGENTS.md — expense-reconciler-go

Reglas cortas para cualquier agente (Muse, Continue u otro) que trabaje en este proyecto.

**Lectura obligatoria:** antes de responder o editar, lee este archivo completo y
responde solo con lo que aquí y en el código real consta. Si no puedes leerlo, dilo
y no completes con conocimiento genérico. Nunca describas el proyecto por su nombre:
no es un motor de agentes. Datos exactos: pruebas en `test/` espejo (singular,
nunca `tests/`); gasto sin fondos = Requiere revisión, aprobación pendiente,
sin autoaprobación.

## Qué es

- Conciliación de gastos para empresas mexicanas: comprobantes, origen del dinero,
  movimientos bancarios, conciliación, cierre de periodo y entrega limpia a contabilidad.
- NO es sistema contable ni ERP. No prometer pólizas oficiales, balanza, declaraciones,
  certificación SAT/NOM ni cero errores.
- Go + PostgreSQL 16 + Docker. App local en http://localhost:8083 (`make up`, modo ligero
  con Ollama local; `make cliente` es solo perfil opcional de entrega).

## Cómo trabajar con Carlos

- Español sencillo (es-419), respuestas cortas. Comandos de terminal uno a la vez,
  explicados línea por línea; confirmar carpeta y rama antes de pasos de terminal.
- No inventar rutas, archivos, resultados ni datos. Si algo no se encontró, decirlo.
- Distinguir siempre: probado en vivo por Carlos vs en archivos esperando su prueba
  vs pendiente. Nunca marcar migración, validación o arreglo como hecho sin su corrida verde.
- Sin commit ni push sin que Carlos lo pida. Nunca incluir `.env`, secretos, respaldos
  ni datos reales en un commit.

## Seguridad y datos

- Nunca leer, pedir ni pegar el `.env` real completo ni secretos en el chat.
  `.env.example` es plantilla; el `.env` real es otra cosa.
- No tocar datos reales (empresa FCQuality) para pruebas: solo Empresa Demo local.
  Credenciales demo solo con `APP_ENV=local` o `APP_ENV=test` + `SEED_DEMO=true`;
  fuera de local/test no deben verse ni sembrarse. En test se exige JWT fuerte.
- Empresa siempre desde el token (JWT), nunca desde el cliente. Roles y auditoría se respetan.
- Sesión web: access solo en memoria; refresh solo cookie HttpOnly/Secure/SameSite=Strict con CSRF. Nunca tokens en localStorage ni refresh en JSON.
- Respaldo válido = base de datos + archivos originales + SHA-256; la prueba de restauración es aislada y no toca datos reales.
- SAT/MFA/HTTPS/respaldo están construidos pero apagados; se activan por cliente vía
  `.env` + `make up` (no hay botón en pantalla). Nunca MFA obligatorio antes de enrolar.
- Limpiar datos de prueba solo con los comandos del Makefile; con datos reales o de
  cliente, respaldo antes de borrar. Nunca `docker compose down -v`.

## Reglas de negocio que no se rompen

- Documento original intacto byte por byte con hash; la conversión es copia temporal de lectura.
- El TOTAL impreso manda: no sumar IVA ya incluido; sí sumar impuestos desglosados
  (IVA + IEPS). «AHORRASTE» y descuentos ya aplicados son informativos, no descuento.
- La IA/OCR propone; el backend valida. Si no cuadra, queda en Requiere revisión con
  motivo y el original al lado. Nunca aprobar en silencio.
- Todo gasto tiene origen del dinero (banco, caja, tarjeta, efectivo de empleado,
  anticipo) con saldo vivo calculado en backend. Sin fondos en caja/anticipo/tarjeta
  con límite: Requiere revisión, sin autoaprobación.
- Sin doble descuento bancario: la factura no baja el saldo del banco; baja el cargo
  del estado de cuenta y Conciliación los liga. La caja sí baja efectivo al comprobar.
- Duplicados fuera de la tabla principal y de los totales, con marca en el original.
  «No es duplicado» lo decide solo el administrador, con motivo, nunca quien solicitó.
- Mes cerrado inmutable: documento de otro mes entra como extemporáneo en el periodo
  abierto, con aprobación y motivo. Errores se corrigen con reverso trazable, no borrando.
- Aprobaciones pendientes: bandeja solo del administrador (menú oculto y backend 403
  en español con auditoría para contador/aprobador/digitalizador/lectura). Solo el
  administrador decide extemporáneos, sin fondos, gastos por aprobar, «no es
  duplicado» y reversos, con motivo obligatorio y auditoría; nadie aprueba lo suyo
  (si lo creó/solicitó el administrador, decide otro administrador). La revisión
  de muestra (spot-check) también la firma solo el administrador, nunca quien
  capturó; contador/aprobador reciben 403 auditado. El contador concilia,
  cierra y exporta, pero no decide aprobaciones ni firma la muestra.
- Mi perfil: cada quien edita solo su nombre. Editar nombre/rol y
  desactivar/reactivar usuarios es solo del administrador (403 auditado
  para nivel inferior, también por Postman); desactivar revoca sesiones
  al instante y nunca borra usuario ni historial. Nadie se desactiva ni
  se cambia su propio rol; la empresa conserva un administrador activo.

## Código y pruebas

- Cambios mínimos, sin romper rutas, contratos ni migraciones existentes.
  Migraciones aditivas y numeradas en `migrations/`.
- Pruebas en `test/` espejo de la estructura del proyecto (paquetes externos `*_test`);
  no dejar `*_test.go` junto al código de producción.
- Antes de entregar: `gofmt -w test internal && go test ./...`. Para verlo en vivo:
  `make up && make demo-reset` y recarga fuerte Cmd+Shift+R en http://localhost:8083.
- Dinero en centavos enteros; cálculos y reglas en backend, el front solo muestra.
- Errores en español claro, sin filtrar SQL ni datos de otra empresa (404 genérico).
