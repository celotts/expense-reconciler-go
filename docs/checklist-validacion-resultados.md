# Checklist de evidencia — validación profesional
Solo local / Empresa Demo. No certifica cero errores.

Fecha / rama / commit:
Comando ejecutado:
Volumen datos demo:
Disco libre antes/después:
Tamaño BD antes/después:
Capturas/salidas guardadas:

## Puertas de salida

| Fase | Prueba | Criterio pasa | Resultado | Evidencia | Ajuste/retest |
|---|---|---|---|---|---|
| 0 | go test + make up + demo-reset | todo ok; banco $66,591 caja $4,330 |  |  |  |
| 1 | Origen anticipo $1,500 vs $1,000 | Requiere revisión, pendiente, sin fondos |  |  |  |
| 1 | Duplicado/extemporáneo/reverso/cierre | fuera totales, separado, sin autoaprobación, bloqueos claros |  |  |  |
| 2 | API campos vacíos/errores | 400/401/403/404/405/409/413/415/422 sin 500 ni SQL |  |  |  |
| 3 | Auth/tenant/roles/IDOR | otra empresa 404, rol denegado, auditoría |  |  |  |
| 3 | Demo fuera de local | sin credenciales demo, cuenta inactiva, registro cerrado |  |  |  |
| 4 | Bank CSV/PDF + export | no duplica, diferencia explicada, export cuadra |  |  |  |
| 5 | Volumen 1k→10k | listas p95 <500ms, tablero/cierre p95 <1s, 0 5xx |  |  |  |
| 6 | Carga 1→5→10 usuarios | p95 estable, 0 5xx, memoria baja |  |  |  |
| 6 | Concurrencia | un original, una conciliación, cierre sin a medias |  |  |  |
| 7 | Upload/OCR/disco | original intacto, temp borrado, crecimiento medido |  |  |  |
| 8 | Backup/restore | restore probado, conteos/saldos iguales |  |  |  |

## Métricas carga/volumen

| Fase | Usuarios/volumen | p95 | p99 | req/s | 5xx | CPU/mem | Resultado | Ajuste |
|---|---:|---:|---:|---:|---:|---|---|---|
| Lectura | 1 | | | | | | | |
| Lectura | 5 | | | | | | | |
| Lectura | 10 | | | | | | | |
| Lectura | 25 solo si limpio | | | | | | | |
| BD | 1k | | | | | | | |
| BD | 10k | | | | | | | |
| BD | 50k solo si limpio | | | | | | | |
| Upload/OCR | 10 | | | | | | | |
| Upload/OCR | 50 | | | | | | | |

Seguridad: auth / tenant / IDOR / roles / SQLi / XSS / CSRF-CORS / rate limit / headers / secretos / dependencias / archivos.
Volumen se mide con 1 usuario (1k→10k); escalabilidad después, usuarios 1→5→10 sobre volumen fijo 10k.

## Hallazgos borde / colapso / ataques
Ver `MATRIZ-BORDE-COLAPSO-ATAQUES.md` (B01-B15, S01-S15, C01-C08, L01-L08).

| ID | Severidad | Esperado | Obtenido | Evidencia sin secretos | Corrección | Retest |
|---|---|---|---|---|---|---|
|  | Crítica/Alta/Media/Baja |  |  |  |  |  |
|  | Crítica/Alta/Media/Baja |  |  |  |  |  |
|  | Crítica/Alta/Media/Baja |  |  |  |  |  |

Detener si: mezcla empresas, doble suma, secreto filtrado, 5xx >1% o 10 seguidos, disco libre <20 GB o caída >2 GB/fase, CPU >85% por 2 min, memoria sin bajar tras parar.
Limpieza demo confirmada:
Decisión: demo / piloto controlado / no salir todavía:
