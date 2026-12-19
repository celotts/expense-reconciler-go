# Pruebas

Organización espejo del proyecto: cada prueba vive bajo `test/` en la misma
ruta relativa que el paquete que prueba, como paquete externo `*_test`
(caja negra, solo API exportada).

```text
test/
  configs/                                  -> configs
  internal/application/auth/                -> internal/application/auth
  internal/application/reconciliation/      -> internal/application/reconciliation
  internal/domain/reconciliation/           -> internal/domain/reconciliation
  internal/domain/shared/                   -> internal/domain/shared
  internal/infrastructure/ai/               -> internal/infrastructure/ai
  internal/infrastructure/http/handlers/    -> internal/infrastructure/http/handlers
  internal/infrastructure/http/middleware/  -> internal/infrastructure/http/middleware
  internal/infrastructure/sat/              -> internal/infrastructure/sat
  internal/infrastructure/security/         -> internal/infrastructure/security
  integration/                              -> flujo completo HTTP + PostgreSQL
```

Reglas:

- Prueba nueva: mismo espejo y paquete `*_test`; importa el paquete de
  producción y califica sus símbolos (`reconciliation.Document`).
- Helpers/fakes compartidos por pruebas del mismo paquete destino viven en
  ese mismo directorio (p. ej. `fakeRepo` en
  `test/internal/application/reconciliation/`). Solo si dos paquetes destino
  distintos necesitan el mismo helper se crea `test/helpers/<tema>/`.
- Ningún `*_test.go` junto al código de producción.
- Excepción documentada: tres archivos `exports_for_tests.go` en producción
  (`internal/application/reconciliation`,
  `internal/infrastructure/http/handlers`, `internal/infrastructure/ai`)
  exponen envolturas mínimas sin lógica nueva (`Finalize`,
  `ParseBankPDFText`, `MagicMatches`, `EnrichDocuments`,
  `DocumentsSummary`, `ParseInvoiceText`) para que las pruebas caja negra
  alcancen funciones privadas sin debilitarlas. No usarlas desde código de
  producción nuevo; si una envoltura crece, mejor exportar la función real
  con nombre de dominio.

Comandos:

```bash
go test ./...                 # todo, producción + test/
go test ./test/...            # solo pruebas
make test                     # igual que go test ./...
go test -coverpkg=./... ./test/...   # cobertura de producción desde test/
```

Nota: `go test ./internal/...` ya no corre estas pruebas porque viven en
`test/`; usa `./...` o `./test/...`.
