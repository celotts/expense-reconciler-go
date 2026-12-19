#!/usr/bin/env python3
"""Sonda borde/ataque segura: solo localhost:8083 / Empresa Demo.
No crea datos válidos, no imprime credenciales/token, payload <=2MiB,
login falso máximo 10 intentos. Detiene tras 10 respuestas 5xx.
Uso: CONFIRM_LOCAL_DEMO=si python3 scripts/ataque-local-demo.py
Opcional autenticado: DEMO_EMAIL=... DEMO_PASSWORD=... en entorno.
"""
import base64, json, os, sys, urllib.error, urllib.request

BASE = os.environ.get("BASE_URL", "http://localhost:8083")
if BASE not in ("http://localhost:8083", "http://127.0.0.1:8083"):
    sys.exit("ABORTA: solo localhost:8083")
if os.environ.get("CONFIRM_LOCAL_DEMO") != "si":
    sys.exit("ABORTA: define CONFIRM_LOCAL_DEMO=si tras confirmar Empresa Demo")

failures, server_errors = [], 0

def req(name, path, method="GET", token=None, body=None, raw=None,
        expect=(), headers=None, ctype="application/json"):
    global server_errors
    if server_errors >= 10:
        print("DETENIDO: 10 respuestas 5xx"); return None, {}
    data = raw if raw is not None else (json.dumps(body).encode() if body is not None else None)
    if data and len(data) > 2 * 1024 * 1024:
        sys.exit("ABORTA: payload sonda >2MiB")
    r = urllib.request.Request(BASE + path, data=data, method=method)
    if ctype: r.add_header("Content-Type", ctype)
    if token: r.add_header("Authorization", "Bearer " + token)
    for k, v in (headers or {}).items(): r.add_header(k, v)
    try:
        with urllib.request.urlopen(r, timeout=10) as resp:
            payload, code, hdrs = resp.read(200000), resp.status, resp.headers
    except urllib.error.HTTPError as e:
        payload, code, hdrs = e.read(200000), e.code, e.headers
    except Exception as e:
        failures.append(name); print(f"NO PASA {name}: sin respuesta ({type(e).__name__})")
        return None, {}
    if code >= 500: server_errors += 1
    text = payload.decode("utf-8", "replace")
    leak = any(s in text.lower() for s in ("select ", "pgx", "stack trace", "jwt_secret", "postgres_password"))
    ok = (not expect or code in expect) and code < 500 and not leak
    print(f"{'PASA' if ok else 'NO PASA'} {name}: HTTP {code} esperado={expect or 'sin 5xx'}")
    if not ok: failures.append(name)
    try: return code, json.loads(text) if text else {}
    except Exception: return code, {"_headers": dict(hdrs)}

def b64(obj): return base64.urlsafe_b64encode(json.dumps(obj).encode()).decode().rstrip("=")
fake_jwt = f"{b64({'alg':'none','typ':'JWT'})}.{b64({'tenant_id':'STRESS-otra','role':'admin'})}."

_, public_config = req("config publica", "/api/public-config", expect=(200,))
req("sin token", "/api/me", expect=(401,))
req("jwt alg none tenant falso", "/api/me", token=fake_jwt, expect=(401, 403))
req("jwt basura", "/api/me", token="STRESS.no.es.jwt", expect=(401, 403))
req("idor sin token", "/api/documents/STRESS-otra-empresa", expect=(401, 404))
req("path traversal id", "/api/documents/..%2F..%2F.env", expect=(400, 401, 404))
req("metodo delete", "/api/documents/STRESS-x", method="DELETE", expect=(401, 404, 405))
req("json roto", "/api/documents/manual", method="POST", raw=b"{", expect=(400, 401, 404, 415, 422))
req("campos vacios", "/api/documents/manual", method="POST", body={}, expect=(400, 401, 404, 422))
req("tipos erroneos", "/api/documents/manual", method="POST",
    body={"total_cents": "1e309", "issued_at": "2026-02-30", "currency": "XXX"},
    expect=(400, 401, 404, 422))
req("campos servidor manipulados", "/api/documents/manual", method="POST",
    body={"tenant_id": "STRESS-otra", "status": "validado", "approval_status": "aprobado"},
    expect=(400, 401, 404, 422))
req("json anidado", "/api/documents/manual", method="POST",
    raw=(b'{"x":' * 100 + b'1' + b'}' * 100), expect=(400, 401, 404, 413, 422))
req("payload 1MiB invalido", "/api/documents/manual", method="POST",
    raw=b'{"x":"' + b'A' * (1024 * 1024) + b'"}', expect=(400, 401, 404, 413, 422))
req("content type confuso", "/api/documents/manual", method="POST", raw=b"{}",
    ctype="text/plain", expect=(400, 401, 404, 415, 422))
req("cors origen falso", "/api/me", headers={"Origin": "https://STRESS.invalid"}, expect=(401, 403))
# Brute force acotado: usuario falso, 10 intentos, busca rate limit sin enumerar.
codes = []
for i in range(10):
    code, _ = req(f"login falso {i+1}/10", "/api/auth/login", method="POST",
                  body={"email": "stress-no-existe@demo.local", "password": "STRESS-falsa"},
                  expect=(400, 401, 403, 404, 422, 429))
    codes.append(code)
print("Rate limit login:", "PASA 429 observado" if 429 in codes else "REVISAR no hubo 429 en 10 intentos")

email = os.environ.get("DEMO_EMAIL") or (public_config.get("demo_email") if isinstance(public_config, dict) else None)
password = os.environ.get("DEMO_PASSWORD") or (public_config.get("demo_password") if isinstance(public_config, dict) else None)
if email and password:
    _, payload = req("login demo", "/api/auth/login", method="POST",
                     body={"email": email, "password": password}, expect=(200,))
    token = (payload.get("token") or payload.get("access_token")) if isinstance(payload, dict) else None
    if not token:
        failures.append("login demo sin token"); print("NO PASA login demo sin token")
    else:
        req("idor con token", "/api/documents/STRESS-otra-empresa", token=token, expect=(404,))
        req("sqli busqueda", "/api/documents?search=%27%20OR%201%3D1--", token=token, expect=(200, 400, 422))
        req("xss busqueda", "/api/documents?search=%3Cscript%3Ealert(1)%3C/script%3E", token=token, expect=(200, 400, 422))
        req("paginacion extrema", "/api/documents?page=999999&limit=100000", token=token, expect=(200, 400, 422))
        req("orden inyeccion", "/api/documents?sort=total%3BDROP%20TABLE%20documents", token=token, expect=(200, 400, 422))
        _, sec = req("eventos seguridad detectados", "/api/security-events", token=token, expect=(200,))
        sec_text = json.dumps(sec).lower() if isinstance(sec, dict) else ""
        detecta = any(s in sec_text for s in ("posible_idor", "patron_inyeccion_sql", "patron_xss", "token_invalido", "login_fallido"))
        print("Detección de ataques:", "PASA eventos registrados" if detecta else "NO PASA sin eventos de seguridad")
        if not detecta: failures.append("deteccion de ataques")
else:
    print("OMITIDO autenticado: define DEMO_EMAIL/DEMO_PASSWORD en entorno")

print("RESULTADO:", "PASA" if not failures else f"NO PASA ({len(failures)}): {', '.join(failures)}")
sys.exit(1 if failures else 0)
