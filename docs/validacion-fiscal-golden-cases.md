# Casos dorados fiscales (P0) — validación profesional

> No certifica cero errores. Resultado esperado en pesos/estado; cualquier diferencia fiscal bloquea piloto.

## Matriz mínima (P0)
| ID | Caso | Entrada | Resultado esperado | Estado |
|---|---|---|---|---|
| F-01 | Ticket cuadrado | subtotal+IVA=total | Valida/arimética OK; si foto/PDF sin evidencia completa puede quedar en revisión según regla | en archivos / pendiente en vivo |
| F-02 | IVA descuadrado | subtotal+IVA != total (>1¢) | `requiere_revision`, motivo aritmético, no ajuste silencioso | en archivos |
| F-03 | IEPS desglosado | IVA+IEPS=tax, total cuadra | IVA acreditable base IVA; IEPS no acreditable | en archivos |
| F-04 | Descuento ya aplicado (AHORRASTE) | subtotal+tax ya = total | No doble descuento; informativo | en archivos |
| F-05 | CFDI válido vigente (UUID/RFC receptor ok) | cfdi_status=vigente, tipo I | Puede deducible/IVA según reglas; cuenta si validado/aprobado | en archivos |
| F-06 | CFDI cancelado | cfdi_status=cancelado | `requiere_revision`/no cuenta en totales; no deducible; IVA no acreditable | en archivos |
| F-07 | PPD sin complemento | metodo PPD, sin REP | IVA por acreditar (pending), no acreditable aún | en archivos |
| F-08 | RFC receptor distinto | receptor != RFC empresa | No deducible para esta empresa; revisión/conflicto fiscal | en archivos |
| F-09 | Duplicado (mismo UUID/contenido) | re-subida | Duplicado, fuera de totales; no borra original | en archivos / demo en vivo 18-dic |
| F-10 | PDF sin texto/escaneado | PDF imagen | Extracción fail-closed; requiere revisión/captura; original intacto | pendiente en vivo |
| F-11 | Estado de cuenta multilínea | CSV/PDF banco | Movimientos importados; conciliación sin doble descuento | demo en vivo 18-dic / pendiente lote real |

## Evidencia requerida por caso
- Original (hash), datos extraídos, dato esperado, resultado (status/motivo/IVA/deducible), captura/pantalla, fecha/rama/commit.
- Revisión de contador: nombre/fecha/firma en acta (pendiente).

## Estado
- Probado en vivo por Carlos: F-09/F-11 parcial (demo 18-dic).
- En archivos: reglas/tests unitarios cubren F-02/03/05/06/07/08/09 en gran parte.
- Pendiente: corrida completa en vivo con paquete de casos y acta de contador.
