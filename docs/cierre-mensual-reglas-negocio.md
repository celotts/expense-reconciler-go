# Cierre de conciliación mensual/anual, saldos de control, extemporáneos y reversos

**Frontera de alcance:** esto NO es un sistema contable ni ERP. Es conciliación
de gastos con buenas prácticas y validaciones: cierre del proceso por
periodo/lote, saldos de control arrastrados, reverso trazable y entrega/
exportación limpia al contador o sistema contable externo. No construye
contabilidad general, pólizas completas, balanza ni estados financieros.

Reglas generales por periodo. Marzo/julio/noviembre son solo ejemplo: aplica
a cualquier combinación de meses, varios extemporáneos de distintos meses en
un lote, lote equivocado, empresa equivocada, duplicados, correcciones,
aprobaciones erróneas y cierres anticipados. El API detecta, explica y guía;
el front solo muestra. Postman directo no salta reglas ni genera 500 por
casos de negocio conocidos.

## Proceso correcto

1. Cada mes es un periodo de conciliación por empresa: `abierto → en_revision → cerrado`.
2. Se cierra en orden, sin saltar mes. Al cerrar se abre solo el siguiente.
3. Saldos de balance se arrastran: `inicial(N+1) = final(N)` en banco por
   cuenta, caja chica por fondo, tarjeta, proveedores por pagar, IVA y
   partidas en tránsito (detalle, no solo total).
4. El gasto normal del mes empieza en cero. El gasto acumulado del
   ejercicio acumula enero–diciembre y se reinicia en enero con el cierre
   anual. Como el producto concilia gastos (no es contabilidad general),
   se reporta "gasto acumulado del ejercicio", nunca utilidad ni capital.
5. Un mes cerrado es inmutable (API + candado en Postgres). Nada entra,
   cambia ni se borra ahí.
6. Documento de otro periodo en el lote abierto: primero duplicado. Si ya
   estaba procesado, es duplicado enlazado al original y no suma. Si no,
   queda extemporáneo pendiente; no afecta saldos hasta que solo el
   administrador aprueba con motivo (nadie aprueba lo suyo; el contador
   concilia y cierra, no decide). Aprobado, entra como ajuste
   separado en el periodo abierto: saldo inicial, movimientos normales,
   ajustes extemporáneos/reversos, saldo final. Se ven las dos fechas:
   pertenece a su mes, se registró en el mes abierto.
7. Tesorería no se duplica: si el pago ya salió del banco en su mes, no se
   inventa otra salida; se vincula/reclasifica o queda en tránsito explicado.
8. Reapertura: excepcional, solo el último cerrado, contador/admin, motivo
   obligatorio y auditoría. Si el siguiente ya cerró, se reabre en orden
   inverso o se usa ajuste en el periodo abierto. Si ya se declaró, el
   contador evalúa declaración complementaria fuera del sistema.

## Reverso (corrección de errores)

- Mismo mes abierto, sin aprobar/conciliar: se corrige la captura contra el
  original.
- Ya aprobado/conciliado, mes cerrado o ejercicio cerrado: **reverso**
  trazable en el periodo abierto donde se detecta. Nunca borrar ni editar
  el original ni el mes cerrado.
- Total o parcial; la suma de reversos nunca excede el importe original.
  Reverso de reverso enlaza al ajuste aprobado y vuelve a sumar.
- Lo solicita el contador (o lo crea el administrador) con motivo; lo
  decide solo el administrador con motivo, nunca quien lo solicitó. Pendiente bloquea el cierre del periodo destino.
- Efecto: resta gasto (y el IVA indicado) en ajustes del periodo destino;
  el saldo corregido se arrastra al siguiente. Reporte y exportación
  `type=periodo` muestran origen, destino, motivo y efecto comparativo.
- Duplicado aprobado por error, monto/fecha/proveedor/RFC mal, conciliación
  o pago ya aplicado, IVA ya acreditado: reverso + documento/ajuste correcto
  según el caso; si ya se declaró, el contador evalúa complementaria.

## Cierre mensual: checklist

Bloquea (no se salta con override): lote abierto, aprobación pendiente
(incluye extemporáneo sin decidir), requiere revisión, sin fecha/fecha
futura, CFDI cancelado contando, reverso pendiente, cierre fuera de orden,
cerrar dos veces, rol sin permiso, otra empresa.

Advierte (contador cierra con motivo): partidas en tránsito sin conciliar,
diferencia comprobantes vs banco, diferencia contra estado de cuenta,
PPD sin complemento, periodo sin lotes. Lo aceptado queda auditado y el
tránsito se arrastra explicado, no desaparece.

Informa: duplicados excluidos, ajustes extemporáneos aprobados separados.

## Cierre anual de conciliación del ejercicio

Exige diciembre cerrado y ningún mes del año abierto; una sola vez por año.
Bloquea el ejercicio: ya no se abre/captura en ese año. Enero abre con
banco, caja, proveedores, IVA y tránsito arrastrados; gasto acumulado en
cero. Documento del año cerrado: ajuste extemporáneo de ejercicio anterior
en el periodo abierto, aprobación solo del administrador con motivo.

## Reglas de negocio de conciliación de gastos (alcance real)

| Área | Bloquea | Advierte / pide aprobación | Solo informa |
|---|---|---|---|
| CFDI/ticket | Sin fecha, fecha futura/inválida, monto cero/negativo, aritmética que no cuadra (total impreso manda; IVA incluido no se suma; IVA+IEPS se suman; AHORRASTE no es descuento), RFC receptor de otra empresa, CFDI cancelado contando | Extemporáneo, ejercicio anterior, periodo posterior, moneda distinta | Original intacto con SHA-256 junto a datos |
| Deducibilidad/IVA | IVA acreditable en PPD sin pago/complemento no se acredita | No deducible o sin CFDI válido: el contador clasifica y el administrador decide la aprobación; IVA no acreditable separado | Cuenta, centro de costo, categoría, deducible y motivo en exportación |
| PUE/PPD | — | PPD sin complemento: proveedores por pagar + seguimiento; PUE sin pago: revisión | Método/forma de pago, uso CFDI, retenciones ISR/IVA capturadas |
| Duplicados | Exacto (hash/UUID/contenido) fuera de totales | Probable en revisión | Enlace al original, lote/periodo de origen |
| Aprobaciones | Nadie aprueba lo suyo; extemporáneo/reverso los decide solo el administrador con motivo (el contador solicita el reverso); pendiente bloquea cierre y conciliación | Límite de aprobación de la empresa según configuración existente | Aprobador, fecha y motivo en auditoría |
| Caja chica | Gasto sin fondo/saldo negativo se explica antes de cerrar | Fondo fijo: efectivo + comprobantes = fondo; por reponer visible; reposición no duplica gasto | Comprobado/por comprobar/por reponer por fuente y responsable |
| Banco/tarjeta | Periodo cerrado inmutable | Cargos/abonos sin conciliar = tránsito explicado; diferencia vs estado de cuenta | Conciliación formal: inicial + abonos − cargos = final vs estado |
| Conciliación | Duplicado/revisión/extemporáneo pendiente no concilia; lote/periodo cerrado no cambia | Uno a uno, muchos a uno y parcial según montos; diferencia explicada | Puntaje y explicación de cada emparejamiento |
| Anticipos/reembolsos | No se promete módulo que no existe | Se controlan como documento/movimiento clasificado y tránsito hasta aplicar | Responsable y saldo por comprobar |
| Custodia | Original nunca se altera; conversión solo copia temporal | Spot-check y cadena de custodia existentes | Auditoría en español claro: quién, qué, cuándo, motivo |

Fuera de alcance (no prometer): contabilidad general completa, pólizas
oficiales certificadas, balanza/estados financieros, nómina, inventarios,
depreciaciones, determinación fiscal definitiva, certificación SAT/NOM.
El sistema prepara evidencia y saldos operativos; el contador de cada
empresa decide deducibilidad, acreditamiento y complementarias.
Conservación: original + auditoría para el expediente del contador
(en general 5 años según CFF; el contador confirma casos especiales).

## API

- `GET/POST /api/accounting-periods`, `GET /api/accounting-periods/{id}`
  (checklist + saldos), `POST .../{id}/review|close|reopen`.
- `POST /api/accounting-periods/annual-close` `{year, reason}`.
- `POST /api/documents/{id}/reversal`
  `{target_year, target_month, amount_cents, iva_cents, reason, original_adjustment_id}`.
- `GET /api/period-adjustments?target_year=&target_month=`,
  `POST /api/period-adjustments/{id}/approval` `{decision, reason}`.
- Exportación de cierre: `GET /api/export?type=periodo`.
- Errores en español claro: 400 formato, 401 sesión, 403 rol, 404 otra
  empresa/inexistente sin filtrar, 409 cerrado/duplicado/estado, 422 regla
  de negocio. Campos del servidor (tenant, estado, saldos) no se aceptan
  del cliente.

## Casos borde cubiertos

Cerrar dos veces, cerrar sin abrir siguiente (se abre solo), abrir mes
saltado, cerrar con lote abierto, varios extemporáneos de distintos meses,
duplicado ya procesado, ejercicio anterior, fecha futura/sin fecha, pago en
mes distinto a emisión (tránsito/CxP), PUE/PPD/cancelado, IVA ya acreditado
(reverso + complementaria a evaluar), moneda distinta por fuente, monto
cero/negativo, concurrencia cierre vs subida (transacción + candado DB),
Postman manipulando periodo/estado/saldos, otra empresa, rol sin permiso,
saldos negativos visibles, diferencia banco, tránsito que se resuelve meses
después, corrección OCR de fecha tras aprobación (recalcula hallazgo),
reverso parcial/total/de reverso, cierre anual y año cerrado bloqueado.
