# Hoja de piloto pagado (acotado) — Expense Reconciler

> No es sistema contable ni ERP. No genera pólizas oficiales, balanza, DIOT ni declaraciones. No hay certificación SAT/NOM ni promesa de cero errores.

## 1) Datos
- Cliente: ___  RFC: ___  Periodo piloto: ___  Fecha inicio/fin: ___
- Responsable cliente (contador/operación): ___
- Responsable técnico: ___  Rama/commit: ___

## 2) Alcance (incluido)
- Un tenant/empresa, un periodo, usuarios/roles acordados.
- Ingesta de comprobantes (foto/PDF/XML) con original intacto + SHA-256.
- Extracción IA/OCR **propuesta**; validación backend (aritmética/fiscal/fondos) decide.
- Conciliación contra estado de cuenta del periodo.
- Exportación “paquete limpio” para contabilidad (CSV/XLSX/manifiesto) de lo validado/aprobado.
- Cierre de periodo, auditoría y respaldo/restauración probada (aislada).

## 3) Exclusiones explícitas (no incluido)
- No ERP/contabilidad general/pólizas oficiales/balanza/DIOT/declaraciones.
- No certificación SAT, no “cero errores”, no deducibilidad automática garantizada.
- No SaaS público multi-cliente abierto; piloto controlado.
- Pagos parciales/cargos partidos N-a-1 (`allocated_cents`): **soportado en código/migración; pendiente validación en vivo** en el flujo real del piloto (asignación parcial, completar saldo, totales/exportación).
- Sin correo/WhatsApp automático; recordatorios solo en app.

## 4) Línea base previa del prospecto (medir antes de iniciar)
- Volumen mensual: ___ comprobantes, ___ movimientos bancarios.
- Tiempo actual de captura+conciliación: ___ horas/mes.
- % errores/retrabajos actuales (estimado por cliente): ___
- Herramienta actual: Excel / sistema contable / otro: ___

## 5) Criterios pasa/no pasa
- [ ] 100% casos P0 fiscales dorados en verde (ver `docs/validacion-fiscal-golden-cases.md`), revisados por contador.
- [ ] 0 mezcla cross-tenant en pruebas; roles/403 auditado.
- [ ] Backup + restore aislado probado con conteos/hash iguales (evidencia).
- [ ] Paquete exportado cuadra totales (manifiesto) y solo incluye validado/aprobado.
- [ ] Línea base de lectura OCR medida por tipo (ver `docs/medicion-lectura-ocr.md`); límites declarados.
- [ ] Cierre del periodo aceptado por contador del cliente.

## 6) Botón de pánico / escalamiento (caso fiscal no cubierto)
1. **Detener**: no aprobar ni exportar como válido; dejar en “Requiere revisión”.
2. **Preservar evidencia**: original intacto + hash + captura de pantalla + `request-id`/auditoría.
3. **Escalar** a contador responsable del cliente con el original y el motivo.
4. **Registrar**: folio de incidencia, decisión del contador, corrección/reverso (nunca borrar historial).
5. **Si hay riesgo de dato/seguridad**: suspender operación del piloto, restaurar desde respaldo verificado, notificar por escrito.

## 7) Entregables y aceptación
- Matriz de evidencia (probado en vivo / en archivos / pendiente) firmada.
- Reporte de métricas: lectura correcta %, auto-conciliación %, excepciones, horas ahorradas.
- Paquete ZIP de salida + manifiesto de control.
- Acta de aceptación o lista de pendientes con fecha.
