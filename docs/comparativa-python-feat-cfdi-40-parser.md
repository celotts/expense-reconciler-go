# Comparativa expense-reconciler-go vs expense-reconciler-mvp (feat/cfdi-40-parser)

Original leído en la Mac de Carlos sin tocarlo: rama
`feat/cfdi-40-parser`, commit `49fcbe2de727bc12e3794edc80358a4607e1ab76`.
Estado de trabajo sucio no verificable sin terminal; no se cambió de rama.

## Igual
- Multi-empresa (company/tenant desde sesión/JWT, ajeno = 404), roles y
  guardia de permisos en todos los routers protegidos.
- Lotes por periodo/fuente, extemporáneo y complementario, cierre con
  diferencia explicada.
- Original byte por byte + SHA-256, vista previa/zoom, duplicado hash y
  por contenido, foto nunca auto-aprueba, gate aritmético.
- Auditoría legible en español, cadena de custodia: muestra 5%,
  veredicto firmado, informe de cierre Wilson.
- Conciliación banco, caja chica, clasificación/deducible, aprobación,
  exportación CSV/XLSX.
- CFDI 4.0 homologado 2026-12-16 con `app/services/cfdi_parser.py`:
  versión 4.0 obligatoria (3.3 se rechaza), anti-XXE (DOCTYPE/ENTITY),
  Emisor/Receptor con RFC, Fecha obligatoria, IVA (002) e IEPS (003)
  separados del nodo global, régimen fiscal del emisor, uso CFDI,
  forma/método de pago y retenciones del total.

## Mejor en Go
- SAT público, MFA TOTP, póliza CONTPAQi/Aspel, inactividad 15 min,
  bloqueo por intentos y auditoría inmutable con cadena hash/trigger:
  construidos y apagados por defecto, se activan por cliente.
- Un binario + Docker, front vanilla sin build.

## Falta (fuera de esta homologación acotada)
- Pantallas dedicadas del Python: Scan de carpeta, ReviewQueue,
  SpotCheck, Cierre, Categorias/Tipos de gasto, Mantenimiento,
  Companies multi-membresía y CameraCapture.
- Routers Python sin equivalente directo: `/scan` carpeta,
  `/expenses` bulk, `/bancos` + `/estados-cuenta` dedicados,
  `/payment-sources` + `/payment-allocations` (Micro-Paso 3D),
  `/categorias`, `/tipos-gasto`, `/duplicados`, `/inventario`,
  `/ia-asistida`, `/ia` copiloto, `/sistema`, `/reports` documento.
  Equivalentes parciales en Go: fuentes, movimientos CSV/PDF,
  conciliación, duplicado marcado, custodia/cierre por API.
- pgvector/búsqueda semántica, OCR propio y precisión medida con
  muestra real; empaquetado sin Docker.
