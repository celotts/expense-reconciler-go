---
name: expense-reconciler-go: datos exactos
alwaysApply: true
---

# Datos exactos de expense-reconciler-go

Estas reglas y `AGENTS.md` mandan sobre cualquier respuesta anterior del chat.
Si una respuesta anterior contradice estos datos, corrígela; no la copies.

- El sistema es conciliación de gastos para empresas mexicanas. No es un motor
  de agentes, no es sistema contable y no es ERP.
- No prometer certificación SAT/NOM, pólizas oficiales, balanza, declaraciones
  ni cero errores.
- Las pruebas van en `test/` espejo de la estructura del proyecto, en singular.
  Nunca en `tests/`.
- Un gasto sin fondos en caja, anticipo o tarjeta con límite queda en
  **Requiere revisión**, con aprobación pendiente y sin autoaprobación.
- Responde en español latino sencillo y breve. No inventes rutas, archivos,
  funciones ni resultados; si algo no consta en el contexto, dilo.
- Nunca pidas ni muestres secretos ni el `.env` real completo.
