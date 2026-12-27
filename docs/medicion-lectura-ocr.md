# Medición de lectura OCR/IA por tipo de comprobante

Objetivo: medir % de lectura real (no estimado) antes de prometer precisión.

## Alcance
- Tipos: `ticket_foto`, `factura_pdf_texto`, `factura_pdf_escaneada`, `cfdi_xml`.
- Campos medidos por documento: `issuer_rfc`, `issuer_name`, `issued_at`, `subtotal`, `tax`, `total`, `folio/uuid`, `currency`.
- Denominador: campos esperados con valor legible en el original (no contar campos que el original no trae).

## Fórmula
- Campo correcto = valor extraído coincide con el original (monto: diferencia <= $0.01; texto/RFC/UUID: igualdad normalizada; fecha: mismo día).
- `% lectura campo` = correctos / esperados * 100.
- `% lectura documento` = campos correctos / campos esperados * 100.
- `% auto-validable` = documentos que quedaron `validado` sin corrección humana / total.
- `% requiere revisión` = documentos en `requiere_revision` / total.

## Protocolo (reproducible)
1. Preparar lote de prueba con originales reales/anonimizados por tipo (mínimo 20 por tipo; anotar origen).
2. Correr ingesta en ambiente local/test (Empresa Demo o tenant de prueba, nunca datos reales de cliente).
3. Capturar resultado por campo en CSV (plantilla: `docs/qa-postman/lectura-golden-template.csv`).
4. Calcular % por tipo y global; registrar fecha, rama, commit, modelo (`OLLAMA_URL`/`OLLAMA_MODEL`) o “off”.
5. Revisar una muestra con contador cuando afecte total/impuestos/RFC/UUID.

## Criterio de salida
- Línea base medida y guardada en este repo (CSV llenado + fecha).
- No prometer 85/92/95% sin línea base medida.
- Si un tipo queda < 85%, se declara límite del piloto para ese tipo.

## Comando base (local/test, sin datos reales)
```bash
# 1) Levantar y sembrar demo (solo local/test)
make up && make demo-reset
# 2) Abrir http://localhost:8083 (Cmd+Shift+R), subir lote de prueba por tipo.
# 3) Registrar por campo en docs/qa-postman/lectura-golden-template.csv y calcular %.
# 4) Verificar request-id/logs si hay error: cabecera X-Request-Id.
```

## Estado
- Probado en vivo: pendiente (falta corrida de Carlos con lote real/anonimizado).
- En archivos: este protocolo + plantilla CSV + comando base.
