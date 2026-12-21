# Origen del dinero y saldos vivos

Cada comprobante guarda `funding_source_id`: de dónde salió el dinero.
Si no se elige, manda la fuente del lote. Tipos: `banco`, `caja_chica`,
`tarjeta`, `efectivo_empleado`, `anticipo` (préstamo interno).

Regla de oro: cada peso tiene una fuente, un responsable, un comprobante
o una excepción abierta, y un saldo derivado de movimientos. El saldo no
se captura a mano: solo saldo inicial, fondo fijo de caja y límite de
tarjeta son datos de alta.

## Saldo vivo por fuente (backend)

- Banco: inicial + entradas − cargos = saldo. Comprobado no resta otra
  vez; cargos sin comprobante y comprobantes sin cargo son tránsito.
- Caja chica: fondo fijo − comprobado − por comprobar = efectivo
  disponible/esperado. Por reponer = comprobado aprobado.
- Tarjeta: por pagar = inicial + cargos − pagos + comprobantes aún sin
  cargo. Disponible = límite − por pagar, solo si el límite se capturó.
- Efectivo empleado: comprobado aprobado = por reembolsar a esa persona;
  no baja del banco hasta reembolsar.
- Anticipo/préstamo interno: entregado − comprobado − por comprobar =
  saldo por comprobar del responsable. No es gasto al entregarse.

## Validación al guardar (API, no solo pantalla)

- Caja, anticipo y tarjeta con límite: si el total supera el disponible,
  el comprobante queda en **Requiere revisión** con motivo y montos; no
  se aprueba en silencio ni por aprobación manual hasta resolverlo.
- Banco: no se inventa un bloqueo de fondos; el cargo ya salió y debe
  existir movimiento y conciliación. Sin cargo queda en tránsito.
- Efectivo empleado: no bloquea; crea por reembolsar.
- Fuente inactiva, de otra empresa o moneda distinta: no entra en
  silencio. Anticipo/efectivo son de una persona responsable.
- Solo banco/tarjeta de la misma fuente del lote se concilia contra un
  movimiento; caja/efectivo/anticipo se controlan por saldo.

La migración `000014` es aditiva y rellena el origen desde el lote.
