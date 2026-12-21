# QA Postman — expense-reconciler-go

- `expense-reconciler-go.postman_collection.json`: importar en Postman (Collection v2.1).
- Matriz completa con esperado/real: `../qa-postman-casos-borde.md`.

Antes de correr: llenar variables (`baseUrl` http://localhost:8083, tokens por rol,
`batchId` lote diciembre 2026 abierto, `closedBatchId`, `receiverRfc`, `futureDate` = mañana).
Correr por carpetas en orden, no todo el Runner: hay dependencias de secuencia,
archivos que se seleccionan a mano en los upload, y la reapertura del lote cerrado va al final.
Cada request trae `pm.test` de status esperado y de «sin 500».
