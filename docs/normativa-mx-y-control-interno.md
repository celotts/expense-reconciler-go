# Expense Reconciler — normativa mexicana y control interno (matriz honesta)

No se afirma certificación ni cumplimiento legal total. Esto es una herramienta
de control; la responsabilidad fiscal y legal sigue siendo de la empresa y su contador.

| Tema | Cumple en producto | Responsabilidad de la empresa | Pendiente / fuera |
|---|---|---|---|
| CFDI 4.0 | Lee XML: UUID, RFC emisor/receptor, forma/método de pago, uso CFDI, retenciones; receptor distinto = revisión y no deducible; PPD sin complemento marcado | Verificar vigencia/cancelación en SAT, pedir complemento de pago, decidir deducibilidad final | Validación SAT en línea y descarga masiva de CFDI |
| Conservación (Código de Comercio / fiscal) | Original byte por byte con SHA-256, auditoría inmutable con IP y cadena hash | Conservar 5 años mínimo, respaldos externos, no borrar lotes cerrados | Archivo legal/WORM contratado |
| LFPDPPP | Roles, segregación, auditoría, sesiones revocables, cierre por inactividad | Aviso de privacidad, consentimiento, derechos ARCO, encargado de datos | Portal ARCO automatizado |
| Control interno / NIF básico | Aprobación por límite sin autoaprobación, conciliación formal con saldos y partidas en tránsito, cierre con diferencia explicada | Catálogo de cuentas, centros de costo, políticas de viáticos y caja chica | Póliza CONTPAQi/Aspel, contabilidad doble |
| Seguridad | Inactividad 15 min, expiración absoluta 12 h, bloqueo por intentos, contraseña fuerte, CSP/HSTS en HTTPS, rate limit, tenant desde JWT | HTTPS con dominio, MFA, rotar secretos, respaldo externo probado | MFA TOTP obligatorio, antivirus de adjuntos, firma electrónica |

## Checklist gerente senior — cierre mensual
1. Fuente y lote por cuenta y periodo; saldo inicial del estado capturado.
2. Comprobantes digitalizados; revisión resuelta o motivo; CFDI receptor correcto; PPD con complemento.
3. Clasificación contable, centro de costo, deducible e IVA acreditable revisados por contador.
4. Aprobaciones arriba del límite, sin autoaprobación; caja chica repuesta o por comprobar listada.
5. Estado de cuenta importado; conciliación automática + manual; diferencias y partidas en tránsito explicadas.
6. Cuadre: saldo inicial + abonos − cargos = saldo calculado vs saldo del estado.
7. Exportación para contador, respaldo del mes con copia externa y restore-test trimestral.
8. Cierre de lote; reapertura solo contador/admin con motivo en auditoría.
