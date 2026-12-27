# Piloto real: salida completa, soporte seguro y checklist

Para operar un piloto con un cliente sin prometer de más: esto es
conciliación de gastos con entrega limpia a contabilidad. **No es
contabilidad general, ERP, declaración, certificación SAT/NOM ni un SaaS
público.** La clasificación y la póliza de entrega las confirma el contador
del cliente contra su catálogo.

## Quién puede

Solo **administrador y contador** (el contador concilia, cierra y exporta;
no decide aprobaciones ni firma la revisión de muestra). Digitalizador,
aprobador y lectura no ven el menú **Piloto y salida** y la API les responde
403 en español con el intento en auditoría. La empresa siempre sale del
token: un paquete nunca trae datos de otra empresa, y un lote ajeno responde
«no encontrado» sin filtrar si existe.

## Paquete de salida (salida fácil)

En **Piloto y salida → Paquete de salida empresa completa (ZIP)**, o por lote
en **Lotes → detalle del lote → Paquete de salida del lote (ZIP)**.

El ZIP trae:

- `originales/comprobantes/` y `originales/estados-cuenta/`: archivos
  intactos, verificados por SHA-256 contra la custodia antes de incluirlos.
  Si un original falta o su huella no coincide, **no** se entrega como
  íntegro: va en el manifiesto con motivo y el paquete se marca incompleto.
- `datos/`: comprobantes (todos, cuenten o no, con motivo y ruta de su
  original), movimientos, conciliación, clasificación contable, pendientes,
  diferencias, cierre de periodo, manifiesto de exportación, empresa y
  usuarios **sin contraseñas ni secretos MFA**, fuentes, lotes, auditoría
  reciente (5,000 registros; si hay más, el manifiesto lo dice) y checklist.
  CSV en todo; Excel además en comprobantes, movimientos, conciliación y
  clasificación.
- `manifiesto.json` / `manifiesto.csv`: cada archivo con bytes y SHA-256, y
  cada excluido con motivo. Excluido de totales (cancelado, duplicado,
  rechazado, en revisión, extemporáneo pendiente) no es borrado: sus datos
  y, si existe, su original van en el paquete; solo no suma.
- `SHA256SUMS.txt`: huellas de todo el ZIP excepto de sí mismo. Verificación:
  descomprime y corre `shasum -a 256 -c SHA256SUMS.txt` dentro de la carpeta.
- `LEEME-salida.txt`, `diagnostico.txt/json` y checklist.

**Límites (sin truncar en silencio):** 10,000 comprobantes, 5,000 originales,
200 MB de originales y 32 MB por archivo. Si se superan, la descarga se
rechaza con el motivo y la salida es exportar **por lote**. Cada descarga
—y cada intento rechazado— queda en auditoría.

El paquete es la salida del cliente: con CSV/Excel y originales puede seguir
en su sistema contable o con otro proveedor sin pedir los datos. **No** es un
respaldo restaurable: el respaldo válido sigue siendo base de datos +
originales con prueba de restauración aislada (ver
`docs/respaldo-restauracion.md`).

## Diagnóstico seguro para soporte

**Piloto y salida → Diagnóstico seguro para soporte (TXT)** (o
`GET /api/pilot/diagnostics`). Trae conteos (comprobantes, revisión,
duplicados, cancelados, sin conciliar, usuarios por rol) e interruptores
sí/no (ambiente, demo, SAT, HTTPS, lectura IA configurada, respaldo externo
configurado, registro público, MFA requerido). **Nunca** contraseñas, tokens,
rutas del servidor, URLs internas ni valores de `.env`. Para soporte manda
este archivo y la captura de la pantalla exacta; nunca tu `.env`.

## Checklist del piloto

**Piloto y salida** calcula el estado con los datos de hoy: empresa y
administrador, fuentes, lote, comprobantes, revisión/aprobaciones, estado de
cuenta, conciliación, cierre, respaldo probado, salida probada y diagnóstico.
«Revisar» es lo que el sistema no puede comprobar solo (respaldo externo,
demo activa en local/test, SAT apagado). Antes de cobrar un piloto:

1. Empresa del cliente separada de la Empresa Demo; demo solo local/test.
2. Administrador activo (nadie aprueba lo suyo) y roles mínimos por persona.
3. Banco/caja con saldo inicial y lote del periodo.
4. Un mes real conciliado o con diferencias explicadas; cierre con motivo.
5. Respaldo completo + restauración aislada probada, copia fuera de la máquina.
6. Paquete de salida descargado, descomprimido y huellas verificadas.
7. Acordado por escrito qué no es: no ERP, no declaraciones, SAT solo si se
   activa el interruptor por cliente.

## API

- `GET /api/pilot/package` — ZIP empresa completa; `?batch_id=` para un lote.
- `GET /api/pilot/diagnostics` — JSON; `?format=txt` descarga.
- `GET /api/pilot/checklist` — puntos con estado/detalle/acción.

Todas solo admin/contador, con límite de peticiones; el paquete además una
descarga a la vez por usuario.
