# Guion demo 10 minutos — expense-reconciler-go

Probado en vivo el 2026-12-18 con Empresa Demo. Antes de mostrar:
`make up && make demo-reset`, recarga fuerte (Cmd+Shift+R) en
http://localhost:8083, cerrar sesión de la empresa real y entrar con
«Usar credenciales demo». Debe decir Empresa Demo SA de CV.

1. **Tablero banco y caja (1 min).** Banco $66,591.00, comprobado
   $2,410, cargos sin comprobante $1,249. Caja chica: fondo $5,000,
   efectivo esperado $4,330, comprobado $470, por comprobar $200,
   por reponer $470. Frase: «cada peso tiene fuente, comprobante o
   excepción abierta».
2. **Comprobantes (2 min).** Originales 7, Ver duplicados 1, total en
   lista sin duplicados $3,260. El duplicado no está en la tabla
   principal; su original lleva la marca. En Ver duplicados: motivo,
   original enlazado, Ver hallazgos y «Marcar: no es duplicado» con
   motivo obligatorio; lo decide solo el administrador.
3. **Extemporáneo (1 min).** Ticket de noviembre en lote de diciembre:
   no se mete en silencio ni reescribe noviembre; queda extemporáneo
   esperando aprobación solo del administrador y entra como ajuste separado.
4. **Movimientos (1 min).** Estado de cuenta CSV o PDF; cargos
   conciliados y dos sin conciliar (gasolinera $250 y no identificado
   $999) que suman los $1,249 sin comprobante del tablero. El saldo
   baja renglón por renglón, también el mismo día.
5. **Conciliación (2 min).** Formal: $50,000 + $20,000 − $3,409 =
   $66,591, diferencia contra estado $0.00, tránsito explicado.
   Aceptar la sugerencia Gasolinera $250 (90% de coincidencia).
6. **Detalle y reverso (2 min).** Proveedor Demo: datos básicos,
   Datos avanzados plegado, original intacto al lado. Crear reverso
   con motivo; en Cierre queda pendiente y quien lo pidió no puede
   aprobarlo.
7. **Cierre de conciliación (1 min).** Diciembre 2026 abierto,
   revisión antes de cerrar con bloqueos claros, saldos inicial +
   movimientos + ajustes = final y arrastre al mes siguiente.

## Qué no prometer

- No es contabilidad general ni ERP: entrega información limpia al
  contador o sistema contable externo. Sin pólizas oficiales,
  balanza, nómina ni declaraciones.
- No «cumple SAT», no deduce automáticamente, IVA no garantizado:
  la deducibilidad final la decide el contador del cliente.
- Sin exactitud de lectura garantizada (92–95%): la IA propone y el
  sistema valida aritmética; lo que no cuadra queda en revisión con
  el original al lado.
- SAT/MFA/HTTPS/respaldo están construidos pero apagados; se activan
  por cliente en configuración, no con un botón en pantalla.
- Anticipos/préstamos internos y tarjetas: control por fuente y
  tránsito hoy; módulo propio de viáticos todavía no.


## Origen del dinero (añadido)

Al subir, capturar o corregir un comprobante se elige de dónde salió el
dinero: banco, caja chica, tarjeta, efectivo empleado/reembolso o
anticipo/préstamo interno. El selector muestra el saldo disponible vivo
del backend. Caja, anticipo y tarjeta con límite no aprueban en silencio
si no alcanza: queda en revisión con motivo. Banco no inventa bloqueo:
exige movimiento y conciliación. Efectivo empleado crea por reembolsar.
En la demo, banco sigue en $66,591.00 y caja en $4,330.00 / por reponer
$470.00; tarjeta, efectivo de Ana y anticipo de Luis aparecen en
Fuentes/Tablero para mostrar el selector.
