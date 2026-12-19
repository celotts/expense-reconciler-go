# Detección de ataques maliciosos

Expense Reconciler detecta y registra señales de ataque en la API. El detector **observa**: el bloqueo lo siguen haciendo autenticación, roles, validación de campos/archivos y límite de peticiones. Una petición legítima no se bloquea solo por parecerse a un patrón; queda registrada para revisión.

## Qué detecta

| Evento | Severidad | Cuándo |
|---|---|---|
| `login_fallido` | media | Login rechazado. Si la cuenta existe, además queda en auditoría de su empresa. |
| `token_invalido` | alta | Token alterado, vencido o sesión revocada. |
| `sesion_invalida` | media | Refresh inválido, vencido o ya rotado. |
| `acceso_sin_sesion` | baja | API sin sesión. |
| `rol_denegado` | media | Usuario autenticado sin permiso de rol (403). |
| `posible_idor` | media | Recurso inexistente o de otra empresa: 404 genérico, sin revelar cuál. |
| `patron_inyeccion_sql` | alta | Patrón parecido a SQLi en ruta/query. No se ejecuta como SQL. |
| `patron_xss` | alta | Patrón parecido a XSS en ruta/query. Se trata como texto. |
| `patron_ruta_prohibida` | alta | `../`, `.env` o rutas de sistema. |
| `payload_malformado` | media | JSON roto, campos no permitidos o tipos incorrectos (400). |
| `payload_enorme` | alta | Petición o archivo sobre el límite (413). |
| `tipo_contenido_rechazado` | media | Content-Type no permitido (415). |
| `archivo_rechazado` | media | Subida/importación rechazada por formato, tamaño o contenido. |
| `limite_peticiones` | alta | Rate limit alcanzado: respuesta 429. |
| `metodo_no_permitido` | baja | Método HTTP no permitido (405). |
| `error_interno` | alta | Respuesta 500: revisar log del servidor. |

## Dónde se ve

- **Auditoría** (contador/admin): sección «Eventos de seguridad detectados» con severidad en español, ruta, respuesta HTTP, IP, veces y hora. Admin además ve intentos sin sesión; contador solo los de su empresa.
- **Auditoría persistente**: eventos con empresa conocida quedan como `seguridad_<evento>` en la cadena de auditoría, salvo login fallido y rol denegado que ya se auditan por su propio camino.
- **Log del servidor**: una línea estructurada `security_event {json}` por evento nuevo, para alertas locales o monitoreo externo.

## Privacidad y límites

- Nunca se guardan contraseñas, tokens, cuerpo de la petición, query cruda ni secretos. El patrón se nombra; el valor que lo disparó no se copia.
- Memoria acotada: últimos 300 eventos. Repeticiones iguales en 2 minutos suman contador en vez de crear registros, para no llenar disco ni log durante un ataque.
- Los eventos recientes viven en memoria: al reiniciar el servidor se pierde esa lista, pero la auditoría persistente de empresa y el log quedan.
- Esto no sustituye monitoreo externo, WAF, HTTPS ni respaldo: en producción, enviar el log `security_event` a un monitor y alertar por severidad alta.

## Probarlo

```bash
cd ~/develop/go/expense-reconciler-go && gofmt -w test internal && go test ./... && make up && make demo-reset && CONFIRM_LOCAL_DEMO=si python3 scripts/api-casos-borde.py && CONFIRM_LOCAL_DEMO=si python3 scripts/ataque-local-demo.py
```

Después entrar como Admin Demo → **Auditoría** y revisar «Eventos de seguridad detectados».
