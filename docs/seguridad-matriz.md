# Matriz de seguridad — Expense Reconciler Go

Auditoría 2026-12-16. Nadie honesto garantiza "100% seguro" absoluto:
esto es lo verificable, lo corregido y lo que queda como riesgo residual.

## Corregido en esta auditoría

| Hallazgo | Corrección |
|---|---|
| Re-enrolar MFA lo desactivaba sin contraseña ni código (sesión robada quitaba el 2º factor) | Re-enrolar exige contraseña + código vigente; confirmar solo si está pendiente; desactivar queda en auditoría |
| Código TOTP reutilizable dentro de su ventana | Contador TOTP guardado; el mismo código no se acepta dos veces |
| Demo sembrada quedaba como puerta trasera si luego SEED_DEMO=false | Al arrancar con SEED_DEMO=false se desactivan cuentas demo y se revocan sus sesiones; compose ya no siembra demo por defecto |
| Secreto JWT conocido de desarrollo podía ir a producción | Con HTTPS/TLS el servidor se niega a arrancar con secreto demo/corto o con SEED_DEMO=true |
| Puertos 8083/5436 expuestos a toda la red local | Compose publica solo en 127.0.0.1; contenedor read-only, sin capacidades, no-new-privileges, tmpfs acotado |
| Verificar SAT apagado rompía contra la base (CHECK sin sin_verificar) | Migración 000009 amplía estados CFDI; probado en integración |
| Lote cerrado aceptaba subidas, ediciones, importaciones y conciliaciones | Periodo cerrado intocable: subir/capturar/editar/importar/conciliar/deshacer exigen lote abierto |
| Archivo renombrado (HTML como .jpg) entraba | Firma real (magic bytes) por extensión; máximo 50 archivos por subida |
| Inyección de fórmulas en CSV exportado | Celdas = + @ y fórmulas con guion se neutralizan; montos negativos intactos |
| Enumeración de cuentas por tiempo de login | Comparación bcrypt contra hash dummy si el correo no existe |
| JWT aceptaba header sin revisar | alg=HS256 exigido, exp obligatorio, iat futuro y claims vacíos rechazados |
| Reuso de refresh rotado no se detectaba | Hash anterior guardado; reuso tras 30 s de gracia revoca la sesión y audita |
| Usuario desactivado seguía hasta expirar su JWT | Cada petición verifica usuario activo |
| X-Forwarded-Proto falsificable (bypass HTTPS/HSTS) | Solo se confía con TRUST_PROXY=true detrás de proxy propio |
| Rate limiter crecía sin límite (DoS de memoria) | Poda de claves vencidas y Retry-After |
| Cadena hash de auditoría se bifurcaba en concurrencia | Lock por empresa dentro de transacción |
| SAT: datos del documento crudos en el SOAP / URL http | UUID/RFC con formato estricto; URL SAT debe ser https (http solo localhost) |
| Conversión de imágenes sin límites (bomba de descompresión) | Timeout 60 s y límites ImageMagick de memoria/área; pdftotext 30 s y salida acotada |
| Botones visibles a roles que el servidor rechaza; aprobador sin formulario | Front alineado por rol (fuentes admin, lotes/auditoría/SAT contador-admin, aprobación y muestra con aprobador) |
| Dependencias viejas | pgx 5.7.6, x/crypto 0.37; builder Docker Go 1.24 / Alpine 3.22 |

Ya estaba bien y se verificó: tenant siempre desde JWT (fuga entre empresas
probada en integración), SQL parametrizado, XSS escapado en front con CSP
estricta, CSRF no aplica (Bearer, sin cookies), XXE rechazado en CFDI,
path traversal bloqueado en almacenamiento, original SHA-256 intacto,
auditoría inmutable por trigger, bcrypt, bloqueo por intentos, inactividad
15 min, expiración absoluta, errores sin filtrar detalle interno.

## Riesgos residuales (honestos)

- Tokens en localStorage: un XSS futuro los expondría; la CSP estricta lo
  mitiga, no lo elimina. Pasar a cookie httpOnly + CSRF es trabajo mayor.
- Sin HTTPS en local (por diseño); en servidor público hay que encender TLS,
  JWT_SECRET propio, SEED_DEMO=false y contraseña de base propia.
- Ollama e ImageMagick procesan archivos del usuario: hay límites y timeouts,
  pero un parser con CVE seguiría siendo superficie. Mantener imagen al día.
- Registro público de empresas sin verificación de correo: cualquiera crea
  empresa; para SaaS público falta verificación y anti-abuso.
- Sin respaldo externo probado ni monitoreo: responsabilidad de operación.
- govulncheck con Go 1.23.4 local marca stdlib vieja; el builder Docker usa
  Go 1.24 (parches al día al construir). Reconstruir imagen periódicamente.

## Antes de cliente real

1. `.env`: JWT_SECRET aleatorio 32+, contraseña de Postgres propia, SEED_DEMO=false.
2. HTTPS con dominio (TLS_CERT_FILE/TLS_KEY_FILE + FORCE_HTTPS=true).
3. MFA enrolado en admin/contador y luego MFA_REQUIRED_ROLES=admin,contador.
4. Respaldo externo + restore-test probado.
5. `make up` y verificar en http://localhost:8083 (o dominio) con cada rol.
