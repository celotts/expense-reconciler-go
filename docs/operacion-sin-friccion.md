# Operación sin fricción

Objetivo: que una empresa nueva sepa qué sigue y que el administrador no
sea cuello de botella, **sin delegar la decisión**. Integridad, precisión,
seguridad y confianza mandan: todo lo nuevo es lectura de estado real o
reusa la decisión individual existente con sus guardas.

## Onboarding guiado (Panel)

`GET /api/operation/checklist` (todos los roles) calcula el avance con
conteos reales de la empresa del token: empresa y límite, equipo y roles,
fuentes, lote, comprobantes, movimientos, conciliación, aprobaciones y
cierre. Cada paso dice estado (listo/pendiente/atención), detalle real,
siguiente acción, pantalla y rol responsable. No es una casilla manual:
si no hay fuente, lote o movimientos, se ve pendiente.

Aviso clave: con **un solo administrador** el paso Equipo queda en
atención. Si ese administrador captura un gasto, nadie puede aprobarlo
sin romper «nadie aprueba lo suyo»: conviene un segundo administrador.

Este checklist es de puesta en marcha/operación diaria. El checklist de
**Piloto y salida** es otro: salida de datos y diagnóstico para soporte.

## Resumen y recordatorios (Panel, admin + contador)

`GET /api/operation/summary` (solo administrador y contador; el servicio
repite la barrera): decisiones esperando por tipo y monto, antigüedad
(3/7 días), recordatorios por nivel y lista de **preparación** para
contador/digitalizador. Un gasto extemporáneo y sin fondos cuenta en
ambos tipos; el total de decisiones cuenta cada fila una vez.

Delegación: se delega la preparación (corregir revisión contra el
original, conciliar, verificar fondos, solicitar «no es duplicado» con
motivo), **nunca la decisión**. El contador ve `can_decide: false` y la
bandeja/decisión le siguen respondiendo 403 auditado.

Recordatorios solo en la app al entrar. No se envía correo ni WhatsApp
automático; prometerlo sin canal configurado sería fricción disfrazada.

## Cola priorizada (Aprobaciones pendientes)

La bandeja ordena por `sort=prioridad` en SQL: primero bloqueos
(sin fondos, reverso, no duplicado) y lo de 7+ días, luego extemporáneos
y lo de 3+ días, al final gastos recientes. Cada fila trae `priority`,
`priority_reason`, `age_days`, `batch_eligible` y `batch_block_reason`
del backend; el front solo muestra.

## Lote seguro de aprobación

`POST /api/approvals/batch-approve` (solo administrador, 403 auditado
para los demás):

- Solo **aprueba**; cada rechazo sigue siendo una decisión individual con su motivo.
- Máximo **20** gastos por vez, motivo común de 10 a 500 caracteres.
- Solo entran **gastos por aprobar puros y ajenos**: sin extemporáneo,
  sin fondos, no duplicado ni reverso, y nunca lo capturado por el propio
  administrador.
- Fail-closed: se valida todo antes de decidir nada. Si una fila no es
  elegible, ya no está pendiente o su total cambió, **no se aprueba
  ninguna** y la respuesta trae el motivo por fila.
- Cada gasto pasa por la misma decisión individual de siempre (periodo
  abierto, guardas fiscales/aritmética/RFC, fondos y beneficiario
  revalidados, foto `expected_total_cents` + estado pendiente, auditoría
  por gasto) y queda además un evento de auditoría del lote.
- Si una decisión falla a mitad por una carrera, el lote se detiene y
  reporta qué sí quedó aprobado y qué no se intentó. Nunca éxito
  silencioso parcial.

## Paginación de tablas

Las tablas de registros muestran 25 filas por página y permiten elegir
10, 15, 25, 50 o 100. El checklist del piloto inicia con 15 filas por
página. Los catálogos y los movimientos cotejados contra un estado de
cuenta también se consultan por páginas desde el servidor; los resúmenes
breves conservan todas sus filas.

## Límites claros (UI y docs, mismos textos)

- No es sistema contable ni ERP: concilia gastos y entrega información
  limpia a contabilidad; no genera pólizas oficiales, balanza ni
  declaraciones.
- La IA/OCR propone y el backend valida; si no cuadra, Requiere revisión
  con motivo y original al lado. Nunca aprobación en silencio.
- Original intacto; corregir datos no lo altera; decisión con motivo y
  auditoría.
- Solo el administrador decide aprobaciones y firma la muestra; contador
  prepara/concilia/cierra/exporta; nadie aprueba lo suyo.
- Sin fondos no se aprueba hasta resolver el origen; el lote no lo salta.
- Sin certificación SAT/NOM ni promesa de cero errores.

## Catálogos

Al revisar este frente no existían catálogos en el repo (otro frente los
construye): no se duplicó nada. Cuando existan, el checklist puede sumar
un paso «catálogos listos» leyendo su estado real, sin cambiar reglas.
