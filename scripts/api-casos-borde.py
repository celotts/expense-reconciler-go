#!/usr/bin/env python3
"""Sonda API segura: solo localhost:8083 / Empresa Demo.
No imprime credenciales ni token. No crea datos válidos: usa GET,
IDs falsos, método no permitido y JSON inválido/vacío esperado rechazado.
Uso:
  CONFIRM_LOCAL_DEMO=si python3 scripts/api-casos-borde.py
  CONFIRM_LOCAL_DEMO=si DEMO_EMAIL=... DEMO_PASSWORD=... python3 scripts/api-casos-borde.py
"""
import json, os, sys, urllib.error, urllib.request

BASE = os.environ.get("BASE_URL", "http://localhost:8083")
if BASE not in ("http://localhost:8083", "http://127.0.0.1:8083"):
    sys.exit("ABORTA: solo localhost:8083")
if os.environ.get("CONFIRM_LOCAL_DEMO") != "si":
    sys.exit("ABORTA: define CONFIRM_LOCAL_DEMO=si tras confirmar Empresa Demo")

failures = []

def req(name, path, method="GET", token=None, body=None, raw=None, expect=()):
    data = raw
    if body is not None:
        data = json.dumps(body).encode()
    r = urllib.request.Request(BASE + path, data=data, method=method)
    r.add_header("Content-Type", "application/json")
    if token:
        r.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(r, timeout=10) as resp:
            payload = resp.read(200000)
            code, headers = resp.status, resp.headers
    except urllib.error.HTTPError as e:
        payload = e.read(200000)
        code, headers = e.code, e.headers
    except Exception as e:
        failures.append(name)
        print(f"NO PASA {name}: sin respuesta ({type(e).__name__})")
        return None, {}
    text = payload.decode("utf-8", "replace")
    # En local, /api/public-config entrega demo_password a propósito para
    # el acceso demo; no es fuga. Cualquier otra contraseña sí lo es.
    leak_text = text.lower().replace('"demo_password"', '""') if path == "/api/public-config" else text.lower()
    leak = any(s in leak_text for s in ("select ", "pgx", "stack", "jwt_secret", "password"))
    ok = (not expect or code in expect) and code < 500 and not leak
    print(f"{'PASA' if ok else 'NO PASA'} {name}: HTTP {code} esperado={expect or 'sin 5xx'}")
    if not ok:
        failures.append(name)
    try:
        return code, json.loads(text) if text else {}
    except Exception:
        return code, {"_headers": dict(headers)}

_, public_config = req("config publica demo local", "/api/public-config", expect=(200,))
req("sin token me", "/api/me", expect=(401,))
req("token alterado me", "/api/me", token="token-alterado", expect=(401, 403))
req("id falso sin token", "/api/documents/STRESS-no-existe", expect=(401, 404))
req("metodo no permitido", "/api/documents/STRESS-no-existe", method="DELETE", expect=(401, 404, 405))
req("json invalido", "/api/documents/manual", method="POST", raw=b"{", expect=(400, 401, 404, 415, 422))
req("campos vacios", "/api/documents/manual", method="POST", body={}, expect=(400, 401, 404, 422))

email = os.environ.get("DEMO_EMAIL") or (public_config.get("demo_email") if isinstance(public_config, dict) else None)
password = os.environ.get("DEMO_PASSWORD") or (public_config.get("demo_password") if isinstance(public_config, dict) else None)
if email and password:
    code, payload = req("login demo", "/api/auth/login", method="POST",
                        body={"email": email, "password": password}, expect=(200,))
    token = payload.get("token") or payload.get("access_token") if isinstance(payload, dict) else None
    if not token:
        failures.append("login demo sin token")
        print("NO PASA login demo: respuesta sin token; confirma contrato API")
    else:
        for name, path in [("me demo", "/api/me"), ("tablero demo", "/api/board"),
                           ("periodos demo", "/api/accounting-periods")]:
            req(name, path, token=token, expect=(200,))
        req("idor id falso con token", "/api/documents/STRESS-no-existe", token=token, expect=(404,))
        req("sql injection busqueda", "/api/documents?search=%27%20OR%201%3D1--", token=token, expect=(200, 400, 404, 422))
        req("xss busqueda", "/api/documents?search=%3Cscript%3Ealert(1)%3C/script%3E", token=token, expect=(200, 400, 404, 422))
else:
    print("OMITIDO login demo: define DEMO_EMAIL y DEMO_PASSWORD en entorno para fases autenticadas")

print("RESULTADO:", "PASA" if not failures else f"NO PASA ({len(failures)}): {', '.join(failures)}")
sys.exit(1 if failures else 0)
