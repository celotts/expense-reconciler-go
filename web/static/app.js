"use strict";
/* Expense Reconciler — frontend vanilla. API Go misma origen (puerto 8083).
   Montos siempre en centavos enteros; nunca float para mostrar ni capturar. */

const $ = (sel, root) => (root || document).querySelector(sel);
const $$ = (sel, root) => Array.from((root || document).querySelectorAll(sel));

/* Sesión: access SOLO en memoria; refresh en cookie HttpOnly del servidor.
   Nunca tokens en localStorage. Se purgan los de versiones anteriores. */
let memoryAccess = "", memoryUser = null, memoryTenant = null;
["gr_access", "gr_refresh"].forEach((k) => localStorage.removeItem(k));
function csrfToken() {
  const m = document.cookie.match(/(?:^|; )gr_csrf=([^;]*)/);
  return m ? decodeURIComponent(m[1]) : "";
}
const store = {
  get access() { return memoryAccess; },
  get user() { return memoryUser; },
  get tenant() { return memoryTenant; },
  get batchId() { return localStorage.getItem("gr_batch_id") || ""; },
  set batchId(v) { if (v) localStorage.setItem("gr_batch_id", String(v)); else localStorage.removeItem("gr_batch_id"); },
  saveSession(d) {
    const tenantAntes = this.tenant;
    const tenantNuevo = d.tenant || tenantAntes;
    const clave = (t) => t ? String(t.id ?? t.rfc ?? t.name ?? "") : "";
    if (tenantAntes && tenantNuevo && clave(tenantAntes) !== clave(tenantNuevo)) resetDocumentContext();
    if (d.access_token) memoryAccess = d.access_token;
    if (d.user) memoryUser = d.user;
    if (d.tenant) memoryTenant = d.tenant;
    ["gr_access", "gr_refresh", "gr_user", "gr_tenant"].forEach((k) => localStorage.removeItem(k));
  },
  clear() {
    memoryAccess = ""; memoryUser = null; memoryTenant = null;
    ["gr_access", "gr_refresh", "gr_user", "gr_tenant", "gr_batch_id"].forEach((k) => localStorage.removeItem(k));
    resetDocumentContext();
  },
};

const docFilters = { status: "", q: "", sort: "escaneo", dir: 1, dupView: false, dupOf: "" };
const state = {
  view: "panel",
  batches: [],
  sources: [],
  docDetailId: null,
  docDetailBatchId: "",
  docDetailDocBatchId: "",
  docDetailTenantKey: "",
  originalUrl: null,
  editingSourceId: null,
  batchDetailId: null,
};

function tenantKey() {
  const t = store.tenant;
  return t ? String(t.id ?? t.rfc ?? t.name ?? "") : "";
}
function clearDocumentDetail() {
  state.docDetailId = null;
  state.docDetailBatchId = "";
  state.docDetailDocBatchId = "";
  state.docDetailTenantKey = "";
  if (state.originalUrl) { URL.revokeObjectURL(state.originalUrl); state.originalUrl = null; }
  const box = document.querySelector("#doc-detalle");
  if (box) box.innerHTML = "";
}
function resetDocumentFilters() {
  Object.assign(docFilters, { status: "", q: "", sort: "escaneo", dir: 1, dupView: false, dupOf: "" });
}
function resetDocumentContext() {
  clearDocumentDetail();
  resetDocumentFilters();
  state.batchDetailId = null;
}

/* ---------- Utilidades ---------- */
function esc(v) {
  return String(v ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}
/* Centavos enteros -> "$1,234.56" con división entera, sin float. */
function money(cents) {
  const n = Math.trunc(Number(cents) || 0);
  const sign = n < 0 ? "-" : "";
  const abs = Math.abs(n);
  const pesos = Math.floor(abs / 100);
  const cent = abs % 100;
  return sign + "$" + pesos.toLocaleString("es-MX") + "." + String(cent).padStart(2, "0");
}
/* "1,234.5" / "-250" -> centavos enteros, sin float. null si no es válido. */
function pesosToCents(str) {
  const s = String(str ?? "").trim().replace(/[$,\s]/g, "");
  const m = s.match(/^(-?)(\d+)(?:\.(\d{1,2}))?$/);
  if (!m) return null;
  const cents = parseInt(m[2], 10) * 100 + parseInt((m[3] || "").padEnd(2, "0") || "0", 10);
  return m[1] === "-" ? -cents : cents;
}
function centsToInput(cents) {
  const n = Math.trunc(Number(cents) || 0);
  const sign = n < 0 ? "-" : "";
  const abs = Math.abs(n);
  return sign + Math.floor(abs / 100) + "." + String(abs % 100).padStart(2, "0");
}
function fmtDate(v) {
  if (!v) return "—";
  const s = String(v).slice(0, 10);
  const m = s.match(/^(\d{4})-(\d{2})-(\d{2})$/);
  if (!m) return esc(v);
  const meses = ["ene", "feb", "mar", "abr", "may", "jun", "jul", "ago", "sep", "oct", "nov", "dic"];
  return Number(m[3]) + " " + meses[Number(m[2]) - 1] + " " + m[1];
}
function fmtDateTime(v) {
  if (!v) return "—";
  const d = new Date(v);
  if (isNaN(d)) return esc(v);
  return d.toLocaleString("es-MX", { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" });
}
const MESES = ["Enero", "Febrero", "Marzo", "Abril", "Mayo", "Junio", "Julio", "Agosto", "Septiembre", "Octubre", "Noviembre", "Diciembre"];
function periodo(b) { return (MESES[(b.period_month || 1) - 1] || "") + " " + (b.period_year || ""); }

const STATUS = {
  abierto: ["Abierto", "info"], en_revision: ["En revisión", "warn"], cerrado: ["Cerrado", "neutral"],
  validado: ["Validado", "ok"], requiere_revision: ["Requiere revisión", "warn"],
  duplicado: ["Duplicado", "bad"], conciliado: ["Conciliado", "ok"], pendiente: ["Pendiente", "info"],
  sin_conciliar: ["Sin conciliar", "warn"], ignorado: ["Ignorado", "neutral"],
  banco: ["Banco", "info"], caja_chica: ["Caja chica", "warn"], tarjeta: ["Tarjeta", "info"], efectivo_empleado: ["Efectivo empleado", "warn"], anticipo: ["Anticipo / préstamo interno", "info"],
  aprobado: ["Aprobado", "ok"], rechazado: ["Rechazado", "bad"],
  vigente: ["CFDI vigente", "ok"], cancelado: ["CFDI cancelado", "bad"], desconocido: ["CFDI por verificar", "warn"], no_aplica: ["Sin CFDI", "neutral"], sin_verificar: ["SAT sin verificar", "warn"], no_encontrado: ["SAT no encontrado", "bad"],
};
function badge(status) {
  const [label, tone] = STATUS[status] || [String(status || "—").replace(/_/g, " "), "neutral"];
  return `<span class="badge badge--${tone}">${esc(label)}</span>`;
}
/* Hallazgos: la decisión es del backend (findings[]). El front solo los
   pinta; nunca calcula extemporáneo comparando fechas. Si findings no
   viene (backend viejo), se arma el aviso con los campos de siempre. */
const HALLAZGO_LABEL = { EXTEMPORANEO: "Extemporáneo", EJERCICIO_ANTERIOR: "Ejercicio anterior", DUPLICADO: "Duplicado", SIN_FONDOS_FUENTE: "Sin fondos en la fuente" };
function hallazgosDe(d) {
  if (!d) return [];
  if (Array.isArray(d.findings)) return d.findings.filter(Boolean);
  const out = [];
  if (d.extemporaneous) out.push({ code: "EXTEMPORANEO", severity: "advertencia",
    message: "Este comprobante es de otro periodo" + (d.accounting_period_year ? " (pertenece a " + periodo({ period_year: d.accounting_period_year, period_month: d.accounting_period_month }) + ")" : "") + ".",
    action: "Queda esperando la aprobación del administrador." });
  if (d.status === "duplicado" || d.duplicate_of) out.push({ code: "DUPLICADO", severity: "error",
    message: "Este comprobante ya estaba subido; es un duplicado y no suma en los totales.",
    action: "Revisa el comprobante original antes de conciliar.", duplicate_of: d.duplicate_of || null });
  return out;
}
const hallazgoCodigo = (f) => String((f && f.code) || "").toUpperCase();
const tieneHallazgo = (d, codes) => hallazgosDe(d).some((f) => codes.includes(hallazgoCodigo(f)));
const esExtemporaneo = (d) => tieneHallazgo(d, ["EXTEMPORANEO", "EJERCICIO_ANTERIOR"]);
const esDuplicadoHallazgo = (d) => tieneHallazgo(d, ["DUPLICADO"]) || d.status === "duplicado";
/* Duplicado definido por el backend: sale de la tabla principal y vive en
   la vista "Ver duplicados". Un posible duplicado en revisión (hallazgo sin
   status duplicado ni duplicate_of) se queda en la principal para decidir. */
const esDuplicadoDefinido = (d) => d.status === "duplicado" || !!d.duplicate_of;
function periodoHallazgo(v) {
  if (v == null || v === "") return "";
  if (typeof v === "object") return periodo({ period_year: v.year || v.period_year, period_month: v.month || v.period_month });
  const m = String(v).match(/^(\d{4})-(\d{2})(?:-(\d{2}))?/);
  if (m) return m[3] ? fmtDate(v) : periodo({ period_year: Number(m[1]), period_month: Number(m[2]) });
  return String(v);
}
function hallazgoTono(f) {
  const sev = String((f && f.severity) || "").toLowerCase();
  return sev === "error" ? "bad" : (sev === "advertencia" || sev === "warning" || sev === "warn") ? "warn" : "info";
}
function hallazgoLabel(f) {
  return HALLAZGO_LABEL[hallazgoCodigo(f)] || String((f && f.code) || "Aviso").replace(/_/g, " ").toLowerCase().replace(/^./, (c) => c.toUpperCase());
}
/* Hallazgos únicos y ordenados por prioridad de lectura: primero lo que
   decide (duplicado no cuenta), después el periodo. El backend puede
   mandar el mismo código en status y en findings[]; la presentación lo
   muestra una sola vez. */
const HALLAZGO_PRIORIDAD = { DUPLICADO: 0, CFDI_CANCELADO: 1, EJERCICIO_ANTERIOR: 2, EXTEMPORANEO: 3 };
function hallazgosOrdenados(d) {
  const vistos = new Set(), out = [];
  for (const f of hallazgosDe(d)) {
    const code = hallazgoCodigo(f) || hallazgoLabel(f);
    if (vistos.has(code)) continue;
    vistos.add(code); out.push(f);
  }
  return out.sort((a, b) => (HALLAZGO_PRIORIDAD[hallazgoCodigo(a)] ?? 9) - (HALLAZGO_PRIORIDAD[hallazgoCodigo(b)] ?? 9));
}
/* Bloque completo de avisos: solo para detalle y modal, nunca inline en
   una fila de tabla (ocupaba la fila y competía con el total/acción). */
function hallazgoHtml(d) {
  const list = hallazgosOrdenados(d);
  if (!list.length) return "";
  return `<div class="hallazgos" role="status">${list.map((f) => {
    const docP = periodoHallazgo(f.document_period), procP = periodoHallazgo(f.processing_period);
    const dupP = periodoHallazgo(f.duplicate_period);
    return `<div class="hallazgo hallazgo--${hallazgoTono(f)}">
      <span class="badge badge--${hallazgoTono(f)}">${esc(hallazgoLabel(f))}</span>
      ${f.message ? `<p>${esc(f.message)}</p>` : ""}
      ${docP || procP ? `<p class="small">Periodo del ticket: <strong>${esc(docP || "—")}</strong> · Se está procesando en: <strong>${esc(procP || "—")}</strong></p>` : ""}
      ${f.duplicate_batch_folio || dupP ? `<p class="small">El original está en el lote <strong>${esc(f.duplicate_batch_folio || "—")}</strong>${dupP ? ` (${esc(dupP)})` : ""}.</p>` : ""}
      ${f.action ? `<p class="small"><strong>Qué hacer:</strong> ${esc(f.action)}</p>` : ""}
    </div>`;
  }).join("")}</div>`;
}
/* Badges cortos de fila: únicos y sin repetir el estado ya pintado.
   Si el estado ya dice Duplicado, el hallazgo Duplicado no se repite;
   Extemporáneo sí aporta como marca secundaria compacta. */
function hallazgoBadgesHtml(d) {
  const estado = String((d && d.status) || "").toUpperCase();
  return hallazgosOrdenados(d)
    .filter((f) => ["EXTEMPORANEO", "EJERCICIO_ANTERIOR", "DUPLICADO"].includes(hallazgoCodigo(f)))
    .filter((f) => hallazgoCodigo(f) !== estado)
    .map((f) => `<br><span class="badge badge--${hallazgoTono(f)}">${esc(hallazgoLabel(f))}</span>`).join("");
}
/* Estado compacto de fila: máximo dos marcas. Principal = estado (o
   Posible duplicado si solo hay hallazgo sin definir); secundaria =
   extemporáneo, o aprobación pendiente, o no deducible, en ese orden.
   El resto (aprobación, deducible, motivo largo) vive en el modal/detalle,
   no apilado en la tabla. */
function estadoCompactoHtml(d) {
  const posibleDup = tieneHallazgo(d, ["DUPLICADO"]) && !esDuplicadoDefinido(d);
  const principal = posibleDup
    ? `<span class="badge badge--warn">Posible duplicado</span>`
    : badge(d.status);
  let secundaria = "";
  if (d.status !== "duplicado" && esExtemporaneo(d)) {
    const f = hallazgosOrdenados(d).find((x) => ["EXTEMPORANEO","EJERCICIO_ANTERIOR"].includes(hallazgoCodigo(x)));
    if (f) secundaria = `<br><span class="badge badge--${hallazgoTono(f)}">${esc(hallazgoLabel(f))}</span>`;
  } else if (d.approval_status === "pendiente" && d.status !== "pendiente") {
    secundaria = `<br>${badge("pendiente")}`;
  } else if (d.deductible === false) {
    secundaria = `<br><span class="badge badge--neutral">No deducible</span>`;
  } else if (d.missing_complement) {
    secundaria = `<br><span class="badge badge--warn">Falta complemento PPD</span>`;
  }
  return principal + secundaria;
}
/* Conciliar: espejo de presentación de la regla del API (matching_service):
   solo validado y aprobado, no cancelado ni duplicado. El API sigue
   decidiendo y rechazando si algo cambia. */
function bloqueadoParaConciliar(d) {
  return d.status !== "validado" || d.cfdi_status === "cancelado" ||
    d.approval_status === "pendiente" || d.approval_status === "rechazado";
}
function motivoCortoRevision(d) {
  const txt = String(d.review_reason || "").trim() ||
    String((hallazgosOrdenados(d)[0] || {}).message || "").trim() ||
    (d.approval_status === "pendiente" ? "Aprobación pendiente del administrador." : "");
  return txt.length > 140 ? txt.slice(0, 137).trimEnd() + "…" : txt;
}
/* Memo legible para textos largos en tablas: la celda muestra un resumen
   corto y el texto completo vive en un modal tipo memo. Nunca se pierde
   información; solo se deja de deformar la tabla. */
const memoRegistro = new Map();
let memoSeq = 0;
function textoCortoTabla(texto, max = 96) {
  const limpio = String(texto || "").replace(/\s+/g, " ").trim();
  if (!limpio) return "—";
  if (limpio.length <= max) return limpio;
  const corte = limpio.slice(0, max - 1);
  const ultimoEspacio = corte.lastIndexOf(" ");
  return (ultimoEspacio > 48 ? corte.slice(0, ultimoEspacio) : corte).trimEnd() + "…";
}
function memoCeldaHtml({ titulo, subtitulo, secciones, etiqueta = "Ver motivo", resumen, forzarBoton = false }) {
  const limpias = (secciones || [])
    .map(([nombre, texto]) => [String(nombre || "Detalle"), String(texto || "").trim()])
    .filter(([, texto]) => texto);
  const completo = limpias.map(([, texto]) => texto).join("\n\n");
  const corto = resumen || textoCortoTabla(limpias[0]?.[1] || "");
  if (!completo) return esc(corto || "—");
  const necesitaBoton = forzarBoton || limpias.length > 1 || completo.replace(/\s+/g, " ").trim() !== corto;
  if (!necesitaBoton) return `<span class="memo-resumen">${esc(corto)}</span>`;
  const clave = "memo-" + (++memoSeq);
  memoRegistro.set(clave, { titulo: titulo || "Motivo", subtitulo: subtitulo || "", secciones: limpias });
  if (memoRegistro.size > 500) memoRegistro.delete(memoRegistro.keys().next().value);
  return `<span class="memo-resumen">${esc(corto)}</span><br><button class="btn btn--ghost btn--sm memo-btn" type="button" data-memo="${clave}" aria-haspopup="dialog">${esc(etiqueta)}</button>`;
}
function abrirMemoModal(item, trigger) {
  if (!item) return;
  const dlg = document.createElement("dialog");
  dlg.className = "memo-dialog";
  dlg.setAttribute("aria-labelledby", "memo-titulo");
  dlg.innerHTML = `<div class="dialog-box">
    <h2 id="memo-titulo">${esc(item.titulo)}</h2>
    ${item.subtitulo ? `<p class="muted small">${esc(item.subtitulo)}</p>` : ""}
    <div class="memo-hoja">${item.secciones.map(([nombre, texto]) => `
      <section class="memo-seccion"><h3>${esc(nombre)}</h3><p>${esc(texto)}</p></section>`).join("")}</div>
    <div class="dialog-actions"><button class="btn btn--primary" type="button" data-memo-cerrar>Cerrar</button></div>
  </div>`;
  document.body.appendChild(dlg);
  const cerrar = () => { if (dlg.open) dlg.close(); };
  dlg.querySelector("[data-memo-cerrar]").addEventListener("click", cerrar);
  dlg.addEventListener("click", (e) => { if (e.target === dlg) cerrar(); });
  dlg.addEventListener("close", () => { dlg.remove(); if (trigger && trigger.isConnected) trigger.focus(); });
  dlg.showModal();
  dlg.querySelector("[data-memo-cerrar]").focus();
}
document.addEventListener("click", (e) => {
  const b = e.target.closest ? e.target.closest("[data-memo]") : null;
  if (b) abrirMemoModal(memoRegistro.get(String(b.dataset.memo)), b);
});

/* Registro para el modal: la fila solo lleva el botón; el comentario
   completo vive en el modal. Clave por id, se refresca en cada render. */
const hallazgosRegistro = new Map();
function hallazgosBotonHtml(d, originalNombre, etiqueta) {
  const n = hallazgosOrdenados(d).length;
  const extra = !!(d.review_reason || d.approval_status === "pendiente" || d.deductible === false);
  if (!n && !extra) return "";
  hallazgosRegistro.set(String(d.id), { doc: d, originalNombre: originalNombre || "" });
  return `<button class="btn btn--ghost btn--sm hallazgos-btn" type="button" data-hallazgos="${esc(d.id)}" aria-haspopup="dialog" aria-label="Ver ${n} hallazgo(s) de ${esc(d.file_name || d.issuer_name || "este comprobante")}">${etiqueta ? esc(etiqueta) + (n ? ` (${n})` : "") : (n ? `Ver hallazgos (${n})` : "Ver qué revisar")}</button>`;
}
/* "No es duplicado" (falso positivo): el API decide; aquí solo se pide con
   motivo y solo el administrador decide (nunca quien solicitó). Pendiente o
   rechazado sigue duplicado sin sumar; aprobado regresa sumando. */
function noDuplicadoHtml(d) {
  const rev = d.duplicate_review || null;
  const yo = String((store.user || {}).id || "");
  if (rev && rev.status === "aprobado" && !esDuplicadoDefinido(d)) {
    return `<div class="hallazgos" role="status"><div class="hallazgo hallazgo--info">
      <p><strong>No es duplicado (aprobado por ${esc(rev.decided_by_name || "administrador")}):</strong> ya regresó a la tabla principal y suma en los totales. Motivo: ${esc(rev.reason || "")}</p></div></div>`;
  }
  if (!esDuplicadoDefinido(d)) return "";
  if (rev && rev.status === "pendiente") {
    const mia = rev.requested_by && String(rev.requested_by) === yo;
    const decide = isAdmin() && !mia
      ? `<form data-nodup-form="decidir" data-doc-id="${esc(d.id)}">
          <div class="field"><label>Motivo de tu decisión (obligatorio)</label>
          <input name="reason" required placeholder="Qué revisaste contra el original"></div>
          <p class="form-error" role="alert" hidden></p>
          <div class="actions"><button class="btn btn--primary btn--sm" type="submit" data-decision="aprobado">Aprobar: no es duplicado</button>
          <button class="btn btn--danger btn--sm" type="submit" data-decision="rechazado">Rechazar: sí es duplicado</button></div></form>`
      : `<p class="small">${mia ? "Tú pediste esta revisión: la decide otro administrador, nadie aprueba lo suyo." : "Espera la decisión del administrador."}</p>`;
    return `<div class="hallazgos" role="status"><div class="hallazgo hallazgo--warn">
      <p><strong>Solicitud “no es duplicado” pendiente</strong> (pedida por ${esc(rev.requested_by_name || "—")}): sigue fuera de los totales hasta que se decida.</p>
      <p class="small">Motivo de la solicitud: ${esc(rev.reason || "")}</p>${decide}</div></div>`;
  }
  const rechazada = rev && rev.status === "rechazado"
    ? `<p class="small">La solicitud anterior fue rechazada por ${esc(rev.decided_by_name || "administrador")}: ${esc(rev.decision_reason || "")} Sigue duplicado; solo vuelve a pedirlo si tienes evidencia nueva.</p>` : "";
  const puedePedir = canCapture() || role() === "aprobador";
  return `<div class="hallazgos" role="status"><div class="hallazgo hallazgo--info">
    <p><strong>¿No es duplicado?</strong> Dos compras legítimas iguales (mismo proveedor, día y total) pueden caer aquí por parecido. Márcalo con el motivo y solo el administrador lo decide: si se aprueba, regresa a la tabla principal sumando; mientras tanto no suma.</p>
    ${rechazada}
    ${puedePedir ? `<form data-nodup-form="solicitar" data-doc-id="${esc(d.id)}">
      <div class="field"><label>Motivo (obligatorio)</label>
      <input name="reason" required placeholder="Ej. dos compras iguales, cargos y folios distintos"></div>
      <p class="form-error" role="alert" hidden></p>
      <div class="actions"><button class="btn btn--primary btn--sm" type="submit">Marcar: no es duplicado</button></div></form>`
    : `<p class="small">Tu rol es de consulta: avisa a quien captura o al contador para marcarlo.</p>`}
  </div></div>`;
}
document.addEventListener("submit", async (e) => {
  const form = e.target.closest ? e.target.closest("[data-nodup-form]") : null;
  if (!form) return;
  e.preventDefault();
  const errEl = form.querySelector(".form-error");
  const reason = String((form.querySelector("[name=reason]") || {}).value || "").trim();
  if (!reason) { if (errEl) { errEl.textContent = "Escribe el motivo: es obligatorio y queda en auditoría."; errEl.hidden = false; } return; }
  const docId = form.dataset.docId;
  const decidir = form.dataset.nodupForm === "decidir";
  const decision = e.submitter?.dataset.decision || "aprobado";
  form.querySelectorAll("button").forEach((b) => { b.disabled = true; });
  try {
    await api("/api/documents/" + encodeURIComponent(docId) + "/not-duplicate" + (decidir ? "/approval" : ""),
      { method: "POST", body: decidir ? { decision, reason } : { reason } });
    toast(decidir ? (decision === "aprobado" ? "Aprobado: ya no es duplicado y suma en la tabla principal." : "Rechazado: sigue duplicado, fuera de totales.")
      : "Solicitud guardada: espera la decisión del administrador.");
    document.querySelectorAll("dialog[open]").forEach((dlg) => dlg.close());
    if (document.querySelector("#doc-detalle")) viewDocuments();
  } catch (err) {
    if (errEl) { errEl.textContent = err.message; errEl.hidden = false; }
    form.querySelectorAll("button").forEach((b) => { b.disabled = false; });
  }
});
function abrirHallazgosModal(d, originalNombre, trigger) {
  const list = hallazgosOrdenados(d);
  if (!list.length && !d.review_reason && d.approval_status !== "pendiente" && d.deductible !== false && !d.duplicate_review) return;
  const dup = esDuplicadoDefinido(d);
  const dupOf = d.duplicate_of || (list.find((f) => f.duplicate_of) || {}).duplicate_of || null;
  const dlg = document.createElement("dialog");
  dlg.className = "hallazgos-dialog";
  dlg.setAttribute("aria-labelledby", "hallazgos-titulo");
  dlg.innerHTML = `<div class="dialog-box">
    <h2 id="hallazgos-titulo">Hallazgos del comprobante</h2>
    <p class="muted small"><strong>${esc(d.file_name || d.issuer_name || "Comprobante")}</strong>${d.issuer_name && d.file_name ? ` · ${esc(d.issuer_name)}` : ""}${d.total_cents != null ? ` · ${money(d.total_cents)}` : ""}</p>
    ${dup ? `<p class="hallazgos-principal"><strong>Duplicado: no cuenta en los totales.</strong>${originalNombre ? ` Es duplicado de <strong>${esc(originalNombre)}</strong>.` : " Revisa el comprobante original."}</p>` : ""}
    ${hallazgoHtml(d)}
    ${noDuplicadoHtml(d)}
    <dl class="hallazgos-extra">
      ${d.approval_status ? `<dt>Aprobación</dt><dd>${badge(d.approval_status)}</dd>` : ""}
      <dt>Deducible</dt><dd>${d.deductible ? "Sí" : "No"}${d.deductible_reason ? ` · ${esc(d.deductible_reason)}` : ""}</dd>
      ${d.review_reason ? `<dt>Motivo</dt><dd>${esc(d.review_reason)}</dd>` : ""}
      ${d.accounting_account ? `<dt>Cuenta</dt><dd>${esc(d.accounting_account)}${d.cost_center ? " · " + esc(d.cost_center) : ""}</dd>` : ""}
    </dl>
    <div class="dialog-actions">
      ${dupOf ? `<button class="btn btn--ghost" type="button" data-hallazgos-original="${esc(dupOf)}">Ver original</button>` : ""}
      <button class="btn btn--ghost" type="button" data-hallazgos-detalle="${esc(d.id)}">Ver y corregir</button>
      <button class="btn btn--primary" type="button" data-hallazgos-cerrar>Cerrar</button>
    </div>
  </div>`;
  document.body.appendChild(dlg);
  const cerrar = () => { if (dlg.open) dlg.close(); };
  dlg.querySelector("[data-hallazgos-cerrar]").addEventListener("click", cerrar);
  dlg.addEventListener("click", (e) => { if (e.target === dlg) cerrar(); });
  dlg.addEventListener("close", () => { dlg.remove(); if (trigger && trigger.isConnected) trigger.focus(); });
  const irADetalle = (docId) => {
    cerrar();
    if (document.querySelector("#doc-detalle")) { showDocument(docId); return; }
    go("comprobantes");
    let intentos = 0;
    const t = setInterval(() => {
      intentos++;
      if (document.querySelector("#doc-detalle")) { clearInterval(t); showDocument(docId); }
      else if (intentos > 40) clearInterval(t);
    }, 150);
  };
  const btnOriginal = dlg.querySelector("[data-hallazgos-original]");
  if (btnOriginal) btnOriginal.addEventListener("click", () => irADetalle(btnOriginal.dataset.hallazgosOriginal));
  dlg.querySelector("[data-hallazgos-detalle]").addEventListener("click", () => irADetalle(d.id));
  dlg.showModal();
  dlg.querySelector("[data-hallazgos-cerrar]").focus();
}
document.addEventListener("click", (e) => {
  const b = e.target.closest ? e.target.closest("[data-hallazgos]") : null;
  if (!b) return;
  const item = hallazgosRegistro.get(String(b.dataset.hallazgos));
  if (item) abrirHallazgosModal(item.doc, item.originalNombre, b);
});
function role() { return String((store.user || {}).role || "").toLowerCase(); }
const isAdmin = () => role() === "admin" || role() === "administrador";
const canCloseExport = () => isAdmin() || role() === "contador";
const canReconcile = () => isAdmin() || role() === "contador";
const canCapture = () => ["admin", "administrador", "contador", "operador", "digitalizador"].includes(role());
const canManageTransactions = () => isAdmin() || role() === "contador";
/* Decidir aprobaciones (gasto, no duplicado, reverso, bandeja) y firmar
   la revisión de muestra (spot-check) es solo del administrador;
   contador/aprobador no deciden ni firman muestra. Backend bloquea igual. */
const canApprove = () => isAdmin();
const canSpotCheck = () => isAdmin();
const roleLabel = () => ({ admin: "Administrador", administrador: "Administrador", contador: "Contador", digitalizador: "Digitalizador", aprobador: "Aprobador", lectura: "Solo lectura", digitalizador: "Digitalizador", aprobador: "Aprobador", lectura: "Solo lectura", solo_lectura: "Solo lectura" }[role()] || role() || "—");

let toastTimer = null;
function toast(msg, isError) {
  const t = $("#toast");
  t.textContent = msg;
  t.className = "toast" + (isError ? " toast--error" : "");
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, 4500);
}
function confirmDialog(title, text, okLabel) {
  return new Promise((resolve) => {
    const dlg = $("#dialog-confirm");
    $("#confirm-titulo").textContent = title;
    $("#confirm-texto").textContent = text;
    $("#confirm-ok").textContent = okLabel || "Sí, continuar";
    const onClose = () => { dlg.removeEventListener("close", onClose); resolve(dlg.returnValue === "confirmar"); };
    dlg.addEventListener("close", onClose);
    dlg.showModal();
  });
}

/* Modal de motivo (sustituye prompt): motivo obligatorio, error en español
   dentro del modal sin cerrarlo, y el texto se pinta con textContent.
   Devuelve el motivo, o null si se cancela. onSubmit puede lanzar Error
   para mostrar su mensaje y dejar el modal abierto. */
function motivoDialog({ titulo, texto, okLabel, placeholder, onSubmit }) {
  return new Promise((resolve) => {
    const dlg = $("#dialog-motivo"), form = $("#form-motivo"), errEl = $("#motivo-error");
    $("#motivo-titulo").textContent = titulo;
    $("#motivo-texto").textContent = texto || "";
    $("#motivo-ok").textContent = okLabel || "Confirmar";
    const campo = $("#motivo-campo");
    campo.value = ""; campo.placeholder = placeholder || "";
    errEl.hidden = true;
    let hecho = false;
    const cerrar = (valor) => { if (hecho) return; hecho = true; if (dlg.open) dlg.close(); resolve(valor); };
    $("#motivo-cancelar").onclick = () => cerrar(null);
    dlg.oncancel = () => cerrar(null);
    form.onsubmit = async (ev) => {
      ev.preventDefault();
      const reason = campo.value.trim();
      if (!reason) { errEl.textContent = "Escribe el motivo: es obligatorio y queda en auditoría."; errEl.hidden = false; campo.focus(); return; }
      const ok = $("#motivo-ok"); setBusy(ok, true, "Guardando…"); errEl.hidden = true;
      try {
        if (onSubmit) await onSubmit(reason);
        setBusy(ok, false); cerrar(reason);
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; setBusy(ok, false); }
    };
    dlg.showModal(); campo.focus();
  });
}

/* ---------- Reverso de comprobante (Detalle) ----------
   Solo contador/admin, motivo obligatorio, aprobación del administrador en
   Aprobaciones pendientes o en Cierre de conciliación. El front solo muestra/oculta;
   la API decide y su rechazo se ve en el modal. */
function reversalState(d) {
  const r = d.reversal || d.period_adjustment || {};
  return {
    status: String(d.reversal_status || r.status || "").toLowerCase(),
    reason: d.reversal_reason || r.reason || "",
    requestedBy: d.reversal_requested_by_name || r.requested_by_name || "",
    decidedBy: d.reversal_decided_by_name || r.decided_by_name || "",
    decisionReason: d.reversal_decision_reason || r.decision_reason || "",
  };
}
function reversalHtml(d) {
  const r = reversalState(d);
  if (r.status === "pendiente")
    return `<div class="hallazgos" role="status" style="margin-top:1.2rem"><div class="hallazgo hallazgo--warn">
      <p><strong>Reverso en espera de aprobación</strong>${r.requestedBy ? " (solicitado por " + esc(r.requestedBy) + ")" : ""}. Motivo: ${esc(r.reason || "—")}</p>
      <p class="small">Lo decide solo el administrador en «Aprobaciones pendientes» (o en la lista de reversos de Cierre). Nadie aprueba su propio reverso.</p>
    </div></div>`;
  if (r.status === "aprobado")
    return `<p class="form-ok" style="margin-top:1.2rem">Reverso aprobado${r.decidedBy ? " por " + esc(r.decidedBy) : ""}. Motivo: ${esc(r.reason || "—")}</p>`;
  if (r.status === "rechazado")
    return `<p class="form-error" style="margin-top:1.2rem">Reverso rechazado${r.decidedBy ? " por " + esc(r.decidedBy) : ""}. Motivo: ${esc(r.decisionReason || r.reason || "—")} Solo vuelve a pedirlo si tienes evidencia nueva.</p>`;
  if (!canReconcile() || d.status === "duplicado") return "";
  return `<p style="margin-top:1.2rem"><button class="btn btn--danger" type="button" id="doc-reverso">Crear reverso</button>
    <span class="muted small">Deshace el efecto de este comprobante sin borrarlo ni tocar el original. Requiere motivo y aprobación del administrador.</span></p>`;
}
function bindReversal(d) {
  const btn = $("#doc-reverso");
  if (!btn) return;
  btn.addEventListener("click", async () => {
    // El reverso se registra en el periodo ABIERTO donde se detecta el
    // error: se obtiene de la API (no se inventa en el front) y se manda
    // en el DTO como target_year/target_month.
    let abierto = null;
    try {
      const periods = asList(await api("/api/accounting-periods"));
      abierto = periods.filter((x) => x.status === "abierto" || x.status === "en_revision").pop() || null;
    } catch (err) { toast(err.message || "No se pudieron cargar los periodos.", true); return; }
    if (!abierto) {
      const ir = await confirmDialog("Sin periodo abierto",
        "Para registrar el reverso primero debe existir un periodo abierto. Ábrelo en «Cierre de conciliación» (solo el primer periodo o el siguiente en secuencia) y vuelve a intentarlo.",
        "Ir a Cierre de conciliación");
      if (ir) go("cierres");
      return;
    }
    const etiqueta = abierto.label || periodo(abierto);
    const reason = await motivoDialog({
      titulo: "Crear reverso",
      texto: `Vas a solicitar el reverso de ${d.issuer_name || "este comprobante"} por ${money(d.total_cents)}. Se registrará en ${etiqueta}, el periodo abierto. No se borra nada: queda registrado y el administrador debe aprobarlo en Aprobaciones pendientes.`,
      okLabel: "Solicitar reverso",
      placeholder: "Ej. Se concilió contra el movimiento equivocado; se revierte para reemparejar.",
      onSubmit: (r) => api("/api/documents/" + encodeURIComponent(d.id) + "/reversal", { method: "POST", body: { target_year: Number(abierto.period_year), target_month: Number(abierto.period_month), reason: r } }),
    });
    if (reason == null) return;
    toast("Reverso solicitado en " + etiqueta + ". Debe aprobarlo el administrador en Aprobaciones pendientes.");
    viewDocuments();
  });
}

/* ---------- API con refresh rotativo ---------- */
let refreshing = null;
async function doRefresh() {
  if (!csrfToken()) return false;
  if (!refreshing) {
    refreshing = fetch("/api/auth/refresh", {
      method: "POST", credentials: "same-origin",
      headers: { "X-CSRF-Token": csrfToken() },
    }).then(async (r) => {
      if (!r.ok) return false;
      store.saveSession(await r.json());
      lastServerActivity = Date.now();
      return true;
    }).catch(() => false).finally(() => { refreshing = null; });
  }
  return refreshing;
}
/* Expiración del access token (solo para refrescar ANTES de que venza:
   así ver un documento no sale primero con 401 en consola y luego reintenta). */
function accessExpiresAt() {
  try {
    const payload = store.access.split(".")[1].replace(/-/g, "+").replace(/_/g, "/");
    return (JSON.parse(atob(payload)).exp || 0) * 1000;
  } catch { return 0; }
}
async function ensureFreshAccess() {
  if (!store.access) return doRefresh();
  const exp = accessExpiresAt();
  if (exp && exp - Date.now() < 90000) return doRefresh();
  return true;
}
/* Última vez que el servidor vio actividad: leer/desplazar también cuenta,
   así la inactividad de 15 min no mata una sesión en uso (ver noteActivity). */
let lastServerActivity = Date.now();
function sessionExpired() {
  store.clear(); state.batches = []; state.sources = []; showAuth();
  return new Error("Tu sesión expiró. Inicia sesión de nuevo.");
}
async function api(path, opts = {}, attempts = 0, refreshed = false) {
  if (!attempts && !path.startsWith("/api/auth/")) await ensureFreshAccess();
  const accessUsed = store.access;
  const headers = Object.assign({}, opts.headers || {});
  if (accessUsed) headers.Authorization = "Bearer " + accessUsed;
  if ((opts.method || "GET").toUpperCase() !== "GET" && csrfToken()) headers["X-CSRF-Token"] = csrfToken();
  let body = opts.body;
  if (body && !(body instanceof FormData)) {
    /* Todo cuerpo de esta API es JSON (las subidas van por apiUpload).
       Si el llamador ya trae el texto JSON, igual hay que declarar el
       Content-Type: sin él fetch manda text/plain y el API responde 415. */
    if (!headers["Content-Type"] && !headers["content-type"]) headers["Content-Type"] = "application/json";
    if (typeof body !== "string") body = JSON.stringify(body);
  }
  lastServerActivity = Date.now();
  const res = await fetch(path, { method: opts.method || "GET", headers, body, credentials: "same-origin" });
  if (res.status === 401 && !path.startsWith("/api/auth/")) {
    /* Carrera de rotación: otra petición paralela ya refrescó y el token con
       el que salió esta petición quedó viejo. Reintentar con el token actual
       sin refrescar otra vez (eso invalidaría el acceso recién emitido). */
    if (store.access && store.access !== accessUsed && attempts < 3) return api(path, opts, attempts + 1, refreshed);
    if (!refreshed && await doRefresh()) return api(path, opts, attempts + 1, true);
    throw sessionExpired();
  }
  if (!res.ok) { const err = new Error(await errorMessage(res, path)); err.status = res.status; throw err; }
  if (res.status === 204) return null;
  const ct = res.headers.get("content-type") || "";
  return ct.includes("json") ? res.json() : res.text();
}

async function apiUpload(path, formData, onProgress, attempts = 0, refreshed = false) {
  if (!attempts) await ensureFreshAccess();
  return new Promise((resolve, reject) => {
    const accessUsed = store.access;
    const xhr = new XMLHttpRequest();
    xhr.open("POST", path);
    if (accessUsed) xhr.setRequestHeader("Authorization", "Bearer " + accessUsed);
    if (csrfToken()) xhr.setRequestHeader("X-CSRF-Token", csrfToken());
    lastServerActivity = Date.now();
    xhr.upload.addEventListener("progress", (e) => {
      if (e.lengthComputable && onProgress) onProgress(Math.min(100, Math.round(e.loaded * 100 / e.total)));
    });
    xhr.addEventListener("load", async () => {
      let data = null;
      try { data = JSON.parse(xhr.responseText); } catch { data = xhr.responseText; }
      if (xhr.status >= 200 && xhr.status < 300) return resolve(data);
      if (xhr.status === 401) {
        if (store.access && store.access !== accessUsed && attempts < 3) {
          try { return resolve(await apiUpload(path, formData, onProgress, attempts + 1, refreshed)); } catch (err) { return reject(err); }
        }
        if (!refreshed && await doRefresh()) {
          try { return resolve(await apiUpload(path, formData, onProgress, attempts + 1, true)); } catch (err) { return reject(err); }
        }
        return reject(sessionExpired());
      }
      const detail = data && (data.message || data.error || data.detail);
      reject(new Error(detail || ("Ocurrió un error (" + xhr.status + ").")));
    });
    xhr.addEventListener("error", () => reject(new Error("No se pudo subir. Revisa tu conexión e inténtalo de nuevo.")));
    xhr.send(formData);
  });
}
function showUploadProgress(box, pct, label) {
  if (!box) return;
  box.hidden = false;
  box.innerHTML = `<p class="muted" role="status">${esc(label)} ${pct}%</p>
    <div class="progress" role="progressbar" aria-valuenow="${pct}" aria-valuemin="0" aria-valuemax="100" aria-label="${esc(label)}">
    <div class="progress__bar" style="width:${pct}%"></div></div>`;
}
async function errorMessage(res, path) {
  let detail = "";
  try {
    const data = await res.clone().json();
    detail = data.message || data.error || data.detail || "";
    if (typeof detail === "object") detail = JSON.stringify(detail);
  } catch { try { detail = (await res.text()).slice(0, 300); } catch { /* sin detalle */ } }
  const base = {
    400: "Revisa los datos: algo no es válido.",
    401: (path || "").startsWith("/api/auth/") ? "Correo o contraseña incorrectos." : "Tu sesión expiró. Inicia sesión de nuevo.",
    403: "No tienes permiso para hacer esto con tu rol.", 404: "No se encontró lo que buscabas.",
    409: "Hay un conflicto con el estado actual (puede ser un duplicado o un lote cerrado).",
    413: "El archivo es demasiado grande.", 422: "Revisa los datos: faltan campos o hay valores no válidos.",
    500: "El servidor tuvo un problema. Inténtalo de nuevo en un momento.",
  }[res.status] || ("Ocurrió un error (" + res.status + ").");
  if (res.status === 401) return base;
  return detail && !base.includes(detail) ? base + " Detalle: " + detail : base;
}
/* Descarga / visor con Authorization (no se puede con <a> normal). */
async function fetchBlob(path, attempts = 0, refreshed = false) {
  if (!attempts) await ensureFreshAccess();
  const accessUsed = store.access;
  const headers = {};
  if (accessUsed) headers.Authorization = "Bearer " + accessUsed;
  lastServerActivity = Date.now();
  const res = await fetch(path, { headers, credentials: "same-origin" });
  if (res.status === 401) {
    if (store.access && store.access !== accessUsed && attempts < 3) return fetchBlob(path, attempts + 1, refreshed);
    if (!refreshed && await doRefresh()) return fetchBlob(path, attempts + 1, true);
    throw sessionExpired();
  }
  if (!res.ok) { const err = new Error(await errorMessage(res, path)); err.status = res.status; throw err; }
  return res;
}
async function downloadExport(batchId, format, type) {
  const res = await fetchBlob(`/api/export?batch_id=${encodeURIComponent(batchId)}&format=${encodeURIComponent(format)}&type=${encodeURIComponent(type)}`);
  const blob = await res.blob();
  const cd = res.headers.get("content-disposition") || "";
  const m = cd.match(/filename="?([^";]+)"?/);
  const name = m ? m[1] : `conciliacion-${type}.${format}`;
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url; a.download = name;
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 4000);
  toast("Archivo descargado: " + name);
}
async function downloadBlob(path, fallbackName) {
  const res = await fetchBlob(path);
  const blob = await res.blob();
  const cd = res.headers.get("content-disposition") || "";
  const m = cd.match(/filename="?([^";]+)"?/);
  const name = m ? m[1] : fallbackName;
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url; a.download = name;
  document.body.appendChild(a); a.click(); a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 4000);
  toast("Archivo descargado: " + name);
}
async function downloadPilotPackage(batchId) {
  await downloadBlob("/api/pilot/package" + (batchId ? "?batch_id=" + encodeURIComponent(batchId) : ""), "salida-empresa-completa.zip");
}
const asList = (d) => Array.isArray(d) ? d : (d && (d.items || d.data || d.results)) || [];
/* Paginación de servidor: cada tabla pide solo su página (10/25/50/100). */
const pagers = {};
function pagerState(key) { return pagers[key] || (pagers[key] = { page: 1, page_size: 25, total: 0, total_pages: 1, q: "" }); }
function pageParams(key, params) { const pg = pagerState(key); params.set("page", pg.page); params.set("page_size", pg.page_size); if (pg.q) params.set("q", pg.q); return params; }
function pagerMeta(key, resp) { const pg = pagerState(key); pg.page = Number(resp.page || pg.page); pg.page_size = Number(resp.page_size || pg.page_size); pg.total = Number(resp.total ?? asList(resp).length); pg.total_pages = Number(resp.total_pages || 1); return pg; }
function pagerHtml(key) { const pg = pagerState(key); const from = pg.total ? (pg.page - 1) * pg.page_size + 1 : 0; const to = Math.min(pg.total, pg.page * pg.page_size);
  return `<div class="toolbar" data-pager="${key}" style="align-items:center;margin-top:.75rem">
    <span class="muted small">${from}–${to} de ${pg.total} · Página ${pg.page} de ${pg.total_pages}</span>
    <button class="btn btn--ghost btn--sm" type="button" data-pager-first="${key}" ${pg.page <= 1 ? "disabled" : ""}>Primero</button>
    <button class="btn btn--ghost btn--sm" type="button" data-pager-prev="${key}" ${pg.page <= 1 ? "disabled" : ""}>Anterior</button>
    <button class="btn btn--ghost btn--sm" type="button" data-pager-next="${key}" ${pg.page >= pg.total_pages ? "disabled" : ""}>Siguiente</button>
    <button class="btn btn--ghost btn--sm" type="button" data-pager-last="${key}" ${pg.page >= pg.total_pages ? "disabled" : ""}>Último</button>
    <label class="small">Por página <select data-pager-size="${key}">${[10,15,25,50,100].map(n=>`<option value="${n}" ${pg.page_size===n?"selected":""}>${n}</option>`).join("")}</select></label></div>`; }
function bindPager(key, rerender) {
  const first = document.querySelector(`[data-pager-first="${key}"]`), prev = document.querySelector(`[data-pager-prev="${key}"]`), next = document.querySelector(`[data-pager-next="${key}"]`), last = document.querySelector(`[data-pager-last="${key}"]`), size = document.querySelector(`[data-pager-size="${key}"]`);
  if (first) first.addEventListener("click", () => { const pg=pagerState(key); if (pg.page>1){pg.page=1; rerender();} });
  if (prev) prev.addEventListener("click", () => { const pg=pagerState(key); if (pg.page>1){pg.page--; rerender();} });
  if (next) next.addEventListener("click", () => { const pg=pagerState(key); if (pg.page<pg.total_pages){pg.page++; rerender();} });
  if (last) last.addEventListener("click", () => { const pg=pagerState(key); if (pg.page<pg.total_pages){pg.page=pg.total_pages; rerender();} });
  if (size) size.addEventListener("change", () => { const pg=pagerState(key); pg.page_size=Number(size.value); pg.page=1; rerender(); });
}

/* ---------- Vistas: estados comunes ---------- */
const vistaEl = () => $("#vista");
function localTablePagerKey(table) {
  const card = table.closest(".card") || table.parentElement;
  const tables = [...vistaEl().querySelectorAll("table")];
  const heading = card?.querySelector("h2,h3,h4")?.textContent || "tabla";
  const slug = heading.normalize("NFD").replace(/[\u0300-\u036f]/g, "").toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 60) || "tabla";
  return `local-${slug}-${tables.indexOf(table) + 1}`;
}
function renderLocalTablePage(table, key) {
  if (!table.isConnected || !table.tBodies.length) return;
  const rows = [...table.tBodies[0].rows];
  const pg = pagerState(key);
  pg.total = rows.length;
  pg.total_pages = Math.max(1, Math.ceil(pg.total / pg.page_size));
  pg.page = Math.min(pg.page, pg.total_pages);
  const start = (pg.page - 1) * pg.page_size;
  rows.forEach((row, index) => { row.hidden = index < start || index >= start + pg.page_size; });
  const wrap = table.closest(".table-wrap") || table;
  if (wrap.nextElementSibling?.dataset.pager === key) {
    wrap.nextElementSibling.outerHTML = pagerHtml(key);
  } else {
    wrap.insertAdjacentHTML("afterend", pagerHtml(key));
  }
  bindPager(key, () => renderLocalTablePage(table, key));
}
const localTableRows = new WeakMap();
function paginateLongTables(root) {
  root.querySelectorAll("table").forEach((table) => {
    if (!table.tBodies.length) return;
    const rows = [...table.tBodies[0].rows];
    const key = table.dataset.localPagerKey;
    if (key) {
      const previousRows = localTableRows.get(table);
      if (previousRows?.length === rows.length && previousRows.every((row, index) => row === rows[index])) return;
      localTableRows.set(table, rows);
      if (rows.length > pagerState(key).page_size) {
        renderLocalTablePage(table, key);
      } else {
        rows.forEach((row) => { row.hidden = false; });
        const wrap = table.closest(".table-wrap") || table;
        if (wrap.nextElementSibling?.dataset.pager === key) wrap.nextElementSibling.remove();
        delete table.dataset.localPagerKey;
      }
      return;
    }
    const card = table.closest(".card");
    if (card?.querySelector("[data-pager]")) return;
    const pagerKey = localTablePagerKey(table);
    const configuredPageSize = Number(table.dataset.localPageSize);
    const defaultPageSize = Number.isInteger(configuredPageSize) && configuredPageSize > 0 ? configuredPageSize : 25;
    const pg = pagers[pagerKey] || (pagers[pagerKey] = { page: 1, page_size: defaultPageSize, total: 0, total_pages: 1, q: "" });
    if (rows.length <= pg.page_size) return;
    table.dataset.localPagerKey = pagerKey;
    localTableRows.set(table, rows);
    renderLocalTablePage(table, pagerKey);
  });
}
const localTablePagerObserver = new MutationObserver(() => queueMicrotask(() => paginateLongTables(vistaEl())));
if (vistaEl()) localTablePagerObserver.observe(vistaEl(), { childList: true, subtree: true });
function loading(msg) {
  vistaEl().innerHTML = `<div class="loading-box" role="status"><div class="spinner" aria-hidden="true"></div><p>${esc(msg || "Cargando…")}</p></div>`;
}
function errorBox(err, retryView) {
  vistaEl().innerHTML = `<div class="error-box" role="alert"><h2>No se pudo cargar</h2>
    <p>${esc(err.message || err)}</p>
    <button class="btn btn--primary" type="button" id="btn-retry">Intentar de nuevo</button></div>`;
  $("#btn-retry").addEventListener("click", () => go(retryView || state.view));
}
function emptyState(title, text, actionHtml) {
  return `<div class="empty"><h2>${esc(title)}</h2><p>${esc(text)}</p>${actionHtml || ""}</div>`;
}
async function loadBatches(force) {
  if (!state.batches.length || force) state.batches = asList(await api("/api/batches?page=1&page_size=100&sort=fecha&dir=desc"));
  if (store.batchId && !state.batches.some((b) => String(b.id) === String(store.batchId))) store.batchId = "";
  if (!store.batchId && state.batches.length) {
    const open = state.batches.find((b) => b.status !== "cerrado") || state.batches[0];
    store.batchId = open.id;
  }
  return state.batches;
}
async function loadSources(force) {
  if (!state.sources.length || force) state.sources = asList(await api("/api/funding-sources?page=1&page_size=100&sort=nombre&dir=asc"));
  return state.sources;
}
/* Origen del dinero: el front solo pinta el saldo vivo que manda el
   backend (disponible_cents); nunca calcula fondos. */
function fuenteDisponibleTxt(src) {
  if (src.type === "tarjeta" && !(Number(src.credit_limit_cents) > 0)) return "sin límite capturado";
  if (src.type === "efectivo_empleado") return "por reembolsar " + money(src.por_reembolsar_cents);
  return "disponible " + money(src.disponible_cents);
}
function fundingSelectorHtml(id, selectedId, label) {
  const activas = (state.sources || []).filter((src) => src.active !== false);
  const opts = activas.map((src) =>
    `<option value="${esc(src.id)}" ${String(src.id) === String(selectedId || "") ? "selected" : ""}>${esc(src.name)} · ${esc((STATUS[src.type] || [src.type])[0])}${src.responsible_name ? " · " + esc(src.responsible_name) : ""} · ${esc(fuenteDisponibleTxt(src))}</option>`).join("");
  return `<div class="field"><label for="${id}">${esc(label || "Origen del dinero (¿de dónde salió?)")}</label>
    <select id="${id}" name="funding_source_id" required>${opts || `<option value="">Primero crea una fuente en Fuentes de fondos</option>`}</select>
    <span class="hint">Si no alcanza en caja, anticipo o tarjeta con límite, quedará en revisión con motivo. Banco exige movimiento; efectivo crea por reembolsar.</span></div>`;
}
function batchSelectorHtml(id) {
  if (!state.batches.length) return "";
  const opts = state.batches.map((b) =>
    `<option value="${esc(b.id)}" ${String(b.id) === String(store.batchId) ? "selected" : ""}>${esc(b.folio || ("Lote " + b.id))} · ${esc(periodo(b))} · ${esc((STATUS[b.status] || [b.status])[0])}</option>`).join("");
  return `<div class="field"><label for="${id}">Lote de trabajo</label><select id="${id}">${opts}</select></div>`;
}
function bindBatchSelector(id, rerender) {
  const sel = document.getElementById(id);
  if (sel) sel.addEventListener("change", () => { store.batchId = sel.value; clearDocumentDetail(); rerender(); });
}
function noBatchHtml() {
  return emptyState("Todavía no hay lotes", "Crea primero un lote (por ejemplo, el de este mes) para poder subir comprobantes e importar movimientos.",
    `<button class="btn btn--primary" type="button" data-go="lotes">Ir a crear un lote</button>`);
}
function bindGoButtons(root) {
  $$("[data-go]", root || document).forEach((b) => b.addEventListener("click", () => go(b.dataset.go, { resetDocuments: b.dataset.go === "comprobantes" })));
}
function setBusy(btn, busy, label) {
  if (!btn) return;
  if (busy) { btn.dataset.label = btn.textContent; btn.textContent = label || "Trabajando…"; btn.disabled = true; }
  else { btn.textContent = btn.dataset.label || btn.textContent; btn.disabled = false; }
}
function formData(form) { return Object.fromEntries(new FormData(form).entries()); }
function requireCents(form, field, label, allowZero) {
  const v = pesosToCents(form[field]);
  if (v === null || (!allowZero && v === 0)) throw new Error(`Escribe un monto válido en «${label}», por ejemplo 1234.56.`);
  return v;
}

/* ---------- Autenticación ---------- */

/* ---------- Cierre por inactividad (15 min, aviso 1 min antes) ---------- */
let idleMinutes = 15, idleTimer = null, idleWarnTimer = null, heartbeatTimer = null, lastActivity = Date.now();
async function loadSessionPolicy() {
  try { const pol = await api("/api/session-policy"); if (pol && pol.idle_minutes > 0) idleMinutes = pol.idle_minutes; } catch { /* default 15 */ }
}
function stopIdleWatch() {
  clearTimeout(idleTimer); clearTimeout(idleWarnTimer); clearInterval(heartbeatTimer);
  idleTimer = idleWarnTimer = heartbeatTimer = null;
}
/* Ver un comprobante con la pestaña visible es uso real: la inactividad
   no debe expulsar a mitad de lectura. Oculta o sin documento, sí cierra. */
function isViewingDocument() {
  return state.view === "comprobantes" && !!state.docDetailId && document.visibilityState === "visible";
}
function pingServerActivity() {
  if (!store.access || Date.now() - lastServerActivity <= 4 * 60 * 1000) return;
  lastServerActivity = Date.now();
  api("/api/session-policy").catch(() => { /* api ya manda a login si expiró de verdad */ });
}
async function closeForInactivity() {
  stopIdleWatch();
  try { await api("/api/auth/logout", { method: "POST", body: {} }); } catch { /* servidor ya la revocó */ }
  store.clear(); state.batches = []; state.sources = []; showAuth();
  toast("Tu sesión se cerró por inactividad. Inicia sesión de nuevo.", true);
}
function armIdleWatch() {
  stopIdleWatch();
  if (!store.access) return;
  const total = idleMinutes * 60 * 1000;
  idleWarnTimer = setTimeout(() => {
    if (isViewingDocument()) { lastActivity = Date.now(); pingServerActivity(); armIdleWatch(); return; }
    if (Date.now() - lastActivity >= total - 60000) toast("Tu sesión se cerrará en 1 minuto por inactividad. Toca o escribe para seguir.", true);
  }, Math.max(1000, total - 60000));
  idleTimer = setTimeout(() => {
    if (isViewingDocument()) { lastActivity = Date.now(); pingServerActivity(); armIdleWatch(); return; }
    if (Date.now() - lastActivity >= total) closeForInactivity(); else armIdleWatch();
  }, total);
  if (!heartbeatTimer) heartbeatTimer = setInterval(() => {
    if (!store.access || document.visibilityState !== "visible") return;
    if (isViewingDocument()) lastActivity = Date.now();
    if (Date.now() - lastActivity < idleMinutes * 60 * 1000) pingServerActivity();
  }, 60000);
}
function noteActivity() {
  if (!store.access) return;
  const now = Date.now();
  if (now - lastActivity > 5000) { lastActivity = now; armIdleWatch(); }
  /* Leer o desplazarse es actividad, pero el servidor solo ve peticiones:
     sin este aviso, a los 15 min revocaba la sesión aunque estuvieras usando
     la pantalla y el primer clic (p. ej. Ver comprobante) salía con 401. */
  pingServerActivity();
}
["click", "keydown", "touchstart", "pointerdown", "mousemove", "wheel", "focusin"].forEach((ev) => document.addEventListener(ev, noteActivity, { passive: true }));
document.addEventListener("scroll", noteActivity, { passive: true, capture: true });
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState !== "visible" || !store.access) return;
  /* Volver a la pestaña tras inactividad real no resucita la sesión:
     si pasó el límite, se cierra; si no, se refresca antes del próximo clic. */
  if (Date.now() - lastActivity >= idleMinutes * 60 * 1000 && !isViewingDocument()) { closeForInactivity(); return; }
  noteActivity(); ensureFreshAccess();
});
window.addEventListener("pageshow", (e) => { if (!store.access) showAuth(); else if (e.persisted) { lastActivity = Date.now(); armIdleWatch(); } });

function showAuth() {
  stopIdleWatch();
  $("#app").hidden = true;
  $("#vista-auth").hidden = false;
}
function showApp() {
  $("#vista-auth").hidden = true;
  $("#app").hidden = false;
  const u = store.user || {}, t = store.tenant || {};
  $("#tenant-info").textContent = [t.name, t.rfc].filter(Boolean).join(" · ");
  $("#user-info").innerHTML = `<strong>${esc(u.name || u.email || "")}</strong><br><span class="muted">${esc(roleLabel())}</span>`;
  $("#topbar-user").innerHTML = `${esc(u.name || "")}<br>${esc(roleLabel())}${t.name ? " · " + esc(t.name) : ""}`;
  renderNav();
  lastActivity = Date.now(); lastServerActivity = Date.now(); loadSessionPolicy().then(armIdleWatch);
  go(state.view || "panel");
}
function authError(id, msg) { const e = $(id); e.textContent = msg; e.hidden = !msg; }
function setupAuth() {
  const tabL = $("#tab-login"), tabR = $("#tab-registro");
  const switchTab = (login) => {
    tabL.classList.toggle("is-active", login); tabR.classList.toggle("is-active", !login);
    tabL.setAttribute("aria-selected", String(login)); tabR.setAttribute("aria-selected", String(!login));
    $("#form-login").hidden = !login; $("#form-registro").hidden = login;
  };
  tabL.addEventListener("click", () => switchTab(true));
  tabR.addEventListener("click", () => switchTab(false));
  // Demo solo si el servidor la sembró Y no es producción: las credenciales
  // no viven en el estático (en producción cualquiera las leería con «Ver
  // código fuente»). Llegan por /api/public-config solo en ese caso y se
  // pintan con textContent, nunca innerHTML con datos del servidor.
  fetch("/api/public-config").then((r) => (r.ok ? r.json() : null)).then((cfg) => {
    if (cfg && !cfg.demo_enabled && cfg.demo_hint) {
      const box = $("#demo-box");
      const p = document.createElement("p");
      p.textContent = cfg.demo_hint;
      box.replaceChildren(p);
      box.hidden = false;
      return;
    }
    if (!cfg || !cfg.demo_enabled || !cfg.demo_email) return;
    const box = $("#demo-box");
    const p = document.createElement("p");
    const strong = document.createElement("strong");
    strong.textContent = "Acceso demo local";
    p.append(strong, document.createElement("br"),
      document.createTextNode("Correo: " + cfg.demo_email + " · Contraseña: " + (cfg.demo_password || "")));
    const btn = document.createElement("button");
    btn.className = "btn btn--ghost btn--sm"; btn.type = "button";
    btn.textContent = "Usar credenciales demo";
    btn.addEventListener("click", () => {
      $("#login-email").value = cfg.demo_email;
      $("#login-password").value = cfg.demo_password || "";
      authError("#login-error", "");
      $("#login-submit").focus();
    });
    const btnOperador = document.createElement("button");
    btnOperador.className = "btn btn--ghost btn--sm"; btnOperador.type = "button";
    btnOperador.textContent = "Entrar como digitalizador demo";
    btnOperador.addEventListener("click", () => {
      $("#login-email").value = cfg.demo_operator_email || "";
      $("#login-password").value = cfg.demo_operator_password || "";
      authError("#login-error", "");
      $("#login-submit").focus();
    });
    box.replaceChildren(p, btn, btnOperador);
    box.hidden = false;
  }).catch(() => { /* sin config, demo oculta */ });
  $("#form-login").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const btn = $("#login-submit"); setBusy(btn, true, "Entrando…"); authError("#login-error", "");
    try {
      const data = await api("/api/auth/login", { method: "POST", body: {
        email: $("#login-email").value.trim(), password: $("#login-password").value, mfa_code: ($("#login-mfa")||{}).value || "",
        device: navigator.userAgent.slice(0, 120),
      } });
      store.saveSession(data); state.batches = []; state.sources = []; showApp();
      toast("Hola de nuevo, " + ((data.user || {}).name || ""));
    } catch (err) { authError("#login-error", err.message); }
    finally { setBusy(btn, false); }
  });
  $("#form-registro").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const btn = $("#registro-submit"); setBusy(btn, true, "Creando empresa…"); authError("#registro-error", "");
    try {
      const f = formData(ev.target);
      if (!f.company_name.trim() || !f.rfc.trim() || !f.name.trim() || !f.email.trim())
        throw new Error("Completa todos los campos de la empresa y de tu cuenta.");
      if (!/^(?=.*[a-z])(?=.*[A-Z])(?=.*\d)(?=.*[^A-Za-z0-9]).{10,}$/.test(f.password)) throw new Error("La contraseña debe tener al menos 10 caracteres, con mayúscula, minúscula, número y símbolo.");
      const data = await api("/api/auth/register", { method: "POST", body: {
        company_name: f.company_name.trim(), rfc: f.rfc.trim().toUpperCase(),
        name: f.name.trim(), email: f.email.trim(), password: f.password,
      } });
      store.saveSession(data); state.batches = []; state.sources = []; showApp();
      toast("Empresa creada. Empieza creando una fuente de fondos y un lote.");
    } catch (err) { authError("#registro-error", err.message); }
    finally { setBusy(btn, false); }
  });
  $("#btn-logout").addEventListener("click", async () => {
    if (!await confirmDialog("Cerrar sesión", "¿Quieres cerrar tu sesión en este dispositivo?", "Cerrar sesión")) return;
    try { await api("/api/auth/logout", { method: "POST", body: {} }); } catch { /* cerrar local de todos modos */ }
    store.clear(); state.batches = []; state.sources = []; stopIdleWatch(); showAuth(); history.replaceState(null, "", location.pathname); });
}

/* ---------- Navegación ---------- */
const NAV = [
  { group: "Operación", items: [
    { id: "panel", label: "Panel", icon: "◉" },
    { id: "tablero", label: "Tablero", icon: "▥" },
    { id: "lotes", label: "Lotes", icon: "▦" },
    { id: "comprobantes", label: "Comprobantes", icon: "▤" },
    { id: "movimientos", label: "Movimientos", icon: "⇅" },
    { id: "conciliacion", label: "Conciliación", icon: "✓" },
    { id: "cierres", label: "Cierre de conciliación", icon: "▣" },
  ] },
  { group: "Administración", items: [
    { id: "fuentes", label: "Fuentes de fondos", icon: "◎" },
    { id: "catalogos", label: "Catálogos y 69-B", icon: "▦" },
    { id: "aprobaciones", label: "Aprobaciones pendientes", icon: "◐", adminOnly: true },
    { id: "perfil", label: "Mi perfil", icon: "◍" },
    { id: "usuarios", label: "Usuarios", icon: "☺", adminOnly: true },
    { id: "auditoria", label: "Auditoría", icon: "☰", contadorOnly: true },
  ] },
];
const TITLES = {
  panel: ["Panel", "Pendientes y avances de tu empresa.", "Consulta cómo va la conciliación y qué tareas siguen."],
  tablero: ["Tablero banco y caja", "Consulta saldos y pendientes.", "Muestra el saldo de cada banco y caja chica, y cuánto falta por comprobar o reponer. Es una pantalla de consulta."],
  lotes: ["Lotes", "Organiza comprobantes por periodo y origen.", "Agrupa comprobantes y movimientos por periodo y fuente."],
  comprobantes: ["Comprobantes", "Sube y revisa tus comprobantes.", "CFDI y tickets: el original se conserva intacto junto a sus datos."],
  movimientos: ["Movimientos", "Importa y consulta movimientos.", "Consulta cargos y abonos del banco o la caja."],
  conciliacion: ["Conciliación", "Relaciona comprobantes con cargos bancarios.", "Empareja comprobantes con movimientos y explica las diferencias."],
  cierres: ["Cierre de conciliación", "Revisa y cierra el periodo.", "El cierre ordena la conciliación mensual, arrastra saldos y corrige errores con reversos trazables. No es contabilidad general: la entrega limpia va al contador o sistema contable externo."],
  fuentes: ["Fuentes de fondos", "Administra bancos, cajas y anticipos.", "Registra de dónde sale el dinero: bancos, tarjetas, caja chica, efectivo de empleados y anticipos."],
  catalogos: ["Catálogos y 69-B", "Consulta categorías, proveedores y emisores.", "Incluye cuentas, categorías, centros de costo, proveedores y la lista 69-B. La importación la hace solo el administrador."],
  aprobaciones: ["Aprobaciones pendientes", "Solicitudes que esperan decisión.", "Solo el administrador decide extemporáneos, casos sin fondos, solicitudes de no duplicado y reversos. El motivo es obligatorio y queda en auditoría. Nadie aprueba lo suyo."],
  perfil: ["Mi perfil", "Actualiza tu nombre.", "El correo y el rol los administra el administrador."],
  usuarios: ["Usuarios", "Administra cuentas y perfiles.", "El administrador puede crear, editar, desactivar y reactivar usuarios sin borrar su historial."],
  sesiones: ["Sesiones", "Consulta los dispositivos con sesión abierta.", "Revoca una sesión si no reconoces el dispositivo. Los datos no se borran."],
  auditoria: ["Auditoría", "Consulta las acciones registradas.", "Muestra qué pasó, quién lo hizo y cuándo, en lenguaje claro."],
  seguridad: ["Eventos de seguridad", "Consulta accesos rechazados y alertas.", "Muestra intentos rechazados y patrones sospechosos detectados por la API."],
  piloto: ["Piloto y salida", "Prepara la entrega de datos y el diagnóstico.", "Incluye el checklist del piloto, el paquete de datos y un diagnóstico seguro para soporte. Disponible para administrador y contador."],
};
function visibleNavItems() {
  return NAV.flatMap((g) => g.items).filter((i) => (!i.adminOnly || isAdmin()) && (!i.contadorOnly || canCloseExport()));
}
function primaryNavIds() {
  if (isAdmin()) return ["panel", "aprobaciones", "comprobantes", "lotes"];
  if (role() === "contador") return ["panel", "lotes", "comprobantes", "conciliacion"];
  if (role() === "digitalizador" || role() === "aprobador") return ["panel", "comprobantes"];
  return ["panel", "tablero"];
}
function navButtons(items) {
  return items.map((i) =>
    `<button type="button" class="nav-item ${state.view === i.id ? "is-active" : ""}" data-view="${i.id}" aria-current="${state.view === i.id ? "page" : "false"}"><span class="nav-item__ico" aria-hidden="true">${i.icon}</span>${esc(i.label)}</button>`
  ).join("");
}
function renderNav() {
  const all = visibleNavItems();
  const primaryIds = primaryNavIds();
  const primary = primaryIds.map((id) => all.find((i) => i.id === id)).filter(Boolean);
  const primarySet = new Set(primary.map((i) => i.id));
  const rest = all.filter((i) => !primarySet.has(i.id));
  const activeInRest = rest.some((i) => i.id === state.view);
  $("#nav-lateral").innerHTML =
    `<div class="nav-group"><p class="nav-group__title">Tu trabajo</p>${navButtons(primary)}</div>` +
    (rest.length ? `<details class="nav-group nav-group--more" ${activeInRest ? "open" : ""}>
      <summary class="nav-group__title">Más opciones</summary>${navButtons(rest)}</details>` : "");
  $("#nav-inferior").innerHTML =
    primary.map((i) =>
      `<button type="button" data-view="${i.id}" class="${state.view === i.id ? "is-active" : ""}" aria-current="${state.view === i.id ? "page" : "false"}"><span class="nav-item__ico" aria-hidden="true">${i.icon}</span>${esc(i.label)}</button>`
    ).join("") +
    `<button type="button" id="btn-mas" aria-expanded="false" aria-controls="more-menu"><span class="nav-item__ico" aria-hidden="true">•••</span>Más</button>`;
  $("#nav-inferior").style.gridTemplateColumns = `repeat(${primary.length + 1}, minmax(0, 1fr))`;
  $("#more-menu").innerHTML = navButtons(rest);
  $$("[data-view]").forEach((b) => b.addEventListener("click", () => { $("#more-menu").hidden = true; go(b.dataset.view, { resetDocuments: b.dataset.view === "comprobantes" }); }));
  const mas = $("#btn-mas");
  if (mas) mas.addEventListener("click", () => {
    const menu = $("#more-menu");
    menu.hidden = !menu.hidden;
    mas.setAttribute("aria-expanded", String(!menu.hidden));
  });
}
function go(view, opts = {}) {
  if (((view === "usuarios" || view === "aprobaciones") && !isAdmin()) || ((view === "auditoria" || view === "seguridad" || view === "piloto") && !canCloseExport())) view = "panel";
  if (opts.resetDocuments) resetDocumentContext();
  else if (view !== "comprobantes") clearDocumentDetail();
  state.view = view;
  const [title, sub, help = ""] = TITLES[view] || [view, ""];
  $("#vista-titulo").textContent = title;
  $("#vista-subtitulo").textContent = sub;
  $("#vista-ayuda-texto").textContent = help;
  const ayuda = $("#vista-ayuda");
  ayuda.open = false;
  ayuda.hidden = !help;
  renderNav();
  if (state.originalUrl) { URL.revokeObjectURL(state.originalUrl); state.originalUrl = null; }
  ({ panel: viewDashboard, tablero: viewTablero, lotes: viewBatches, comprobantes: viewDocuments,
     movimientos: viewTransactions, conciliacion: viewReconciliation, cierres: viewPeriods, fuentes: viewSources, catalogos: viewCatalogs,
     aprobaciones: viewApprovals, perfil: viewProfile, usuarios: viewUsers, sesiones: viewSessions, auditoria: viewAudit, seguridad: viewSecurityAudit, piloto: viewPilot }[view] || viewDashboard)();
}

/* ---------- Operación sin fricción: checklist, resumen y límites ----------
   Estado real del backend (/api/operation/*). El front solo muestra:
   solo el administrador decide; el contador prepara, no decide. */
function operationStepView(st) {
  let view = st.view || "panel";
  if (view === "aprobaciones" && !isAdmin()) view = "comprobantes";
  if (view === "usuarios" && !isAdmin()) view = "perfil";
  return view;
}
function operationChecklistHtml(check) {
  if (!check) return "";
  const steps = asList(check.steps);
  const estado = { listo: ["Listo", "ok"], pendiente: ["Pendiente", "info"], atencion: ["Atención", "warn"] };
  return `<section class="card"><h2>Puesta en marcha y operación (${esc(check.progress_pct ?? 0)}%)</h2>
    <p class="muted">${esc(check.role_note || "Avance según los datos registrados de tu empresa.")}</p>
    <details><summary>¿Cómo se calcula el avance?</summary>
      <p>El estado se calcula con los datos reales de tu empresa, no con casillas marcadas manualmente.</p>
    </details>
    <div class="progress" role="progressbar" aria-valuenow="${esc(check.progress_pct ?? 0)}" aria-valuemin="0" aria-valuemax="100" aria-label="Avance de puesta en marcha"><div class="progress__bar" style="width:${Math.max(0, Math.min(100, Number(check.progress_pct) || 0))}%"></div></div>
    <div class="table-wrap"><table><thead><tr><th scope="col">Paso</th><th scope="col">Estado</th><th scope="col">Detalle real</th><th scope="col">Siguiente acción</th><th scope="col"></th></tr></thead>
    <tbody>${steps.map((st) => { const [label, tone] = estado[st.status] || [st.status, "neutral"]; return `<tr>
      <td data-label="Paso"><strong>${esc(st.title)}</strong><br><span class="muted small">Responsable: ${esc(st.owner_role || "")}</span></td>
      <td data-label="Estado"><span class="badge badge--${tone}">${esc(label)}</span></td>
      <td data-label="Detalle real" class="cell-memo">${memoCeldaHtml({ titulo: st.title, subtitulo: label, secciones: [["Detalle", st.detail || "—"]], resumen: textoCortoTabla(st.detail || "", 72), forzarBoton: true })}</td>
      <td data-label="Siguiente acción">${esc(st.next_action || "")}</td>
      <td data-label=""><button class="btn btn--ghost btn--sm" type="button" data-go="${esc(operationStepView(st))}">Ir</button></td>
    </tr>`; }).join("")}</tbody></table></div>
    <details><summary><strong>Límites claros del producto</strong></summary>
      <ul>${asList(check.limits).map((l) => `<li>${esc(l)}</li>`).join("")}</ul></details>
  </section>`;
}
function operationSummaryHtml(sum) {
  if (!sum) return "";
  const cats = sum.by_category || {};
  return `<section class="card"><h2>Resumen de operación y recordatorios</h2>
    <p class="muted">${esc(sum.delegation_note || "")}</p>
    <p><strong>${esc(sum.pending_approvals ?? 0)} decisión(es)</strong> esperan al administrador · Total ${money(sum.pending_total_cents)}.</p>
    <details><summary>Ver solicitudes por tipo</summary>
      <p>Extemporáneos ${esc(cats.extemporaneo ?? 0)} · Sin fondos ${esc(cats.sin_fondos ?? 0)} · Gastos por aprobar ${esc(cats.gasto_pendiente ?? 0)} · No duplicado ${esc(cats.no_duplicado ?? 0)} · Reversos ${esc(cats.reverso ?? 0)}.</p>
      <p class="muted small">Un mismo gasto puede aparecer en más de una categoría.</p>
    </details>
    <ul>${asList(sum.reminders).map((r) => `<li><span class="badge badge--${r.level === "alta" ? "bad" : r.level === "media" ? "warn" : "ok"}">${esc(r.level)}</span> ${esc(r.text)} <button class="btn btn--ghost btn--sm" type="button" data-go="${esc(r.view === "aprobaciones" && !isAdmin() ? "comprobantes" : (r.view || "panel"))}">Ver</button></li>`).join("")}</ul>
    <details><summary>Preparación para contador y digitalizador</summary>
      <p class="muted small">${asList(sum.preparation).map((x) => esc(x)).join(" ")}</p>
    </details>
    <details><summary>¿Cómo recibo los recordatorios?</summary>
      <p>Los recordatorios aparecen en la app al entrar. No se envían por correo ni WhatsApp.</p>
    </details>
  </section>`;
}

/* ---------- Panel ---------- */
async function viewDashboard() {
  loading("Cargando tu panel…");
  try {
    const d = await api("/api/dashboard");
    let opCheck = null, opSummary = null;
    try { opCheck = await api("/api/operation/checklist"); } catch { opCheck = null; }
    if (canCloseExport()) { try { opSummary = await api("/api/operation/summary"); } catch { opSummary = null; } }
    let pct = Number(d.porcentaje_conciliado) || 0;
    if (pct > 0 && pct <= 1) pct = pct * 100;
    pct = Math.max(0, Math.min(100, Math.round(pct)));
    const saldos = asList(d.saldos_por_fuente);
    vistaEl().innerHTML = `
      <section class="metrics" aria-label="Indicadores de conciliación">
        <article class="metric metric--good metric--click" data-detail="conciliacion" tabindex="0" role="button" aria-label="Ver conciliación"><p class="metric__label">Conciliado</p>
          <p class="metric__value">${pct}%</p>
          <div class="progress" role="progressbar" aria-valuenow="${pct}" aria-valuemin="0" aria-valuemax="100" aria-label="Porcentaje conciliado"><div class="progress__bar" style="width:${pct}%"></div></div>
          <p class="metric__note">${esc(d.conciliados ?? 0)} comprobante(s) conciliados</p></article>
        <article class="metric metric--click ${Number(d.por_conciliar) ? "metric--warn" : ""}" data-detail="comprobantes:pendiente" tabindex="0" role="button" aria-label="Ver comprobantes por conciliar"><p class="metric__label">Por conciliar</p>
          <p class="metric__value">${esc(d.por_conciliar ?? 0)}</p><p class="metric__note">Comprobantes esperando emparejarse</p></article>
        <article class="metric metric--click ${Number(d.diferencias_cents) ? "metric--bad" : "metric--good"}" data-detail="conciliacion" tabindex="0" role="button" aria-label="Ver diferencias en conciliación"><p class="metric__label">Diferencias</p>
          <p class="metric__value">${money(d.diferencias_cents)}</p><p class="metric__note">${Number(d.diferencias_cents) ? "Hay diferencia por explicar" : "Sin diferencias"}</p></article>
        <article class="metric metric--click ${Number(d.requiere_revision) ? "metric--warn" : ""}" data-detail="comprobantes:requiere_revision" tabindex="0" role="button" aria-label="Ver comprobantes que requieren revisión"><p class="metric__label">Requiere revisión</p>
          <p class="metric__value">${esc(d.requiere_revision ?? 0)}</p><p class="metric__note">Datos por corregir antes de conciliar</p></article>
        <article class="metric metric--click ${Number(d.duplicados) ? "metric--bad" : ""}" data-detail="comprobantes:duplicado" tabindex="0" role="button" aria-label="Ver comprobantes duplicados"><p class="metric__label">Duplicados</p>
          <p class="metric__value">${esc(d.duplicados ?? 0)}</p><p class="metric__note">Repetidos que no suman; míralos aparte</p></article>
        <article class="metric metric--click ${Number(d.aprobacion_pendiente) ? "metric--warn" : ""}" data-detail="${isAdmin() ? "aprobaciones" : "comprobantes"}" tabindex="0" role="button" aria-label="Ver aprobaciones pendientes"><p class="metric__label">Aprobación pendiente</p>
          <p class="metric__value">${esc(d.aprobacion_pendiente ?? 0)}</p><p class="metric__note">${Number(d.falta_complemento) ? esc(d.falta_complemento) + " CFDI PPD sin complemento de pago" : "Sin complementos PPD faltantes"}</p></article>
        <article class="metric metric--click" data-detail="lotes" tabindex="0" role="button" aria-label="Ver lotes"><p class="metric__label">Lotes abiertos</p>
          <p class="metric__value">${esc(d.lotes_abiertos ?? 0)}</p><p class="metric__note">Periodos aún sin cerrar</p></article>
      </section>
      <p class="muted small">Toca una tarjeta para ir directo a lo que falta: primero <strong>Requiere revisión</strong> y <strong>Aprobación pendiente</strong>, después conciliar.</p>
      ${operationSummaryHtml(opSummary)}
      ${operationChecklistHtml(opCheck)}
      <section class="card"><h2>Totales</h2>
        <div class="totales">
          <div class="total total--click" data-detail="comprobantes" tabindex="0" role="button" aria-label="Ver comprobantes"><p class="total__label">Total comprobantes</p><p class="total__value">${money(d.total_comprobantes_cents)}</p></div>
          <div class="total total--click" data-detail="movimientos" tabindex="0" role="button" aria-label="Ver movimientos"><p class="total__label">Total banco</p><p class="total__value">${money(d.total_banco_cents)}</p></div>
        </div>
        <div class="actions">
          <button class="btn btn--primary" type="button" data-go="conciliacion">Ir a conciliar</button>
          <button class="btn btn--ghost" type="button" data-go="comprobantes">Subir comprobantes</button>
          <button class="btn btn--ghost" type="button" data-go="lotes">Ver lotes</button>
        </div>
      </section>
      <section class="card"><h2>Saldos por fuente</h2>
        ${saldos.length ? `<div class="table-wrap"><table><caption class="muted small">Saldo actual de cada fuente de fondos</caption>
          <thead><tr><th scope="col">Fuente</th><th scope="col" class="num">Saldo</th><th scope="col" class="num">Fondo fijo</th><th scope="col" class="num">Comprobado</th><th scope="col" class="num">Por comprobar</th><th scope="col" class="num">Disponible</th><th scope="col" class="num">Por reponer / reembolsar</th></tr></thead>
          <tbody>${saldos.map((s) => `<tr><td data-label="Fuente">${esc(s.name)} ${badge(s.type)}${s.responsible_name ? `<br><span class="muted small">${esc(s.responsible_name)}</span>` : ""}</td>
            <td data-label="Saldo" class="num ${Number(s.balance_cents) < 0 ? "neg" : ""}">${money(s.balance_cents)}</td>
            <td data-label="Fondo fijo" class="num">${s.type === "caja_chica" ? money(s.fixed_fund_cents) : "—"}</td>
            <td data-label="Comprobado" class="num">${money(s.comprobado_cents)}</td>
            <td data-label="Por comprobar" class="num">${money(s.por_comprobar_cents)}</td>
            <td data-label="Disponible" class="num"><strong>${s.type === "tarjeta" && !(Number(s.credit_limit_cents) > 0) ? "sin límite" : money(s.disponible_cents)}</strong></td>
            <td data-label="Por reponer / reembolsar" class="num"><strong>${money(Number(s.por_reponer_cents || 0) + Number(s.por_reembolsar_cents || 0))}</strong></td></tr>`).join("")}</tbody></table>
          <details><summary>¿Qué significa «por comprobar»?</summary>
            <p class="muted small">Los saldos se calculan con el origen del dinero. «Por comprobar» es el gasto que sigue en revisión o sin validar.</p>
          </details></div>`
        : emptyState("Sin fuentes todavía", "Crea tu primer banco, tarjeta o caja chica para empezar.", `<button class="btn btn--primary" type="button" data-go="fuentes">Crear fuente</button>`)}
      </section>`;
    bindGoButtons();
    $$("[data-detail]").forEach((el) => {
      const open = () => {
        const [view, status] = el.dataset.detail.split(":");
        if (view === "comprobantes") { clearDocumentDetail(); docFilters.q = ""; docFilters.dupView = status === "duplicado"; docFilters.dupOf = ""; docFilters.status = docFilters.dupView ? "" : (status || ""); }
        go(view);
      };
      el.addEventListener("click", open);
      el.addEventListener("keydown", (e) => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); open(); } });
    });
  } catch (err) { errorBox(err, "panel"); }
}

/* ---------- Tablero banco / caja chica (solo lectura, GET /api/board) ----------
   Solo muestra: ningún botón edita. Alias defensivos de campo por si el
   backend nombra distinto; montos en centavos con money(), texto con esc(). */
async function viewTablero() {
  loading("Cargando tu tablero…");
  try {
    const d = await api("/api/board");
    let fuentes = asList(d.saldos_por_fuente || d.fuentes || d.sources || d.board || d);
    if (!fuentes.length && (Array.isArray(d.bancos) || Array.isArray(d.cajas)))
      fuentes = [...asList(d.bancos).map((s) => ({ type: "banco", ...s })),
                 ...asList(d.cajas).map((s) => ({ type: "caja_chica", ...s }))];
    const tipo = (s) => String(s.type || s.tipo || "banco").toLowerCase();
    const esCaja = (s) => tipo(s).includes("caja");
    const cents = (s, ...keys) => { for (const k of keys) if (s[k] != null) return s[k]; return 0; };
    const tarjeta = (s) => {
      const bloqueada = s.bloqueado === true || s.blocked === true || s.active === false || s.activo === false;
      const motivo = s.motivo_bloqueo || s.blocked_reason || s.block_reason || (bloqueada ? "Fuente inactiva." : "");
      // GET /api/board devuelve sources[] con batches[] y cash{} anidados:
      // banco = suma de lotes del periodo; caja = objeto cash. Los campos
      // planos quedan solo como respaldo de respuestas viejas.
      const lotes = asList(s.batches);
      const sumaLotes = (k) => lotes.reduce((a, b) => a + (Number(b[k]) || 0), 0);
      const cash = s.cash || null;
      const saldo = cash ? (Number(cash.efectivo_esperado_cents) || 0)
        : lotes.length ? sumaLotes("calculated_balance_cents")
        : cents(s, "balance_cents", "saldo_cents", "saldo_actual_cents");
      const comprobado = cash ? (Number(cash.comprobado_cents) || 0)
        : lotes.length ? sumaLotes("documents_total_cents")
        : cents(s, "comprobado_cents");
      const porComprobar = cash ? (Number(cash.vales_por_comprobar_cents) || 0)
        : lotes.length ? sumaLotes("sin_comprobante_cents")
        : cents(s, "por_comprobar_cents", "pending_cents");
      const porReponer = cash ? (Number(cash.por_reponer_cents) || 0)
        : cents(s, "por_reponer_cents");
      const fondoFijo = cash ? (Number(cash.fixed_fund_cents) || 0)
        : cents(s, "fixed_fund_cents", "fondo_fijo_cents");
      const banco = s.bank || s.banco, last4 = s.last4 || s.ultimos4;
      return `<article class="metric ${bloqueada ? "metric--bad" : Number(porReponer) > 0 || Number(porComprobar) > 0 ? "metric--warn" : "metric--good"}">
        <p class="metric__label">${esc(s.name || s.nombre || "Fuente")} ${badge(tipo(s))}${bloqueada ? ` <span class="badge badge--bad">Bloqueada</span>` : ""}</p>
        <p class="metric__value ${Number(saldo) < 0 ? "neg" : ""}">${money(saldo)}</p>
        <p class="metric__note">Saldo actual${banco ? " · " + esc(banco) : ""}${last4 ? " · ••" + esc(last4) : ""}</p>
        ${bloqueada ? `<p class="form-error">Bloqueada: ${esc(motivo || "sin motivo registrado; revísala con tu contador/admin.")}</p>` : ""}
        <dl class="dl">
          <dt>Inicial</dt><dd>${money(cents(s, "opening_balance_cents"))}</dd>
          <dt>Entradas</dt><dd>${money(cents(s, "entradas_cents"))}</dd>
          ${esCaja(s) ? `<dt>Fondo fijo</dt><dd>${money(fondoFijo)}</dd>` : ""}
          ${tipo(s) === "tarjeta" ? `<dt>Límite</dt><dd>${Number(s.credit_limit_cents) > 0 ? money(s.credit_limit_cents) : "sin capturar"}</dd>` : ""}
          <dt>Comprobado</dt><dd>${money(comprobado)}</dd>
          <dt>Sin comprobante</dt><dd>${money(cents(s, "sin_comprobante_cents"))}</dd>
          <dt>Por comprobar / tránsito</dt><dd>${money(cents(s, "por_comprobar_cents"))} / ${money(cents(s, "transito_cents"))}</dd>
          <dt>Disponible</dt><dd><strong>${tipo(s) === "tarjeta" && !(Number(s.credit_limit_cents) > 0) ? "sin límite" : money(cents(s, "disponible_cents"))}</strong></dd>
          <dt>Diferencia</dt><dd>${money(cents(s, "diferencia_cents"))}</dd>
          ${esCaja(s) ? `<dt>Por reponer</dt><dd><strong>${money(porReponer)}</strong></dd>` : ""}
          ${Number(s.por_reembolsar_cents) ? `<dt>Por reembolsar</dt><dd><strong>${money(s.por_reembolsar_cents)}</strong></dd>` : ""}
          ${s.responsible_name ? `<dt>Responsable</dt><dd>${esc(s.responsible_name)}</dd>` : ""}
        </dl>
        ${s.explanation ? `<p class="muted small">${esc(s.explanation)}</p>` : ""}
      </article>`;
    };
    const seccion = (titulo, lista, vacioTitulo, vacioTexto) => `
      <section class="card"><h2>${esc(titulo)}</h2>
        ${lista.length ? `<div class="metrics">${lista.map(tarjeta).join("")}</div>`
          : emptyState(vacioTitulo, vacioTexto, `<button class="btn btn--primary" type="button" data-go="fuentes">Ir a Fuentes de fondos</button>`)}
      </section>`;
    vistaEl().innerHTML = `
      ${seccion("Bancos y tarjetas", fuentes.filter((s) => ["banco", "tarjeta"].includes(tipo(s))), "Sin bancos todavía",
        "Crea tu primer banco o tarjeta en Fuentes de fondos para ver aquí su saldo.")}
      ${seccion("Caja chica", fuentes.filter(esCaja), "Sin caja chica todavía",
        "Si manejas efectivo con fondo fijo, crea la caja chica en Fuentes de fondos y aquí verás cuánto falta por reponer.")}
      ${seccion("Efectivo empleado y anticipos", fuentes.filter((s) => ["efectivo_empleado", "anticipo"].includes(tipo(s))), "Sin efectivo ni anticipos",
        "Crea una fuente por persona: efectivo crea por reembolsar; anticipo/préstamo interno lleva saldo por comprobar.")}
      <section class="card"><h2>Qué significan estos números</h2>
        <p class="muted">Cada comprobante dice de dónde salió el dinero. Banco: inicial + entradas − cargos,
        sin restar el comprobante otra vez. Caja: fondo − comprobado − por comprobar = disponible.
        Tarjeta: disponible solo con límite capturado. Efectivo empleado crea por reembolsar y
        anticipo lleva saldo por comprobar de su responsable. Sin fondos en caja/anticipo/tarjeta,
        el comprobante queda en revisión con motivo, no se aprueba en silencio.</p>
        <div class="actions">
          <button class="btn btn--ghost" type="button" data-go="movimientos">Ver movimientos</button>
          <button class="btn btn--ghost" type="button" data-go="comprobantes">Ver comprobantes</button>
          <button class="btn btn--ghost" type="button" id="tablero-refrescar">Actualizar</button>
        </div></section>`;
    bindGoButtons();
    $("#tablero-refrescar").addEventListener("click", viewTablero);
  } catch (err) { errorBox(err, "tablero"); }
}

/* ---------- Lotes ---------- */
async function viewBatches() {
  loading("Cargando lotes…");
  try {
    const [, sources] = await Promise.all([loadBatches(true), loadSources()]);
    const batchesResp = await api("/api/batches?" + pageParams("lotes", new URLSearchParams({sort:"fecha",dir:"desc"})));
    const batches = asList(batchesResp); pagerMeta("lotes", batchesResp);
    const now = new Date();
    const detail = state.batchDetailId ? batches.find((b) => String(b.id) === String(state.batchDetailId)) : null;
    vistaEl().innerHTML = `
      ${canCloseExport() ? `<section class="card"><h2>Crear lote</h2>
        <p class="muted">Un lote agrupa los comprobantes y movimientos de <strong>un mes y una fuente</strong> (banco, tarjeta o caja chica). Primero crea el lote; después sube comprobantes e importa movimientos en ese lote.</p>
        <form id="form-lote"><div class="grid-3">
          <div class="field"><label for="lote-mes">Mes del periodo</label>
            <select id="lote-mes" name="period_month">${MESES.map((m, i) => `<option value="${i + 1}" ${i === now.getMonth() ? "selected" : ""}>${m}</option>`).join("")}</select></div>
          <div class="field"><label for="lote-anio">Año</label>
            <input id="lote-anio" name="period_year" type="number" min="2000" max="2100" value="${now.getFullYear()}" required></div>
          <div class="field"><label for="lote-fuente">Fuente de fondos</label>
            <select id="lote-fuente" name="funding_source_id" required>
              <option value="">Elige una fuente…</option>
              ${sources.filter((s) => s.active !== false).map((s) => `<option value="${esc(s.id)}">${esc(s.name)}</option>`).join("")}
            </select>
            ${sources.length ? "" : `<span class="hint">Primero crea una fuente en «Fuentes de fondos».</span>`}</div>
          <div class="field"><label for="lote-esperado">Total esperado (MXN, opcional)</label>
            <input id="lote-esperado" name="expected" inputmode="decimal" placeholder="0.00"><span class="hint">Opcional: cuánto esperas comprobar en el mes, para ver la diferencia.</span></div>
          <div class="field"><label for="lote-saldo-inicial">Saldo inicial del periodo (MXN, opcional)</label>
            <input id="lote-saldo-inicial" name="opening" inputmode="decimal" placeholder="Si vacío, el de la fuente"><span class="hint">Opcional: saldo con el que abre el mes en esa fuente.</span></div>
          <div class="field"><label for="lote-saldo-estado">Saldo final del estado de cuenta (MXN, opcional)</label>
            <input id="lote-saldo-estado" name="statement" inputmode="decimal" placeholder="Para el cuadre formal"><span class="hint">Opcional: saldo que dice el banco al fin de mes, para cuadrar contra el calculado.</span></div>
        </div>
        <p class="form-error" id="lote-error" role="alert" hidden></p>
        <button class="btn btn--primary" type="submit">Crear lote</button></form></section>` : ""}
      <section class="card"><h2>Lotes (${pagerState("lotes").total})</h2>
        ${batches.length ? `<div class="table-wrap"><table>
          <thead><tr><th scope="col">Folio</th><th scope="col">Periodo</th><th scope="col">Fuente</th>
          <th scope="col">Estado</th><th scope="col" class="num">Comprobantes</th><th scope="col" class="num">Banco</th>
          <th scope="col" class="num">Diferencia</th><th scope="col">Acciones</th></tr></thead>
          <tbody>${batches.map((b) => `<tr>
            <td data-label="Folio"><strong>${esc(b.folio || ("Lote " + b.id))}</strong>${b.is_complementary ? `<br><span class="badge badge--info">Complementario</span>` : ""}</td>
            <td data-label="Periodo">${esc(periodo(b))}</td>
            <td data-label="Fuente">${esc(b.funding_source_name || "—")}</td>
            <td data-label="Estado">${badge(b.status)}</td>
            <td data-label="Comprobantes" class="num">${money(b.documents_total_cents)}</td>
            <td data-label="Banco" class="num">${money(b.bank_total_cents)}</td>
            <td data-label="Diferencia" class="num ${Number(b.difference_cents) ? "neg" : "pos"}">${money(b.difference_cents)}</td>
            <td data-label="Acciones" class="cell-actions">
              <button class="btn btn--ghost btn--sm" type="button" data-batch-detail="${esc(b.id)}">Ver detalle</button>
              <button class="btn btn--ghost btn--sm" type="button" data-batch-use="${esc(b.id)}">Trabajar en este lote</button>
            </td></tr>`).join("")}</tbody></table></div>`
        : emptyState("Aún no hay lotes", canCloseExport() ? "Crea arriba el lote de este mes para agrupar comprobantes y movimientos." : "Pide al contador o administrador que cree el lote de este mes.")}
      ${pagerHtml("lotes")}</section>
      <div id="lote-detalle">${detail ? batchDetailHtml(detail) : ""}</div>`;
    const form = $("#form-lote");
    if (form) form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(form), errEl = $("#lote-error"); errEl.hidden = true;
      try {
        if (!f.funding_source_id) throw new Error("Elige la fuente de fondos del lote.");
        const expected = f.expected.trim() ? requireCents(f, "expected", "Total esperado", true) : 0;
        const created = await api("/api/batches", { method: "POST", body: {
          period_year: Number(f.period_year), period_month: Number(f.period_month),
          funding_source_id: isNaN(Number(f.funding_source_id)) ? f.funding_source_id : Number(f.funding_source_id),
          expected_total_cents: expected,
          opening_balance_cents: f.opening.trim() ? requireCents(f, "opening", "Saldo inicial", true) : null,
          statement_balance_cents: f.statement.trim() ? requireCents(f, "statement", "Saldo del estado", true) : null,
        } });
        if (created && created.id) { store.batchId = created.id; state.batchDetailId = created.id; }
        toast("Lote creado."); viewBatches();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    $$("[data-batch-detail]").forEach((b) => b.addEventListener("click", async () => {
      state.batchDetailId = b.dataset.batchDetail;
      try {
        const fresh = await api("/api/batches/" + encodeURIComponent(state.batchDetailId));
        const idx = state.batches.findIndex((x) => String(x.id) === String(fresh.id));
        if (idx >= 0) state.batches[idx] = fresh;
        $("#lote-detalle").innerHTML = batchDetailHtml(fresh);
        bindBatchDetail(fresh);
        $("#lote-detalle").scrollIntoView({ behavior: "smooth", block: "start" });
      } catch (err) { toast(err.message, true); }
    }));
    $$("[data-batch-use]").forEach((b) => b.addEventListener("click", () => {
      store.batchId = b.dataset.batchUse; toast("Lote de trabajo actualizado. Sube comprobantes o importa movimientos de este lote."); go("comprobantes");
    }));
    bindPager("lotes", viewBatches);
    if (detail) bindBatchDetail(detail);
  } catch (err) { errorBox(err, "lotes"); }
}
function batchDetailHtml(b) {
  const diff = Number(b.difference_cents) || 0;
  const closed = b.status === "cerrado";
  const docsLote = Array.isArray(b.documents) ? b.documents : (Array.isArray(b.docs) ? b.docs : null);
  const hallazgosLote = docsLote ? {
    ext: docsLote.filter((d) => esExtemporaneo(d) && !esDuplicadoHallazgo(d)).length,
    dup: docsLote.filter((d) => esDuplicadoHallazgo(d)).length,
    rev: docsLote.filter((d) => d.status === "requiere_revision").length,
  } : null;
  return `<section class="card" aria-labelledby="lote-detalle-titulo">
    <h2 id="lote-detalle-titulo">${esc(b.folio || ("Lote " + b.id))} · ${esc(periodo(b))} ${badge(b.status)}
      ${b.is_complementary ? `<span class="badge badge--info">Complementario</span>` : ""}</h2>
    <p class="muted">Fuente: ${esc(b.funding_source_name || "—")}${b.close_reason ? ` · Motivo de cierre: ${esc(b.close_reason)}` : ""}</p>
    ${hallazgosLote ? `<div class="hallazgos" role="status"><div class="hallazgo hallazgo--info">
      <span class="badge badge--info">Hallazgos del lote</span>
      <p class="small">${hallazgosLote.ext} extemporáneo(s) · ${hallazgosLote.dup} duplicado(s) que no suman · ${hallazgosLote.rev} que requiere(n) revisión, de ${docsLote.length} comprobante(s) cargado(s).</p>
    </div></div>` : ""}
    <div class="totales">
      <div class="total"><p class="total__label">Esperado</p><p class="total__value">${money(b.expected_total_cents)}</p></div>
      <div class="total"><p class="total__label">Comprobantes</p><p class="total__value">${money(b.documents_total_cents)}</p></div>
      <div class="total"><p class="total__label">Banco</p><p class="total__value">${money(b.bank_total_cents)}</p></div>
      <div class="total"><p class="total__label">Conciliado</p><p class="total__value">${money(b.matched_total_cents)}</p></div>
      <div class="total ${diff ? "total--diff-bad" : "total--diff-ok"}"><p class="total__label">Diferencia</p>
        <p class="total__value">${money(diff)}</p>
        <p class="small">${diff ? "Diferencia por explicar antes de cerrar." : "Cuadra: sin diferencia."}</p></div>
    </div>
    <p class="muted small"><strong>Entrega para contabilidad:</strong> exporta la conciliación, los pendientes, las diferencias o la clasificación. Esto entrega información al contador; no es la contabilidad.</p>
    <div class="actions">
      <button class="btn btn--primary" type="button" data-batch-work="${esc(b.id)}">Ir a conciliar este lote</button>
      ${canCloseExport() ? `
        <button class="btn btn--ghost" type="button" data-export="csv:reconciliation">Exportar conciliación CSV</button>
        <button class="btn btn--ghost" type="button" data-export="xlsx:reconciliation">Exportar conciliación Excel</button>
        <button class="btn btn--ghost" type="button" data-export="csv:pending">Pendientes CSV</button>
        <button class="btn btn--ghost" type="button" data-export="csv:differences">Diferencias CSV</button>
        <button class="btn btn--ghost" type="button" data-export="xlsx:accounting">Clasificación contable Excel</button>
        <button class="btn btn--ghost" type="button" data-export="csv:manifiesto" title="Qué entró y qué quedó excluido, con motivo">Manifiesto de exportación CSV</button>
        <button class="btn btn--primary" type="button" id="btn-paquete-lote" title="ZIP con originales intactos, datos CSV/Excel y manifiesto con huellas">Paquete de salida del lote (ZIP)</button>` : ""}
      <button class="btn btn--ghost" type="button" id="btn-bank-rec">Conciliación bancaria formal</button>
    </div>
    <div id="bank-rec"></div>
    ${canCloseExport() && !closed ? `<form id="form-cerrar" style="margin-top:1.2rem">
      <h3>Cerrar lote</h3>
      ${diff ? `<p class="form-error">Este lote tiene una diferencia de ${money(diff)}. Para cerrarlo así, marca la autorización y escribe el motivo; quedará en auditoría.</p>` : ""}
      <div class="field"><label for="cerrar-motivo">Motivo del cierre ${diff ? "(obligatorio si hay diferencia)" : "(opcional)"}</label>
        <textarea id="cerrar-motivo" name="reason" placeholder="Ej. Cierre de mes revisado con el contador."></textarea></div>
      ${diff ? `<label class="check"><input type="checkbox" name="override" id="cerrar-override">
        Autorizo cerrar aunque exista diferencia, con el motivo escrito arriba</label>` : ""}
      <p class="form-error" id="cerrar-error" role="alert" hidden></p>
      <button class="btn btn--danger" type="submit">Cerrar lote</button></form>` : ""}
    ${canCloseExport() && closed ? `<form id="form-reabrir" style="margin-top:1.2rem">
      <h3>Reabrir lote</h3>
      <div class="field"><label for="reabrir-motivo">Motivo para reabrir (obligatorio)</label>
        <textarea id="reabrir-motivo" name="reason" required placeholder="Ej. Llegó un comprobante extemporáneo."></textarea></div>
      <p class="form-error" id="reabrir-error" role="alert" hidden></p>
      <div class="actions">
        <button class="btn btn--ghost" type="submit">Reabrir lote</button>
        <button class="btn btn--primary" type="button" id="btn-complementario">Crear lote complementario</button>
        <span class="muted small">Complementario: lote extra del mismo mes cerrado para documentos tardíos, sin reabrir el original.</span>
      </div></form>` : ""}
  </section>`;
}
function bankRecHtml(br) {
  const transitT = asList(br.transit_transactions), transitD = asList(br.transit_documents), resp = asList(br.por_responsable);
  return `<section class="card" style="margin-top:1rem"><h3>Conciliación bancaria formal · ${esc(br.batch_folio || "")}</h3>
    <p class="muted">${esc(br.explanation || "")}</p>
    <div class="totales">
      <div class="total"><p class="total__label">Saldo inicial</p><p class="total__value">${money(br.opening_balance_cents)}</p></div>
      <div class="total"><p class="total__label">Abonos</p><p class="total__value">${money(br.total_abonos_cents)}</p></div>
      <div class="total"><p class="total__label">Cargos</p><p class="total__value">${money(br.total_cargos_cents)}</p></div>
      <div class="total"><p class="total__label">Saldo final calculado</p><p class="total__value">${money(br.calculated_balance_cents)}</p></div>
      <div class="total"><p class="total__label">Saldo del estado</p><p class="total__value">${br.statement_balance_cents == null ? "No capturado" : money(br.statement_balance_cents)}</p></div>
      <div class="total ${br.balance_difference_cents ? "total--diff-bad" : "total--diff-ok"}"><p class="total__label">Diferencia de saldo</p><p class="total__value">${br.balance_difference_cents == null ? "—" : money(br.balance_difference_cents)}</p></div>
    </div>
    ${br.funding_type === "caja_chica" ? `<p><strong>Caja chica:</strong> fondo fijo ${money(br.fixed_fund_cents)} − comprobado ${money(br.comprobado_cents)} = <strong>por reponer ${money(br.por_reponer_cents)}</strong>; por comprobar ${money(br.por_comprobar_cents)}.</p>` : ""}
    <h4>Partidas en tránsito (sin emparejar todavía)</h4>
    <p class="muted small">Movimientos del banco sin comprobante y comprobantes sin cargo. No se borran: se explican o se arrastran al siguiente mes.</p>
    <p class="muted small">Movimientos sin conciliar: ${transitT.length} · Comprobantes sin cargo: ${transitD.length}</p>
    ${transitT.length ? `<ul>${transitT.map((t) => `<li>${fmtDate(t.txn_date)} · ${esc(t.description || "Movimiento")} · ${money(t.amount_cents)}</li>`).join("")}</ul>` : ""}
    ${transitD.length ? `<ul>${transitD.map((d) => `<li>${fmtDate(d.issued_at)} · ${esc(d.issuer_name || "Comprobante")} · ${money(d.total_cents)} · ${esc(d.responsible_name || "")}</li>`).join("")}</ul>` : ""}
    ${resp.length ? `<h4>Gastos por responsable</h4><div class="table-wrap"><table><thead><tr><th scope="col">Responsable</th><th scope="col" class="num">Comprobado</th><th scope="col" class="num">Por comprobar</th><th scope="col" class="num">Comprobantes</th></tr></thead>
      <tbody>${resp.map((r) => `<tr><td data-label="Responsable">${esc(r.responsible_name)}</td><td data-label="Comprobado" class="num">${money(r.comprobado_cents)}</td><td data-label="Por comprobar" class="num">${money(r.por_comprobar_cents)}</td><td data-label="Comprobantes" class="num">${esc(r.count)}</td></tr>`).join("")}</tbody></table></div>` : ""}
  </section>`;
}
async function loadBankRec(batchId, boxId) {
  const box = document.getElementById(boxId);
  if (!box) return;
  box.innerHTML = `<p class="muted" role="status">Calculando conciliación bancaria formal…</p>`;
  try { box.innerHTML = bankRecHtml(await api("/api/batches/" + encodeURIComponent(batchId) + "/bank-reconciliation")); }
  catch (err) { box.innerHTML = `<p class="form-error" role="alert">${esc(err.message)}</p>`; }
}
function bindBatchDetail(b) {
  const work = $("[data-batch-work]");
  const bankBtn = $("#btn-bank-rec");
  if (bankBtn) bankBtn.addEventListener("click", () => loadBankRec(b.id, "bank-rec"));
  if (work) work.addEventListener("click", () => { store.batchId = b.id; go("conciliacion"); });
  $$("[data-export]").forEach((btn) => btn.addEventListener("click", async () => {
    const [format, type] = btn.dataset.export.split(":");
    setBusy(btn, true, "Descargando…");
    try { await downloadExport(b.id, format, type); }
    catch (err) { toast(err.message, true); }
    finally { setBusy(btn, false); }
  }));
  const paqueteBtn = $("#btn-paquete-lote");
  if (paqueteBtn) paqueteBtn.addEventListener("click", async () => {
    setBusy(paqueteBtn, true, "Armando paquete…");
    try { await downloadPilotPackage(b.id); }
    catch (err) { toast(err.message, true); }
    finally { setBusy(paqueteBtn, false); }
  });
  const closeForm = $("#form-cerrar");
  if (closeForm) closeForm.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const f = formData(closeForm), errEl = $("#cerrar-error"); errEl.hidden = true;
    const diff = Number(b.difference_cents) || 0;
    const override = !!$("#cerrar-override")?.checked;
    try {
      if (diff && !override) throw new Error("Marca la autorización para cerrar con diferencia y escribe el motivo.");
      if (diff && !f.reason.trim()) throw new Error("Escribe el motivo del cierre con diferencia.");
      if (!await confirmDialog("Cerrar lote", diff
        ? `Vas a cerrar ${b.folio || "el lote"} con una diferencia de ${money(diff)}. Quedará registrado en auditoría.`
        : `Vas a cerrar ${b.folio || "el lote"}. Podrás reabrirlo con un motivo si hace falta.`, "Cerrar lote")) return;
      await api(`/api/batches/${encodeURIComponent(b.id)}/close`, { method: "POST", body: { reason: f.reason.trim(), override } });
      toast("Lote cerrado."); viewBatches();
    } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
  });
  const reopenForm = $("#form-reabrir");
  if (reopenForm) reopenForm.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const f = formData(reopenForm), errEl = $("#reabrir-error"); errEl.hidden = true;
    try {
      if (!f.reason.trim()) throw new Error("Escribe el motivo para reabrir el lote.");
      if (!await confirmDialog("Reabrir lote", "El lote volverá a estar abierto y se podrá modificar. El motivo quedará en auditoría.", "Reabrir")) return;
      await api(`/api/batches/${encodeURIComponent(b.id)}/reopen`, { method: "POST", body: { reason: f.reason.trim() } });
      toast("Lote reabierto."); viewBatches();
    } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
  });
  const comp = $("#btn-complementario");
  if (comp) comp.addEventListener("click", async () => {
    if (!await confirmDialog("Lote complementario", "Se creará un lote complementario ligado a este, para comprobantes extemporáneos sin tocar el lote cerrado.", "Crear complementario")) return;
    setBusy(comp, true, "Creando…");
    try {
      const created = await api(`/api/batches/${encodeURIComponent(b.id)}/complementary`, { method: "POST", body: {} });
      if (created && created.id) { store.batchId = created.id; state.batchDetailId = created.id; }
      toast("Lote complementario creado."); viewBatches();
    } catch (err) { toast(err.message, true); setBusy(comp, false); }
  });
}

/* ---------- Comprobantes ---------- */
async function viewDocuments() {
  loading("Cargando comprobantes…");
  try {
    await loadBatches();
    await loadSources(true);
    if (!state.batches.length) { vistaEl().innerHTML = noBatchHtml(); bindGoButtons(); return; }
    const loteActual = state.batches.find((b) => String(b.id) === String(store.batchId)) || {};
    if (docFilters.status === "duplicado") { docFilters.dupView = true; docFilters.status = ""; }
    const params = new URLSearchParams({ batch_id: store.batchId, include_summary: "1", sort: docFilters.sort, dir: docFilters.dir > 0 ? "asc" : "desc" });
    if (docFilters.q) params.set("q", docFilters.q);
    if (docFilters.dupView) { params.set("duplicates", "only"); if (docFilters.dupOf) params.set("duplicate_of", docFilters.dupOf); }
    else { params.set("duplicates", "exclude"); if (docFilters.status) params.set("status", docFilters.status); }
    pageParams("comprobantes", params); params.delete("q"); if (docFilters.q) params.set("q", docFilters.q);
    const docsResp = await api("/api/documents?" + params);
    const docsRaw = asList(docsResp.documents || docsResp);
    const docsSummary = docsResp.summary || {};
    pagerMeta("comprobantes", docsResp);
    if (state.docDetailId && (
      (state.docDetailTenantKey && state.docDetailTenantKey !== tenantKey()) ||
      (state.docDetailBatchId && String(state.docDetailBatchId) !== String(store.batchId)) ||
      (!docsRaw.some((d) => String(d.id) === String(state.docDetailId)) &&
        (!state.docDetailDocBatchId || String(state.docDetailDocBatchId) === String(store.batchId)))
    )) clearDocumentDetail();
    const sortHead = (key, label, cls = "") => `<th scope="col" class="${cls}"><button type="button" class="sort-btn" data-sort="${key}" aria-label="Ordenar por ${label}">${label}${docFilters.sort === key ? (docFilters.dir > 0 ? " ↑" : " ↓") : ""}</button></th>`;
    const docs = docFilters.dupView ? [] : docsRaw;
    const duplicadosVista = docFilters.dupView ? docsRaw : [];
    const docById = new Map(docsRaw.map((d) => [String(d.id), d]));
    const conteoDup = Number(docsSummary.duplicados || 0);
    const conteoExt = Number(docsSummary.extemporaneos || 0);
    const conteoPeriodo = Number(docsSummary.del_periodo || 0);
    const conteoOriginales = Number(docsSummary.originales || 0);
    const totalSinDup = docFilters.status
      ? Number((docsSummary.total_por_estado_cents || {})[docFilters.status] || 0)
      : Number(docsSummary.total_sin_duplicados_cents || 0);
    const dupCountDe = (d) => Number(d.duplicate_count ?? duplicados.filter((x) => String(x.duplicate_of || "") === String(d.id)).length) || 0;
    const originalDeDup = (d) => docById.get(String(d.duplicate_of || "")) || null;
    const hallazgoDup = (d) => hallazgosDe(d).find((f) => hallazgoCodigo(f) === "DUPLICADO") || {};
    const today = new Date().toISOString().slice(0, 10);
    vistaEl().innerHTML = `
      <section class="card"><div class="toolbar">
        ${batchSelectorHtml("docs-lote")}
        <div class="field"><label for="docs-estado">Estado</label>
          <select id="docs-estado">
            <option value="">Todos</option>
            ${["pendiente", "validado", "requiere_revision", "duplicado", "conciliado"].map((s) =>
              `<option value="${s}" ${docFilters.status === s ? "selected" : ""}>${STATUS[s][0]}</option>`).join("")}
          </select></div>
        <div class="field"><label for="docs-buscar">Buscar (emisor, folio, RFC, UUID)</label>
          <input id="docs-buscar" type="search" value="${esc(docFilters.q)}" placeholder="Escribe y pulsa Enter"></div>
      </div>
      <p class="muted small">Consulta el estado para saber qué sigue. Los duplicados no suman.</p>
      <details><summary>¿Qué significa cada estado?</summary>
        <p class="muted small"><strong>Estados:</strong> Pendiente = falta validar o aprobar · Validado = listo para conciliar · Requiere revisión = abre «Ver hallazgos» en su fila para ver qué corregir · Conciliado = ya emparejado con un movimiento. Los duplicados viven en «Ver duplicados» y no suman.</p>
      </details></section>

      ${canCapture() ? `<section class="card"><h2>Subir comprobantes</h2>
        <p class="muted">Sube CFDI y tickets. El original se conserva; los duplicados no suman.</p>
        <details><summary>¿Qué pasa con el original y los duplicados?</summary>
          <p>Puedes subir varios CFDI en XML, PDF o fotos de tickets. El original se guarda intacto. Si un comprobante ya existe, se marca como duplicado, se muestra en «Ver duplicados» y se conserva junto a su original.</p>
        </details>
        <form id="form-upload"><div class="toolbar">
          <div class="field"><label for="upload-files">Archivos (XML, PDF, JPG, PNG, HEIC, HEIF, AVIF, WEBP, TIFF, BMP, GIF)</label>
            <input id="upload-files" type="file" multiple required accept=".xml,.pdf,.jpg,.jpeg,.png,.webp,.heic,.heif,.avif,.tif,.tiff,.bmp,.gif,application/xml,text/xml,application/pdf,image/*"></div>
          ${fundingSelectorHtml("upload-fuente", loteActual.funding_source_id, "Origen del dinero para los archivos que subas")}
          <button class="btn btn--primary" type="submit" id="upload-btn">Subir al lote</button>
        </div><div id="upload-progress" hidden></div><p class="form-error" id="upload-error" role="alert" hidden></p>
        <p class="form-ok" id="upload-ok" role="status" hidden></p><div id="upload-summary"></div></form>
        <details style="margin-top:1rem"><summary><strong>Captura manual</strong> (ticket sin archivo)</summary>
        <form id="form-doc-manual" style="margin-top:1rem"><div class="grid-3">
          <div class="field"><label for="dm-emisor">Emisor</label><input id="dm-emisor" name="issuer_name" required placeholder="Nombre del negocio"></div>
          ${fundingSelectorHtml("dm-fuente", loteActual.funding_source_id, "Origen del dinero de esta captura manual")}
          <div class="field"><label for="dm-rfc">RFC del emisor</label><input id="dm-rfc" name="issuer_rfc" maxlength="13" placeholder="XAXX010101000" style="text-transform:uppercase"></div>
          <div class="field"><label for="dm-fecha">Fecha de emisión</label><input id="dm-fecha" name="issued_at" type="date" value="${today}" required></div>
          <div class="field"><label for="dm-folio">Folio</label><input id="dm-folio" name="folio" placeholder="Folio del ticket"></div>
          <div class="field"><label for="dm-categoria">Categoría</label><input id="dm-categoria" name="category" placeholder="Ej. Combustible, papelería…"></div>
          <div class="field"><label for="dm-total">Total (MXN)</label><input id="dm-total" name="total" inputmode="decimal" required placeholder="0.00"></div>
          <div class="field"><label for="dm-subtotal">Subtotal (MXN, opcional)</label><input id="dm-subtotal" name="subtotal" inputmode="decimal" placeholder="0.00"></div>
          <div class="field"><label for="dm-iva">IVA (MXN, opcional)</label><input id="dm-iva" name="iva" inputmode="decimal" placeholder="0.00"></div>
          <div class="field"><label for="dm-ieps">IEPS (MXN, opcional)</label><input id="dm-ieps" name="ieps" inputmode="decimal" placeholder="0.00"></div>
          <div class="field"><label for="dm-descuento">Descuento (MXN, opcional)</label><input id="dm-descuento" name="discount" inputmode="decimal" placeholder="0.00"></div>
          <div class="field"><label for="dm-responsable">Responsable (quién gastó)</label><input id="dm-responsable" name="responsible_name" placeholder="Nombre"></div>
          <div class="field"><label for="dm-cuenta">Cuenta contable</label><input id="dm-cuenta" name="accounting_account" placeholder="Ej. 601-01"></div>
          <div class="field"><label for="dm-centro">Centro de costo</label><input id="dm-centro" name="cost_center" placeholder="Ej. Administración"></div>
          <div class="field field--full"><label for="dm-desc">Descripción</label><input id="dm-desc" name="description" placeholder="¿De qué fue el gasto?"></div>
        </div>
        <p class="form-error" id="dm-error" role="alert" hidden></p>
        <button class="btn btn--primary" type="submit">Guardar comprobante</button></form></details>
      </section>` : ""}

      <section class="card">
        <div class="dup-toggle" role="group" aria-label="Ver originales o duplicados">
          <button class="btn ${docFilters.dupView ? "btn--ghost" : "btn--primary"}" type="button" id="docs-ver-originales" aria-pressed="${!docFilters.dupView}">Originales (${conteoOriginales})</button>
          <button class="btn ${docFilters.dupView ? "btn--primary" : "btn--ghost"}" type="button" id="docs-ver-duplicados" aria-pressed="${docFilters.dupView}">Ver duplicados (${conteoDup})</button>
        </div>
        ${docFilters.dupView ? `<h2>Duplicados del lote (${pagerState("comprobantes").total}${docFilters.dupOf ? " de un comprobante" : ""})</h2>
        <p class="muted small">Los duplicados no suman y se conservan con su original. Si una compra válida se marcó por error, solicita revisión al administrador.</p>
        <details><summary>¿Por qué aparece como duplicado?</summary>
          <p class="muted small">Dos compras legítimas del mismo día, proveedor y total pueden parecer duplicadas. Revisa el original; solicita «No es duplicado» con motivo y solo el administrador decide si vuelve a contar. ${docFilters.dupOf ? `Estás viendo los duplicados de <strong>${esc(originalDeDup(duplicadosVista[0] || {})?.issuer_name || originalDeDup(duplicadosVista[0] || {})?.file_name || "un comprobante")}</strong>. <button class="btn btn--ghost btn--sm" type="button" id="docs-dup-todos">Ver todos los duplicados</button>` : ""}</p>
        </details>
        ${duplicadosVista.length ? `<div class="table-wrap"><table>
          <thead><tr><th scope="col">#</th><th scope="col">Duplicado</th><th scope="col">Fecha</th><th scope="col">Folio / UUID</th><th scope="col">Original</th><th scope="col">Motivo</th><th scope="col" class="num">Total (no suma)</th><th scope="col">Acciones</th></tr></thead>
          <tbody>${duplicadosVista.map((d, i) => { const o = originalDeDup(d); const f = hallazgoDup(d); return `<tr class="summary-duplicate"><td data-label="#">${i + 1}</td>
            <td data-label="Duplicado"><strong>${esc(d.issuer_name || "Sin emisor")}</strong>${d.file_name ? `<br><span class="muted small">${esc(d.file_name)}</span>` : ""}${d.issuer_rfc ? `<br><span class="muted small">${esc(d.issuer_rfc)}</span>` : ""}<br><span class="badge badge--bad">Duplicado</span></td>
            <td data-label="Fecha" class="nowrap">Ticket: ${fmtDate(d.issued_at)}${d.created_at ? `<br><span class="muted small">Subido: ${fmtDate(d.created_at)}</span>` : ""}</td>
            <td data-label="Folio / UUID">${esc(d.folio || "—")}${d.uuid ? `<br><span class="muted small">${esc(d.uuid)}</span>` : ""}</td>
            <td data-label="Original">${o ? `<strong>${esc(o.issuer_name || o.file_name || "Comprobante original")}</strong>${o.folio ? `<br><span class="muted small">Folio ${esc(o.folio)}</span>` : ""}` : `<span class="muted small">En otro lote${f.duplicate_batch_folio ? `: <strong>${esc(f.duplicate_batch_folio)}</strong>` : ""}${f.duplicate_period ? ` (${esc(periodoHallazgo(f.duplicate_period))})` : ""}</span>`}
              ${d.duplicate_of ? `<br><button class="btn btn--ghost btn--sm" type="button" data-doc="${esc(d.duplicate_of)}" aria-label="Ver comprobante original">Ver original</button>` : ""}</td>
            <td data-label="Motivo">Ya estaba subido; no cuenta en los totales.${d.duplicate_review && d.duplicate_review.status === "pendiente" ? `<br><span class="small"><strong>Solicitud “no es duplicado” pendiente</strong> de ${esc(d.duplicate_review.requested_by_name || "—")}: espera la decisión del administrador.</span>` : d.duplicate_review && d.duplicate_review.status === "rechazado" ? `<br><span class="small">Solicitud “no es duplicado” rechazada: sigue duplicado.</span>` : ""}${hallazgosBotonHtml(d, o ? (o.file_name || o.issuer_name || "") : "") ? `<br>${hallazgosBotonHtml(d, o ? (o.file_name || o.issuer_name || "") : "")}` : ""}</td>
            <td data-label="Total (no suma)" class="num"><span class="dup-total">${money(d.total_cents)}</span><br><span class="muted small">no suma</span></td>
            <td data-label="Acciones" class="cell-actions"><button class="btn btn--ghost btn--sm" type="button" data-doc="${esc(d.id)}" aria-label="Ver duplicado y su archivo">Ver</button><button class="btn btn--ghost btn--sm" type="button" data-hallazgos="${esc(d.id)}" aria-haspopup="dialog">${d.duplicate_review && d.duplicate_review.status === "pendiente" ? "Decidir no duplicado" : "No es duplicado"}</button></td></tr>`; }).join("")}</tbody></table></div>`
        : emptyState(docFilters.dupOf ? "Este comprobante ya no tiene duplicados en el lote" : "Sin duplicados en este lote", "No hay comprobantes repetidos que mostrar. Los originales están en la tabla principal.", `<button class="btn btn--primary" type="button" id="docs-dup-volver">Volver a originales</button>`)}
        ` : `<h2>Comprobantes del lote (${pagerState("comprobantes").total})</h2>
        ${conteoOriginales ? `<p class="muted small">En esta tabla solo van originales: ${conteoPeriodo} del periodo · ${conteoExt} extemporáneo(s) · <strong>total en lista sin duplicados: ${money(totalSinDup)}</strong>.${conteoDup ? ` Hay ${conteoDup} duplicado(s) fuera de la tabla, que no suman.` : " Sin duplicados en este lote."}</p>` : ""}
        ${docs.length ? `<div class="table-wrap"><table>
          <thead><tr>${sortHead("escaneo", "#")}${sortHead("emisor", "Emisor")}${sortHead("fecha", "Fecha")}${sortHead("folio", "Folio / UUID")}${sortHead("estado", "Estado")}${sortHead("total", "Total", "num")}<th scope="col">Acciones</th></tr></thead>
          <tbody>${docs.map((d, i) => { const nd = dupCountDe(d); return `<tr><td data-label="#">${i + 1}</td>
            <td data-label="Emisor"><strong>${esc(d.issuer_name || "Sin emisor")}</strong>${d.file_name ? `<br><span class="muted small">${esc(d.file_name)}</span>` : ""}
              ${d.issuer_rfc ? `<br><span class="muted small">${esc(d.issuer_rfc)}</span>` : ""}
              ${d.category ? `<br><span class="muted small">${esc(d.category)}</span>` : ""}
              ${nd ? `<br><button class="badge badge--bad dup-badge" type="button" data-dup-of="${esc(d.id)}" aria-label="Ver ${nd} duplicado(s) de este comprobante">Tiene ${nd} duplicado${nd === 1 ? "" : "s"} · Ver</button>` : ""}
</td>
            <td data-label="Fecha" class="nowrap">Ticket: ${fmtDate(d.issued_at)}${d.created_at ? `<br><span class="muted small">Subido: ${fmtDate(d.created_at)}</span>` : ""}</td>
            <td data-label="Folio / UUID">${esc(d.folio || "—")}${d.uuid ? `<br><span class="muted small">${esc(d.uuid)}</span>` : ""}</td>
            <td data-label="Estado">${estadoCompactoHtml(d)}</td>
            <td data-label="Total" class="num"><strong>${money(d.total_cents)}</strong></td>
            <td data-label="Acciones" class="cell-actions">
              ${hallazgosBotonHtml(d)}<button class="btn btn--ghost btn--sm" type="button" data-doc="${esc(d.id)}" aria-label="Ver datos y original">Ver</button>
            </td></tr>`; }).join("")}</tbody></table></div>`
        : emptyState("Sin comprobantes originales con ese filtro", conteoDup ? `No hay originales con ese filtro, pero sí ${conteoDup} duplicado(s) en el lote: míralos en “Ver duplicados”.` : "Sube CFDI o tickets a este lote, o cambia el filtro de estado y la búsqueda.", (docFilters.status || docFilters.q) ? `<button class="btn btn--primary" type="button" id="docs-quitar-filtro">Quitar filtro y ver todos</button>` : "")}
        `}
      ${pagerHtml("comprobantes")}</section>
      <div id="doc-detalle"></div>`;

    bindBatchSelector("docs-lote", () => { docFilters.dupOf = ""; pagerState("comprobantes").page = 1; viewDocuments(); });
    bindPager("comprobantes", viewDocuments);
    const quitarFiltro = $("#docs-quitar-filtro");
    if (quitarFiltro) quitarFiltro.addEventListener("click", () => { clearDocumentDetail(); docFilters.status = ""; docFilters.q = ""; docFilters.dupView = false; docFilters.dupOf = ""; pagerState("comprobantes").page = 1; viewDocuments(); });
    $$("[data-sort]").forEach((b) => b.addEventListener("click", () => {
      if (docFilters.sort === b.dataset.sort) docFilters.dir *= -1;
      else { docFilters.sort = b.dataset.sort; docFilters.dir = 1; }
      pagerState("comprobantes").page = 1; viewDocuments();
    }));
    $("#docs-estado").addEventListener("change", (e) => {
      clearDocumentDetail();
      if (e.target.value === "duplicado") { docFilters.dupView = true; docFilters.dupOf = ""; docFilters.status = ""; }
      else { docFilters.dupView = false; docFilters.dupOf = ""; docFilters.status = e.target.value; }
      pagerState("comprobantes").page = 1; viewDocuments();
    });
    const verOrig = $("#docs-ver-originales"), verDup = $("#docs-ver-duplicados");
    if (verOrig) verOrig.addEventListener("click", () => { clearDocumentDetail(); docFilters.dupView = false; docFilters.dupOf = ""; pagerState("comprobantes").page = 1; viewDocuments(); });
    if (verDup) verDup.addEventListener("click", () => { clearDocumentDetail(); docFilters.dupView = true; docFilters.dupOf = ""; docFilters.status = ""; pagerState("comprobantes").page = 1; viewDocuments(); });
    $$("[data-dup-of]").forEach((b) => b.addEventListener("click", () => { clearDocumentDetail(); docFilters.dupView = true; docFilters.dupOf = b.dataset.dupOf; docFilters.status = ""; pagerState("comprobantes").page = 1; viewDocuments(); }));
    const dupTodos = $("#docs-dup-todos"); if (dupTodos) dupTodos.addEventListener("click", () => { clearDocumentDetail(); docFilters.dupOf = ""; pagerState("comprobantes").page = 1; viewDocuments(); });
    const dupVolver = $("#docs-dup-volver"); if (dupVolver) dupVolver.addEventListener("click", () => { clearDocumentDetail(); docFilters.dupView = false; docFilters.dupOf = ""; pagerState("comprobantes").page = 1; viewDocuments(); });
    $("#docs-buscar").addEventListener("keydown", (e) => {
      if (e.key === "Enter") { clearDocumentDetail(); docFilters.q = e.target.value.trim(); pagerState("comprobantes").page = 1; viewDocuments(); }
    });
    const upload = $("#form-upload");
    if (upload) upload.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const files = $("#upload-files").files;
      const errEl = $("#upload-error"), okEl = $("#upload-ok");
      errEl.hidden = true; okEl.hidden = true;
      if (!files.length) { errEl.textContent = "Elige al menos un archivo."; errEl.hidden = false; return; }
      const btn = $("#upload-btn"); setBusy(btn, true, "Procesando…");
      const startedAt = performance.now();
      const elapsed = () => { const sec = Math.floor((performance.now() - startedAt) / 1000); return Math.floor(sec / 60) + ":" + String(sec % 60).padStart(2, "0"); };
      const timer = setInterval(() => { const el = $("#upload-progress .progress-label"); if (el) el.textContent = el.textContent.replace(/Tiempo: [0-9]+:[0-9]{2}/, "Tiempo: " + elapsed()); }, 1000);
      try {
        const docs = [], errors = [], list = Array.from(files);
        let totalLeidoBackend = 0;
        for (let i = 0; i < list.length; i++) {
          const fd = new FormData();
          fd.append("batch_id", store.batchId);
          fd.append("funding_source_id", ($("#upload-fuente") || {}).value || "");
          fd.append("files", list[i]);
          const base = Math.round(i * 100 / list.length);
          showUploadProgress($("#upload-progress"), base, `Procesando ticket ${i + 1} de ${list.length}: ${list[i].name}… Tiempo: ${elapsed()}`);
          try {
            const r = await apiUpload("/api/documents/upload", fd, (pct) => {
              const overall = Math.min(99, Math.round(((i + pct / 100) * 100) / list.length));
              showUploadProgress($("#upload-progress"), overall, pct >= 100
                ? `Leyendo con IA ticket ${i + 1} de ${list.length}: ${list[i].name}… Tiempo: ${elapsed()}`
                : `Subiendo ticket ${i + 1} de ${list.length}: ${list[i].name}… Tiempo: ${elapsed()}`);
            });
            docs.push(...(r.documents || asList(r)));
            errors.push(...(r.errors || []));
            totalLeidoBackend += Number((r.summary || {}).total_leido_sin_duplicados_cents || 0);
          } catch (err) { errors.push(list[i].name + ": " + err.message); }
          showUploadProgress($("#upload-progress"), Math.round((i + 1) * 100 / list.length), `Ticket ${i + 1} de ${list.length} terminado. Tiempo: ${elapsed()}`);
        }
        const missing = (d) => [!d.issuer_name && "emisor", !d.issued_at && "fecha", !(Number(d.total_cents) > 0) && "total", !d.issuer_rfc && "RFC", !d.folio && !d.uuid && "folio"].filter(Boolean);
        const esRfcDistinto = (d) => d.deductible === false && /RFC receptor del CFDI/.test(d.review_reason || d.deductible_reason || "");
        const noEsComprobante = (d) => /no parece una factura ni un ticket/i.test(d.review_reason || "");
        const classify = (d) => d.status === "duplicado" ? ["Duplicado", "badge--bad"]
          : d.extraction_status === "error" ? ["Error de lectura", "badge--bad"]
          : noEsComprobante(d) ? ["No es factura/ticket", "badge--bad"]
          : esRfcDistinto(d) && !missing(d).length ? ["Completo · No deducible", "badge--warn"]
          : d.status === "requiere_revision" || missing(d).length ? ["Incompleto / revisar", "badge--warn"]
          : ["Leído sin error", "badge--ok"];
        const counts = { ok: 0, review: 0, dup: 0, noFactura: 0 };
        docs.forEach((d) => { const c = classify(d)[0]; if (c.startsWith("Leído")) counts.ok++; else if (c === "Duplicado") counts.dup++; else if (c === "No es factura/ticket") counts.noFactura++; else counts.review++; });
        const byId = new Map(docs.map((d) => [String(d.id), d]));
        const ordered = [];
        docs.filter((d) => d.status !== "duplicado").forEach((d) => {
          ordered.push(d);
          docs.filter((x) => x.status === "duplicado" && String(x.duplicate_of || "") === String(d.id)).forEach((x) => ordered.push(x));
        });
        docs.filter((d) => !ordered.includes(d)).forEach((d) => ordered.push(d));
        clearInterval(timer);
        const dupErrors = errors.filter((e) => /ya se había subido|mismo contenido/i.test(e));
        const realErrors = errors.filter((e) => !/ya se había subido|mismo contenido/i.test(e));
        const totalLeido = totalLeidoBackend;
        const conteoExtSubida = docs.filter((d) => esExtemporaneo(d)).length;
        okEl.textContent = `Resumen de lectura en ${elapsed()} min: ${files.length} archivo(s) · ${counts.ok} leído(s) sin error · ${counts.review} incompleto(s) o por revisar · ${counts.noFactura} no son factura/ticket · ${conteoExtSubida} extemporáneo(s) · ${counts.dup + dupErrors.length} duplicado(s) · ${realErrors.length} con error y no guardado(s) · Monto total leído (sin duplicados): ${money(totalLeido)}.`;
        okEl.hidden = false;
        $("#upload-summary").innerHTML = `<div class="table-wrap" style="margin-top:1rem"><table class="summary-table">
          <thead><tr><th scope="col">Archivo / emisor</th><th scope="col">Resultado</th><th scope="col">Qué falta o motivo</th><th scope="col" class="num">Total</th><th scope="col">Acción</th></tr></thead>
          <tbody>${ordered.map((d) => { const [label, cls] = classify(d); const falta = missing(d);
            return `<tr class="${d.status === "duplicado" ? "summary-duplicate" : ""}"><td data-label="Archivo">${d.status === "duplicado" ? "↳ " : ""}<strong>${esc(d.file_name || d.issuer_name || "Comprobante")}</strong>${d.issuer_name ? `<br><span class="muted small">${esc(d.issuer_name)}</span>` : ""}</td>
            <td data-label="Resultado"><span class="badge ${cls}">${label}</span>${d.status === "duplicado" ? "" : hallazgoBadgesHtml(d)}</td>
            <td data-label="Motivo">${esc(d.status === "duplicado" ? "No cuenta en los totales." : falta.length ? "Incompleto porque falta: " + falta.join(", ") + "." : d.review_reason ? "Requiere revisión: abre Ver hallazgos." : "Datos completos")}${hallazgosBotonHtml(d, byId.get(String(d.duplicate_of)) ? (byId.get(String(d.duplicate_of)).file_name || "") : "") ? `<br>${hallazgosBotonHtml(d, byId.get(String(d.duplicate_of)) ? (byId.get(String(d.duplicate_of)).file_name || "") : "")}` : ""}</td>
            <td data-label="Total" class="num"><strong>${money(d.total_cents)}</strong></td>
            <td data-label="Acción"><button class="btn btn--ghost btn--sm" type="button" data-summary-doc="${esc(d.id)}">Ver y corregir</button></td></tr>`; }).join("")}
          ${errors.map((e) => { const dup = /ya se había subido|mismo contenido/i.test(e); return `<tr class="${dup ? "summary-duplicate" : ""}"><td data-label="Archivo"><strong>${dup ? "Archivo duplicado" : "Archivo no guardado"}</strong></td><td data-label="Resultado"><span class="badge ${dup ? "badge--warn" : "badge--bad"}">${dup ? "Duplicado" : "Error"}</span></td><td data-label="Motivo" class="cell-memo" colspan="3">${memoCeldaHtml({ titulo: "Motivo del archivo no guardado", secciones: [["Motivo", e]] })}</td></tr>`; }).join("")}
          </tbody></table></div>
          <div class="actions" style="margin-top:1rem"><button class="btn btn--primary" type="button" id="upload-refresh">Ver lista actualizada del lote</button></div>`;
        $$("[data-summary-doc]").forEach((b) => b.addEventListener("click", () => showDocument(b.dataset.summaryDoc)));
        $("#upload-refresh").addEventListener("click", viewDocuments);
        toast("Lectura terminada. Revisa el resumen.");
      } catch (err) { clearInterval(timer); errEl.textContent = err.message + " Tiempo: " + elapsed() + " min."; errEl.hidden = false; }
      finally { setBusy(btn, false); }
    });
    const manual = $("#form-doc-manual");
    if (manual) manual.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(manual), errEl = $("#dm-error"); errEl.hidden = true;
      try {
        const opt = (v, label) => v.trim() ? requireCents({ v }, "v", label, true) : 0;
        await api("/api/documents/manual", { method: "POST", body: {
          batch_id: isNaN(Number(store.batchId)) ? store.batchId : Number(store.batchId),
          funding_source_id: ($("#dm-fuente") || {}).value || f.funding_source_id || "",
          kind: "ticket", issuer_name: f.issuer_name.trim(), issuer_rfc: f.issuer_rfc.trim().toUpperCase(),
          folio: f.folio.trim(), issued_at: f.issued_at, category: f.category.trim(),
          description: f.description.trim(), currency: "MXN",
          total_cents: requireCents(f, "total", "Total"),
          subtotal_cents: opt(f.subtotal, "Subtotal"),
          iva_cents: opt(f.iva, "IVA"), ieps_cents: opt(f.ieps, "IEPS"),
          tax_cents: opt(f.iva, "IVA") + opt(f.ieps, "IEPS"),
          discount_cents: opt(f.discount, "Descuento"),
          responsible_name: f.responsible_name.trim(), accounting_account: f.accounting_account.trim(), cost_center: f.cost_center.trim(),
        } });
        toast("Comprobante guardado."); viewDocuments();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    $$("[data-doc]").forEach((b) => b.addEventListener("click", () => showDocument(b.dataset.doc)));
    const vs=$("#verify-sat"); if(vs) vs.addEventListener("click",async()=>{setBusy(vs,true,"Consultando SAT…");try{const d=await api("/api/documents/"+encodeURIComponent(state.docDetailId)+"/verify-sat",{method:"POST",body:{}});toast(d.sat_message||"Consulta SAT terminada.");showDocument(state.docDetailId,true);}catch(e){toast(e.message,true);setBusy(vs,false);}});
    if (state.docDetailId) showDocument(state.docDetailId, true);
  } catch (err) { errorBox(err, "comprobantes"); }
}

async function showDocument(id, keepScroll) {
  if (String(state.docDetailId || "") !== String(id)) state.docDetailDocBatchId = "";
  state.docDetailId = id;
  state.docDetailBatchId = String(store.batchId || "");
  state.docDetailTenantKey = tenantKey();
  const box = $("#doc-detalle");
  if (!box) return;
  box.innerHTML = `<div class="loading-box" role="status"><div class="spinner" aria-hidden="true"></div><p>Cargando comprobante y su original…</p></div>`;
  if (!keepScroll) box.scrollIntoView({ behavior: "smooth", block: "start" });
  try {
    await loadSources(true);
    const d = await api("/api/documents/" + encodeURIComponent(id));
    state.docDetailDocBatchId = String(d.batch_id || store.batchId || "");
    const editable = canCapture() && d.status !== "conciliado" && d.status !== "duplicado";
    const hallazgos = hallazgosDe(d);
    const hallazgoPeriodo = esExtemporaneo(d);
    const gastoPropio = !!d.created_by && String(d.created_by) === String((store.user || {}).id || "");
    const sinFondos = hallazgos.some((f) => f.code === "SIN_FONDOS_FUENTE");
    const puedeDecidirGasto = isAdmin() && !gastoPropio;
    const dupOf = d.duplicate_of || (hallazgos.find((f) => f.duplicate_of) || {}).duplicate_of || null;
    const motivoYaEnHallazgo = !!(d.review_reason && (hallazgos.some((f) => f.message && (String(f.message).includes(d.review_reason) || d.review_reason.includes(String(f.message)))) || (esDuplicadoDefinido(d) && /duplicado|mismo comprobante|ya (estaba|existe|registrado)/i.test(d.review_reason))));
    const lotePeriodoTxt = [d.batch_folio, (d.batch_period_year ? periodo({ period_year: d.batch_period_year, period_month: d.batch_period_month }) : "")].filter(Boolean).join(" · ") || "—";
    const rfcDistinto = d.deductible === false && /RFC receptor del CFDI/.test(d.review_reason || "");
    const avanzadoAbierto = d.status === "requiere_revision" || /RFC|CFDI|UUID/i.test(d.review_reason || "");
    const motivoTxt = rfcDistinto ? "Lectura completa · No deducible por RFC receptor: " : "Motivo de revisión: ";
    box.innerHTML = `<section class="card" aria-labelledby="doc-titulo">
      <h2 id="doc-titulo">${esc(d.issuer_name || "Comprobante")} ${badge(d.status)}</h2>
      ${hallazgoHtml(d)}
      ${dupOf ? `<p><button class="btn btn--ghost btn--sm" type="button" data-doc="${esc(dupOf)}">Ver el original</button></p>` : ""}
      ${d.review_reason && !motivoYaEnHallazgo ? `<p class="form-error">${motivoTxt}${esc(d.review_reason)}</p>` : ""}
      ${canCapture() && d.has_original && (d.status === "requiere_revision" || d.status === "pendiente") ? `
        <p><button class="btn btn--primary" type="button" id="doc-reprocess">Volver a leer con IA</button>
        <span class="muted small">Lee el original ya guardado, sin volver a subirlo y sin alterarlo.</span></p>
        <p class="form-error" id="doc-reprocess-error" role="alert" hidden></p>` : ""}
      ${noDuplicadoHtml(d)}
      <div class="doc-detail">
        <div>
          <dl class="dl">
            <dt>Emisor</dt><dd>${esc(d.issuer_name || "—")} ${d.issuer_rfc ? "(" + esc(d.issuer_rfc) + ")" : ""}</dd>
            <dt>Fecha del ticket</dt><dd>${fmtDate(d.issued_at)}</dd>
            <dt>Fecha de subida</dt><dd>${d.created_at ? fmtDateTime(d.created_at) : "—"}</dd>
            <dt>Lote y periodo</dt><dd>${esc(lotePeriodoTxt)}</dd>
            <dt>Origen del dinero</dt><dd>${d.funding_source_name ? `${esc(d.funding_source_name)} ${badge(d.funding_type || "")}${d.funding_responsible_name ? " · " + esc(d.funding_responsible_name) : ""}` : "Sin origen registrado (manda la fuente del lote)"}</dd>
            <dt>Folio</dt><dd>${esc(d.folio || "—")}</dd>
            <dt>Categoría</dt><dd>${esc(d.category || "—")}</dd>
            <dt>Descripción</dt><dd>${esc(d.description || "—")}</dd>
            <dt>Subtotal</dt><dd>${money(d.subtotal_cents)}</dd>
            <dt>Impuestos</dt><dd>${money(d.tax_cents)}</dd>
            <dt>Descuento</dt><dd>${money(d.discount_cents)}</dd>
            <dt>Total</dt><dd><strong>${money(d.total_cents)} ${esc(d.currency || "MXN")}</strong></dd>
            <dt>Aprobación</dt><dd>${d.approval_status ? badge(d.approval_status) : `<span class="badge badge--neutral">Sin dato de aprobación</span>`}${d.approver_name ? ` por ${esc(d.approver_name)}` : ""}${d.approved_at ? ` · ${fmtDateTime(d.approved_at)}` : ""}${d.approval_reason ? `<br><span class="muted small">${esc(d.approval_reason)}</span>` : ""}</dd>
          </dl>
          <details class="avanzado" ${avanzadoAbierto ? "open" : ""}>
            <summary>Datos avanzados (CFDI, impuestos, custodia)</summary>
            <dl class="dl">
            <dt>Receptor RFC</dt><dd>${esc(d.receiver_rfc || "—")}</dd>
            <dt>UUID</dt><dd>${esc(d.uuid || "—")}</dd>
            <dt>Tipo</dt><dd>${esc(d.kind || "—")}</dd>
            <dt>Forma / método pago</dt><dd>${esc(d.payment_form || "—")} / ${esc(d.payment_method || "—")}${d.missing_complement ? ` <span class="badge badge--warn">Falta complemento de pago</span>` : ""}</dd>
            <dt>Uso CFDI</dt><dd>${esc(d.cfdi_use || "—")}</dd>
            <dt>Estado CFDI</dt><dd>${badge(d.cfdi_status || "desconocido")} <span class="muted small">${esc(d.sat_message || "SAT apagado en desarrollo; se activa cuando se necesite")}</span> ${canCloseExport() ? `<button class="btn btn--ghost btn--sm" type="button" id="verify-sat">Verificar en SAT</button>` : ""}</dd>
            <dt>Sello CFDI</dt><dd>${esc({verificado:"Verificado (cadena original + certificado)",invalido:"Inválido",sin_verificar:"Sin verificar",no_aplica:"No aplica"}[d.cfdi_seal_status] || "Sin verificar")} <span class="muted small">${esc(d.cfdi_seal_message || "")}</span></dd>
            <dt>Lista 69-B</dt><dd>${esc({no_listado:"Emisor no listado",presunto:"Emisor presunto",definitivo:"Emisor definitivo",sin_verificar:"Sin verificar"}[d.efos_status] || "Sin verificar")} <span class="muted small">${esc(d.efos_message || "Sin lista 69-B importada ningún emisor se marca limpio.")}</span></dd>
            <dt>Tipo CFDI</dt><dd>${esc({ I: "I · Ingreso (gasto de compra)", E: "E · Egreso (nota de crédito)", P: "P · Pago (complemento REP)", N: "N · Nómina", T: "T · Traslado" }[d.cfdi_type] || "Sin tipo CFDI")}${d.cfdi_relation_type ? ` · relación ${esc(d.cfdi_relation_type)}` : ""}</dd>
            <dt>CFDI relacionado</dt><dd>${(d.related_uuids || []).length ? esc((d.related_uuids || []).join(", ")) : "—"}</dd>
            <dt>IVA leído / IEPS</dt><dd>${money(d.iva_cents)} / ${money(d.ieps_cents)}${Number(d.tax_cents) > 0 && !Number(d.iva_cents) && !Number(d.ieps_cents) ? ` <span class="badge badge--warn">Impuestos sin desglosar: confirma IVA e IEPS contra el original</span>` : ""}</dd>
            <dt>Complemento de pago</dt><dd>${d.payment_complement_uuid ? esc(d.payment_complement_uuid) : d.has_payment_complement ? "Registrado" : "Sin registrar"}</dd>
            <dt>Retenciones ISR / IVA</dt><dd>${money(d.retention_isr_cents)} / ${money(d.retention_iva_cents)}</dd>
            <dt>Cuenta / centro costo</dt><dd>${esc(d.accounting_account || "—")} / ${esc(d.cost_center || "—")}</dd>
            <dt>Deducible</dt><dd>${d.deductible ? "Sí" : "No"}${d.deductible_reason && d.deductible_reason !== d.review_reason ? ` · ${esc(d.deductible_reason)}` : ""}</dd>
            <dt>IVA acreditable / por acreditar / no</dt><dd>${money(d.creditable_iva_cents)} / ${money(d.pending_creditable_iva_cents)} / ${money(d.non_creditable_iva_cents)}${Number(d.pending_creditable_iva_cents) > 0 ? ` <span class="muted small">(PPD sin complemento: se acredita al ligarse el REP)</span>` : ""}</dd>
            <dt>Procedencia de lectura</dt><dd>${esc(d.extraction_provenance || "—")}</dd>
            <dt>Foto cruda de lectura</dt><dd>${d.extraction_raw_snapshot ? `<code>${esc(d.extraction_raw_snapshot)}</code>` : "—"}</dd>
            <dt>Responsable</dt><dd>${esc(d.responsible_name || "—")}</dd>
            <dt>Custodia del original</dt><dd>Origen: ${esc(d.origin || "—")}${d.spot_check_required ? ` <span class="badge badge--info">Revisión de muestra · no aprueba el gasto</span>` : ""}${d.spot_check_verdict ? ` · Revisado por ${esc(d.spot_checked_by_name || "")}: <strong>${esc(d.spot_check_verdict)}</strong>` : d.spot_check_required && canSpotCheck() && String(d.created_by || "") !== String((store.user || {}).id || "") ? ` <button class="btn btn--ghost btn--sm" type="button" data-spot="correcto">Lectura correcta</button> <button class="btn btn--ghost btn--sm" type="button" data-spot="incorrecto">Lectura incorrecta</button>` : ""}</dd>
            <dt>Lectura del documento</dt><dd>${esc(d.extraction_status || "—")}</dd>
            <dt>Archivo</dt><dd>${esc(d.file_name || "—")}</dd>
            <dt>Huella del archivo (SHA-256)</dt><dd><code>${esc(d.sha256 || "—")}</code></dd>
            </dl>
          </details>
          ${d.approval_status === "pendiente" && !puedeDecidirGasto ? `<div class="hallazgos" role="status"><div class="hallazgo hallazgo--warn">
            <span class="badge badge--warn">Esperando aprobación</span>
            <p>${gastoPropio ? "Lo capturaste tú: nadie aprueba lo suyo. Lo decide otro administrador." : hallazgoPeriodo ? "Este comprobante es de otro periodo y queda esperando al administrador para su aprobación." : "Este comprobante queda esperando al administrador para su aprobación."} No tienes que hacer nada más por ahora.</p>
          </div></div>` : ""}
          ${puedeDecidirGasto && d.approval_status === "pendiente" ? `<form id="form-approval" style="margin-top:1.2rem">
            <h3>Aprobación del gasto</h3>
            <p class="muted small">${hallazgoPeriodo ? "Este comprobante es de otro periodo (extemporáneo)." : "Este gasto espera tu decisión como administrador."} Escribe el motivo: es obligatorio al aprobar y al rechazar, y queda en auditoría. No puedes aprobar un gasto que tú capturaste.</p>
            <div class="field"><label for="ap-reason">Motivo (obligatorio)</label><input id="ap-reason" name="reason" required placeholder="Motivo de aprobación o rechazo"></div>
            ${sinFondos ? `<p class="form-error">Sin fondos suficientes en el origen: no se puede aprobar hasta resolverlo. Sí puedes rechazarlo con motivo.</p>` : ""}
            <p class="form-error" id="ap-error" role="alert" hidden></p>
            <div class="actions"><button class="btn btn--primary" type="submit" data-decision="aprobado" ${sinFondos ? "disabled title=\"Sin fondos suficientes\"" : ""}>Aprobar</button>
            <button class="btn btn--danger" type="submit" data-decision="rechazado">Rechazar</button></div></form>` : ""}
          ${reversalHtml(d)}
          ${editable ? `<form id="form-doc-edit" style="margin-top:1.2rem">
            <h3>Corregir datos y clasificación contable</h3>
            <p class="muted small">Corregir los datos no altera el documento original.</p>
            <div class="grid-2">
              <div class="field"><label for="de-emisor">Emisor</label><input id="de-emisor" name="issuer_name" value="${esc(d.issuer_name || "")}"></div>
              ${fundingSelectorHtml("de-fuente", d.funding_source_id, "Origen del dinero de este comprobante")}
              <div class="field"><label for="de-rfc">RFC del emisor</label><input id="de-rfc" name="issuer_rfc" maxlength="13" value="${esc(d.issuer_rfc || "")}" style="text-transform:uppercase"></div>
              <div class="field"><label for="de-fecha">Fecha</label><input id="de-fecha" name="issued_at" type="date" value="${esc(String(d.issued_at || "").slice(0, 10))}"></div>
              <div class="field"><label for="de-folio">Folio</label><input id="de-folio" name="folio" value="${esc(d.folio || "")}"></div>
              <div class="field"><label for="de-categoria">Categoría</label><input id="de-categoria" name="category" value="${esc(d.category || "")}"></div>
              <div class="field"><label for="de-total">Total (MXN)</label><input id="de-total" name="total" inputmode="decimal" value="${centsToInput(d.total_cents)}"></div>
              <div class="field"><label for="de-subtotal">Subtotal (MXN)</label><input id="de-subtotal" name="subtotal" inputmode="decimal" value="${centsToInput(d.subtotal_cents)}"></div>
              <div class="field"><label for="de-iva">IVA (MXN)</label><input id="de-iva" name="iva" inputmode="decimal" value="${centsToInput(d.iva_cents)}"></div>
              <div class="field"><label for="de-ieps">IEPS (MXN)</label><input id="de-ieps" name="ieps" inputmode="decimal" value="${centsToInput(d.ieps_cents)}"></div>
              <div class="field"><label for="de-descuento">Descuento (MXN)</label><input id="de-descuento" name="discount" inputmode="decimal" value="${centsToInput(d.discount_cents)}"></div>
              <div class="field field--full"><label for="de-desc">Descripción</label><input id="de-desc" name="description" value="${esc(d.description || "")}"></div>
            </div>
            <details class="avanzado" ${avanzadoAbierto ? "open" : ""}>
              <summary>Datos avanzados (CFDI, retenciones, cuenta contable)</summary>
              <div class="grid-2">
              <div class="field"><label for="de-receptor">RFC receptor</label><input id="de-receptor" name="receiver_rfc" maxlength="13" value="${esc(d.receiver_rfc || "")}" style="text-transform:uppercase"></div>
              <div class="field"><label for="de-uuid">UUID CFDI</label><input id="de-uuid" name="uuid" value="${esc(d.uuid || "")}"></div>
              <div class="field"><label for="de-forma">Forma de pago (clave SAT)</label><input id="de-forma" name="payment_form" value="${esc(d.payment_form || "")}" placeholder="03 transferencia"></div>
              <div class="field"><label for="de-metodo">Método de pago</label><select id="de-metodo" name="payment_method">
                <option value="" ${!d.payment_method ? "selected" : ""}>Sin método</option>
                <option value="PUE" ${d.payment_method === "PUE" ? "selected" : ""}>PUE (pago en una exhibición)</option>
                <option value="PPD" ${d.payment_method === "PPD" ? "selected" : ""}>PPD (requiere complemento)</option></select></div>
              <div class="field"><label for="de-uso">Uso CFDI (clave SAT)</label><input id="de-uso" name="cfdi_use" value="${esc(d.cfdi_use || "")}" placeholder="G03"></div>
              <div class="field field--full"><span class="hint">Estado CFDI (${esc(d.cfdi_status || "desconocido")}), complemento de pago (${d.payment_complement_uuid || (d.has_payment_complement ? "registrado" : "sin registrar")}), deducible (${d.deductible ? "sí" : "no"}) e IVA acreditable/por acreditar/no (${money(d.creditable_iva_cents)} / ${money(d.pending_creditable_iva_cents)} / ${money(d.non_creditable_iva_cents)}) los decide el servidor con la lectura, el SAT y las reglas; no se capturan aquí.</span></div>
              <div class="field"><label for="de-ret-isr">Retención ISR (MXN)</label><input id="de-ret-isr" name="retention_isr" inputmode="decimal" value="${centsToInput(d.retention_isr_cents)}"></div>
              <div class="field"><label for="de-ret-iva">Retención IVA (MXN)</label><input id="de-ret-iva" name="retention_iva" inputmode="decimal" value="${centsToInput(d.retention_iva_cents)}"></div>
              <div class="field"><label for="de-cuenta">Cuenta contable</label><input id="de-cuenta" name="accounting_account" value="${esc(d.accounting_account || "")}" placeholder="Ej. 601-01"></div>
              <div class="field"><label for="de-centro">Centro de costo</label><input id="de-centro" name="cost_center" value="${esc(d.cost_center || "")}"></div>
              <div class="field"><label for="de-responsable">Responsable (quién gastó)</label><input id="de-responsable" name="responsible_name" value="${esc(d.responsible_name || "")}"></div>
              </div>
            </details>
            <div class="field"><label for="de-motivo">Motivo de la corrección (obligatorio si cambias monto, fecha, RFC, folio, UUID, origen o responsable)</label>
              <input id="de-motivo" name="reason" placeholder="Ej. El total impreso es $1,160.00; se capturó mal contra el original">
              <span class="hint">Una corrección de datos reabre la aprobación: el administrador la revisa de nuevo. El original, el SAT y la revisión de muestra no se borran.</span></div>
            <p class="form-error" id="de-error" role="alert" hidden></p>
            <button class="btn btn--primary" type="submit">Guardar corrección</button></form>` : ""}
        </div>
        <div class="original">
          <div class="original__head"><strong>Documento original (intacto)</strong>
            <span id="original-actions"></span></div>
          <div class="original__body" id="original-body">
            ${d.has_original ? `<p class="muted" role="status">Cargando original…</p>`
              : `<p class="muted">Este comprobante fue captura manual: no hay archivo original.</p>`}
          </div>
        </div>
      </div></section>`;
    box.querySelectorAll("[data-doc]").forEach((b) => b.addEventListener("click", () => showDocument(b.dataset.doc)));
    const reprocessBtn = $("#doc-reprocess");
    if (reprocessBtn) reprocessBtn.addEventListener("click", async () => {
      const ok = await confirmDialog("Volver a leer con IA",
        "Se leerá otra vez el documento original ya guardado. No se vuelve a subir ni se altera el original; si la lectura trae total, se actualizan los datos del comprobante.",
        "Sí, volver a leer");
      if (!ok) return;
      const errEl = $("#doc-reprocess-error"); errEl.hidden = true;
      setBusy(reprocessBtn, true, "Leyendo con IA…");
      try {
        const res = await api("/api/documents/" + encodeURIComponent(id) + "/reprocess", { method: "POST", body: {} });
        toast(res.message || (res.updated ? "Datos actualizados desde el original." : "No se pudo leer; el comprobante quedó como estaba."), !res.updated);
        viewDocuments();
      } catch (err) {
        errEl.textContent = err.message; errEl.hidden = false;
        setBusy(reprocessBtn, false);
      }
    });
    bindReversal(d);
    const vsBtn = $("#verify-sat");
    if (vsBtn) vsBtn.addEventListener("click", async () => { setBusy(vsBtn, true, "Consultando SAT…"); try { const r = await api("/api/documents/" + encodeURIComponent(id) + "/verify-sat", { method: "POST", body: {} }); toast(r.sat_message || "Consulta SAT terminada."); showDocument(id, true); } catch (e) { toast(e.message, true); setBusy(vsBtn, false); } });
    const approvalForm = $("#form-approval");
    if (approvalForm) approvalForm.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const decision = ev.submitter?.dataset.decision || "aprobado";
      const f = formData(approvalForm), errEl = $("#ap-error"); errEl.hidden = true;
      try {
        if (!f.reason.trim()) throw new Error("Escribe el motivo: es obligatorio al aprobar y al rechazar, y queda en auditoría.");
        await api("/api/documents/" + encodeURIComponent(id) + "/approval", { method: "POST", body: { decision, reason: f.reason.trim(), expected_total_cents: d.total_cents, expected_approval_status: d.approval_status || "pendiente" } });
        toast(decision === "aprobado" ? "Gasto aprobado." : "Gasto rechazado.");
        viewDocuments();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    document.querySelectorAll("[data-spot]").forEach((b) => b.addEventListener("click", async () => {
      try { await api("/api/documents/" + encodeURIComponent(id) + "/spot-check", { method: "POST", body: { verdict: b.dataset.spot } }); toast("Revisión de muestra guardada."); viewDocuments(); }
      catch (err) { toast(err.message); }
    }));
    const editForm = $("#form-doc-edit");
    if (editForm) editForm.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(editForm), errEl = $("#de-error"); errEl.hidden = true;
      try {
        await api("/api/documents/" + encodeURIComponent(id), { method: "PUT", body: {
          kind: d.kind, funding_source_id: ($("#de-fuente") || {}).value || f.funding_source_id || d.funding_source_id || "", issuer_name: f.issuer_name.trim(), issuer_rfc: f.issuer_rfc.trim().toUpperCase(),
          receiver_rfc: f.receiver_rfc.trim().toUpperCase(), uuid: f.uuid.trim(),
          issued_at: f.issued_at, folio: f.folio.trim(), category: f.category.trim(),
          description: f.description.trim(), currency: d.currency || "MXN",
          total_cents: requireCents(f, "total", "Total"),
          subtotal_cents: requireCents(f, "subtotal", "Subtotal", true),
          iva_cents: requireCents(f, "iva", "IVA", true),
          ieps_cents: requireCents(f, "ieps", "IEPS", true),
          tax_cents: (requireCents(f, "iva", "IVA", true) + requireCents(f, "ieps", "IEPS", true)) || Number(d.tax_cents || 0), 
          discount_cents: requireCents(f, "discount", "Descuento", true),
          payment_form: f.payment_form.trim(), payment_method: f.payment_method, cfdi_use: f.cfdi_use.trim().toUpperCase(),
          retention_isr_cents: requireCents(f, "retention_isr", "Retención ISR", true),
          retention_iva_cents: requireCents(f, "retention_iva", "Retención IVA", true),
          accounting_account: f.accounting_account.trim(), cost_center: f.cost_center.trim(),
          responsible_name: f.responsible_name.trim(), reason: (f.reason || "").trim(),
        } });
        toast("Datos corregidos. El original no se tocó; si cambiaste datos del gasto, la aprobación se reabrió para el administrador.");
        viewDocuments();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    if (d.has_original) loadOriginal(id, d);
  } catch (err) {
    if (err.status === 404 || /no se encontró/i.test(err.message || "")) {
      clearDocumentDetail();
      box.innerHTML = "";
      toast("Ese comprobante ya no está en este lote o empresa. Elige uno de la lista.", true);
      return;
    }
    box.innerHTML = `<div class="error-box" role="alert"><h2>No se pudo abrir el comprobante</h2><p>${esc(err.message)}</p></div>`;
  }
}
async function loadOriginal(id, doc) {
  const body = $("#original-body"), actions = $("#original-actions");
  try {
    const name = (doc.file_name || "").toLowerCase();
    const isPdf = name.endsWith(".pdf") || (doc.mime || "").toLowerCase().includes("pdf");
    // PDF: se muestra el original intacto en el visor del navegador (todas
    // las páginas, texto legible). La copia JPEG de la primera página se
    // veía casi en blanco cuando el contenedor no tenía fuentes.
    // Solo los formatos que el navegador no pinta usan copia de vista previa.
    const endpoint = /\.(heic|heif|avif|tiff?|bmp|gif|webp)$/i.test(name) ? "preview" : "original";
    const res = await fetchBlob(`/api/documents/${encodeURIComponent(id)}/${endpoint}`);
    let blob = await res.blob();
    let type = (blob.type || res.headers.get("content-type") || "").toLowerCase();
    if (isPdf && !type.includes("pdf")) {
      blob = new Blob([blob], { type: "application/pdf" });
    } else if (type.includes("xml") || type.includes("svg") || type.startsWith("text/") || type.includes("octet-stream")) {
      // XML/SVG/XHTML/texto/octet-stream: reenvolver como text/plain antes
      // de createObjectURL. Si no, «Abrir en otra pestaña» lo ejecutaría
      // como documento activo en el origen de la app (script en el XML/
      // SVG/HTML subido). Imagen y PDF quedan intactos; el original en
      // el servidor no se toca, solo cambia el tipo de esta copia.
      blob = new Blob([blob], { type: "text/plain;charset=utf-8" });
      if (type.startsWith("image/")) type = "text/plain"; // SVG: se muestra como texto, no como imagen activa
    }
    if (state.originalUrl) URL.revokeObjectURL(state.originalUrl);
    state.originalUrl = URL.createObjectURL(blob);
    const zoomHtml = type.startsWith("image/")
      ? `<span class="zoom-controls"><button class="btn btn--ghost btn--sm" type="button" id="zoom-out" aria-label="Alejar imagen">−</button><button class="btn btn--ghost btn--sm" type="button" id="zoom-reset">100%</button><button class="btn btn--ghost btn--sm" type="button" id="zoom-in" aria-label="Acercar imagen">+</button></span> `
      : "";
    actions.innerHTML = `${zoomHtml}<a class="btn btn--ghost btn--sm" href="${state.originalUrl}" target="_blank" rel="noopener">Abrir en otra pestaña</a>`;
    if (type.startsWith("image/")) {
      body.innerHTML = `<div class="zoom-wrap"><img id="original-img" src="${state.originalUrl}" alt="Imagen del documento original de ${esc(doc.issuer_name || "comprobante")}"></div>`;
      let zoom = 1;
      const img = $("#original-img"), reset = $("#zoom-reset");
      const applyZoom = () => { img.style.width = (zoom * 100) + "%"; img.style.maxWidth = "none"; img.style.maxHeight = "none"; reset.textContent = Math.round(zoom * 100) + "%"; };
      $("#zoom-in").addEventListener("click", () => { zoom = Math.min(4, zoom + 0.25); applyZoom(); });
      $("#zoom-out").addEventListener("click", () => { zoom = Math.max(0.5, zoom - 0.25); applyZoom(); });
      reset.addEventListener("click", () => { zoom = 1; applyZoom(); });
      img.addEventListener("dblclick", () => { zoom = zoom === 1 ? 2 : 1; applyZoom(); });
    } else if (type.includes("pdf") || name.endsWith(".pdf")) {
      body.innerHTML = `<iframe class="pdf-frame" src="${state.originalUrl}#toolbar=1&navpanes=0&view=FitH" title="PDF del documento original"></iframe>`;
    } else if (type.includes("xml") || type.startsWith("text/") || name.endsWith(".xml")) {
      const text = await blob.text();
      body.innerHTML = `<pre tabindex="0" aria-label="Contenido XML del documento original">${esc(text)}</pre>`;
    } else {
      body.innerHTML = `<p class="muted">Este tipo de archivo no se puede mostrar aquí. Ábrelo en otra pestaña para ver el original intacto.</p>`;
    }
  } catch (err) {
    body.innerHTML = `<p class="form-error" role="alert">No se pudo cargar el original: ${esc(err.message)}</p>`;
  }
}


/* ---------- Estado de cuenta original: comparar lado a lado ---------- */
let statementUrl = null;
function statementComparisonHtml(st, zeroCount) {
  const cero = Number(zeroCount) || 0;
  const diff = st.balance_difference_cents;
  const cuadra = diff != null && Number(diff) === 0;
  const linkedOk = Number(st.linked_count || 0) + Number(st.duplicates_count || 0) >= Number(st.parsed_count || 0);
  return `<div class="table-wrap statement-summary-wrap"><table class="statement-summary">
    <thead><tr><th scope="col">Comparación</th><th scope="col" class="num">Documento</th><th scope="col" class="num">Importado en BD</th></tr></thead>
    <tbody>
      <tr><td>Renglones del documento${cero ? ` (${Number(st.parsed_count || 0) - cero} monetario(s) + ${cero} en $0)` : ""}</td><td class="num">${esc(st.parsed_count ?? 0)}</td><td class="num">${esc(st.linked_count ?? 0)} ligado(s)${Number(st.duplicates_count) ? ` · ${esc(st.duplicates_count)} duplicado(s)` : ""}</td></tr>
      <tr><td>Abonos / depósitos</td><td class="num pos">${money(st.credits_cents)}</td><td class="num pos">${money(st.linked_credits_cents)}</td></tr>
      <tr><td>Cargos / retiros</td><td class="num neg">-${money(st.debits_cents).replace(/^-/, "")}</td><td class="num neg">-${money(st.linked_debits_cents).replace(/^-/, "")}</td></tr>
      <tr><td>Neto</td><td class="num"><strong>${money(st.net_cents)}</strong></td><td class="num"><strong>${money(st.linked_net_cents)}</strong></td></tr>
      ${st.opening_balance_cents != null ? `<tr><td>Saldo inicial (derivado)</td><td class="num">${money(st.opening_balance_cents)}</td><td class="num">—</td></tr>` : ""}
      ${st.closing_balance_cents != null ? `<tr><td>Saldo final del documento</td><td class="num">${money(st.closing_balance_cents)}</td><td class="num">—</td></tr>` : ""}
    </tbody></table></div>
    <p class="${cuadra && linkedOk ? "form-ok" : "muted"} small">${diff == null
      ? "El documento no trae saldos por movimiento: compara abonos, cargos y neto contra el original."
      : cuadra
        ? "La cadena de saldos cuadra: saldo inicial + neto = saldo final del documento."
        : `La cadena de saldos NO cuadra: diferencia de ${money(diff)}. Revisa el original contra los movimientos.`}
    ${st.errors_count ? ` Hubo ${esc(st.errors_count)} error(es) al importar.` : ""}</p>
    <p class="muted small">Huella SHA-256: <code>${esc(String(st.sha256 || "").slice(0, 16))}…</code> · ${esc(st.file_name || "")}${st.created_by_name ? ` · subido por ${esc(st.created_by_name)}` : ""}</p>`;
}
function statementTransactionRowsHtml(linked, page, pageSize) {
  return linked.map((t, i) => `<tr><td>${esc(t.statement_seq || ((page - 1) * pageSize + i + 1))}</td><td class="nowrap">${fmtDate(t.txn_date)}</td>
    <td class="statement-concepto"><span class="memo-resumen">${esc(t.description || "—")}</span>${t.status === "ignorado" ? `<span class="badge statement-nosuma" title="Sin cargo ni depósito en el documento; no suma">No suma</span>` : ""}</td>
    <td class="cell-memo statement-detalle">${memoCeldaHtml({ titulo: "Detalle del movimiento", subtitulo: fmtDate(t.txn_date), resumen: " ", secciones: [["Concepto", t.description || "—"], ["Detalle / referencia", t.reference || ""], ["Monto", money(t.amount_cents)], ["Saldo después", t.balance_cents == null ? "" : money(t.balance_cents)]], etiqueta: "Ver detalle", forzarBoton: !!(t.reference && String(t.reference).trim()) })}</td>
    <td class="num ${Number(t.amount_cents) < 0 ? "neg" : "pos"}">${money(t.amount_cents)}</td>
    <td class="num">${t.balance_cents == null ? "—" : money(t.balance_cents)}</td></tr>`).join("");
}
async function openStatementViewer(st) {
  const box = $("#statement-viewer");
  if (!box) return;
  box.hidden = false;
  box.innerHTML = `<h2>Documento vs importado</h2><p class="muted" role="status">Cargando el documento original…</p>`;
  box.scrollIntoView({ behavior: "smooth", block: "start" });
  try {
    const pagerKey = `estado-${st.id}`;
    const params = pageParams(pagerKey, new URLSearchParams());
    const [res, detail] = await Promise.all([
      fetchBlob(`/api/bank-statements/${encodeURIComponent(st.id)}/original`),
      api(`/api/bank-statements/${encodeURIComponent(st.id)}/transactions?${params}`),
    ]);
    if (detail && detail.statement) st = detail.statement;
    pagerMeta(pagerKey, detail);
    let blob = await res.blob();
    const isPdf = (st.mime || "").includes("pdf") || String(st.file_name || "").toLowerCase().endsWith(".pdf");
    if (isPdf && !(blob.type || "").includes("pdf")) blob = new Blob([blob], { type: "application/pdf" });
    if (statementUrl) URL.revokeObjectURL(statementUrl);
    statementUrl = URL.createObjectURL(blob);
    const linked = (detail && detail.transactions) || [];
    const pg = pagerState(pagerKey);
    const from = pg.total ? (pg.page - 1) * pg.page_size + 1 : 0;
    const to = Math.min(pg.total, pg.page * pg.page_size);
    const docHtml = isPdf
      ? `<iframe id="statement-pdf" class="pdf-frame statement-pdf" src="${statementUrl}#toolbar=1&navpanes=0&view=FitH" title="PDF original del estado de cuenta"></iframe>`
      : `<pre id="statement-text" class="statement-text" tabindex="0" aria-label="CSV original del estado de cuenta">${esc(await blob.text())}</pre>`;
    box.innerHTML = `<div class="toolbar"><h2 style="margin:0">Documento vs importado</h2>
        <span class="muted small">${esc(st.file_name || "")}</span>
        <button class="btn btn--ghost btn--sm" type="button" id="statement-download">Descargar original</button>
        <button class="btn btn--ghost btn--sm" type="button" id="statement-close">Cerrar visor</button></div>
      <div class="statement-compare-summary">${statementComparisonHtml(st, detail.zero_count)}</div>
      <div class="statement-compare">
        <section class="statement-compare__doc" aria-label="Documento original"><div class="toolbar statement-panel-head" style="align-items:center"><h3 style="margin:0">Documento original (intacto)</h3>
          <span class="zoom-controls" role="group" aria-label="Zoom del documento">
            <button class="btn btn--ghost btn--sm" type="button" id="statement-zoom-out" aria-label="Alejar documento">−</button>
            <button class="btn btn--ghost btn--sm" type="button" id="statement-zoom-reset" aria-label="Zoom al 100 por ciento">100%</button>
            <button class="btn btn--ghost btn--sm" type="button" id="statement-zoom-in" aria-label="Acercar documento">+</button>
            <button class="btn btn--ghost btn--sm" type="button" id="statement-zoom-fit">Ajustar ancho</button>
          </span></div><div class="statement-doc-scroll">${docHtml}</div></section>
        <section class="statement-compare__data" aria-label="Movimientos importados"><div class="toolbar statement-panel-head"><h3 style="margin:0">Movimientos del lote</h3>
          <label class="statement-sync"><input type="checkbox" id="statement-sync-scroll" ${isPdf ? "disabled title=\"El PDF se desplaza dentro de su visor; la tabla se desplaza aparte\"" : ""}> Desplazar juntos</label></div>
          <p class="muted small statement-count" id="statement-count" role="status">Mostrando <strong>${from}–${to}</strong> de <strong>${pg.total}</strong> movimientos importados; el documento tiene ${esc(st.parsed_count ?? pg.total)} renglón(es). Se conserva el orden del estado de cuenta e incluye renglones en $0, que no suman. ${pg.total < Number(st.parsed_count || 0) ? " Algunos renglones pueden ser duplicados de una importación anterior o errores al importar." : ""}</p>
          ${linked.length ? `<div class="table-wrap statement-table-wrap" id="statement-table-scroll" tabindex="0" aria-label="Movimientos importados, desplázate para cotejar"><table class="statement-table">
            <colgroup><col class="st-col-num"><col class="st-col-fecha"><col class="st-col-concepto"><col class="st-col-detalle"><col class="st-col-monto"><col class="st-col-saldo"></colgroup>
            <thead><tr><th scope="col">#</th><th scope="col">Fecha</th><th scope="col">Concepto</th><th scope="col">Detalle</th><th scope="col" class="num">Monto</th><th scope="col" class="num">Saldo</th></tr></thead>
            <tbody>${statementTransactionRowsHtml(linked, pg.page, pg.page_size)}</tbody></table></div>${pagerHtml(pagerKey)}`
            : `<p class="muted">Este documento no tiene movimientos ligados en este lote (puede ser duplicado de una importación anterior o no se reconoció ninguno).</p>`}
        </section>
      </div>`;
    $("#statement-close").addEventListener("click", () => { box.hidden = true; box.innerHTML = ""; });
    const loadStatementPage = async () => {
      try {
        const nextParams = pageParams(pagerKey, new URLSearchParams());
        const pageResp = await api(`/api/bank-statements/${encodeURIComponent(st.id)}/transactions?${nextParams}`);
        pagerMeta(pagerKey, pageResp);
        const pageRows = asList(pageResp.transactions);
        const tbody = box.querySelector("#statement-table-scroll tbody");
        if (tbody) tbody.innerHTML = statementTransactionRowsHtml(pageRows, pg.page, pg.page_size);
        const count = box.querySelector("#statement-count");
        const pageFrom = pg.total ? (pg.page - 1) * pg.page_size + 1 : 0;
        const pageTo = Math.min(pg.total, pg.page * pg.page_size);
        if (count) count.innerHTML = `Mostrando <strong>${pageFrom}–${pageTo}</strong> de <strong>${pg.total}</strong> movimientos importados; el documento tiene ${esc(st.parsed_count ?? pg.total)} renglón(es). Se conserva el orden del estado de cuenta e incluye renglones en $0, que no suman. ${pg.total < Number(st.parsed_count || 0) ? " Algunos renglones pueden ser duplicados de una importación anterior o errores al importar." : ""}`;
        const pager = box.querySelector(`[data-pager="${pagerKey}"]`);
        if (pager) pager.outerHTML = pagerHtml(pagerKey);
        const tableScroll = box.querySelector("#statement-table-scroll");
        if (tableScroll) tableScroll.scrollTop = 0;
        bindPager(pagerKey, loadStatementPage);
      } catch (err) { toast(err.message, true); }
    };
    if (linked.length) bindPager(pagerKey, loadStatementPage);
    // Cotejo: cada panel se desplaza por su cuenta; en CSV se puede
    // sincronizar el avance proporcional con la tabla. El visor PDF del
    // navegador no expone su desplazamiento, así que ahí quedan aparte.
    const syncToggle = $("#statement-sync-scroll");
    const tableScroll = $("#statement-table-scroll");
    const textScroll = $("#statement-text");
    if (syncToggle && tableScroll && textScroll) {
      let syncing = false;
      const syncFrom = (from, to) => {
        if (!syncToggle.checked || syncing) return;
        const fromMax = from.scrollHeight - from.clientHeight;
        const toMax = to.scrollHeight - to.clientHeight;
        if (fromMax <= 0 || toMax <= 0) return;
        syncing = true;
        to.scrollTop = (from.scrollTop / fromMax) * toMax;
        requestAnimationFrame(() => { syncing = false; });
      };
      tableScroll.addEventListener("scroll", () => syncFrom(tableScroll, textScroll), { passive: true });
      textScroll.addEventListener("scroll", () => syncFrom(textScroll, tableScroll), { passive: true });
    }
    // Zoom del documento intacto: botones − / 100% / + / Ajustar ancho.
    // PDF: parámetro zoom del visor del navegador; CSV: tamaño de letra.
    const zoomLevels = [50, 75, 100, 125, 150, 200, 300];
    let zoomIdx = 2, zoomFit = true;
    const zoomLabel = $("#statement-zoom-reset");
    const applyStatementZoom = () => {
      const zoom = zoomLevels[zoomIdx];
      zoomLabel.textContent = zoomFit ? "100%" : zoom + "%";
      const frame = $("#statement-pdf");
      if (frame) frame.src = statementUrl + "#toolbar=1&navpanes=0&" + (zoomFit ? "view=FitH" : "zoom=" + zoom);
      const text = $("#statement-text");
      if (text) text.style.fontSize = zoomFit ? "" : (zoom / 100) + "rem";
    };
    $("#statement-zoom-in").addEventListener("click", () => { zoomFit = false; zoomIdx = Math.min(zoomLevels.length - 1, zoomIdx + 1); applyStatementZoom(); });
    $("#statement-zoom-out").addEventListener("click", () => { zoomFit = false; zoomIdx = Math.max(0, zoomIdx - 1); applyStatementZoom(); });
    zoomLabel.addEventListener("click", () => { zoomFit = false; zoomIdx = 2; applyStatementZoom(); });
    $("#statement-zoom-fit").addEventListener("click", () => { zoomFit = true; applyStatementZoom(); });
    $("#statement-download").addEventListener("click", async () => {
      try {
        const r = await fetchBlob(`/api/bank-statements/${encodeURIComponent(st.id)}/original?download=1`);
        const b = await r.blob();
        const url = URL.createObjectURL(b);
        const a = document.createElement("a");
        a.href = url; a.download = st.file_name || "estado-de-cuenta";
        document.body.appendChild(a); a.click(); a.remove();
        setTimeout(() => URL.revokeObjectURL(url), 4000);
      } catch (err) { toast(err.message, true); }
    });
  } catch (err) {
    box.innerHTML = `<p class="form-error" role="alert">No se pudo cargar el documento original: ${esc(err.message)}</p>`;
  }
}

/* ---------- Movimientos ---------- */
const txnFilter = { status: "" };
async function viewTransactions() {
  loading("Cargando movimientos…");
  try {
    await loadBatches();
    if (!state.batches.length) { vistaEl().innerHTML = noBatchHtml(); bindGoButtons(); return; }
    const params = new URLSearchParams({ batch_id: store.batchId, sort: "documento", dir: "asc" });
    if (txnFilter.status) params.set("status", txnFilter.status);
    pageParams("movimientos", params);
    const txnsResp = await api("/api/transactions?" + params);
    const txns = asList(txnsResp); pagerMeta("movimientos", txnsResp);
    let statements = [], statementsError = "";
    try { statements = asList(await api("/api/bank-statements?batch_id=" + encodeURIComponent(store.batchId))); }
    catch (e) { statementsError = e.message || "No se pudieron cargar los estados de cuenta en custodia."; }
    const today = new Date().toISOString().slice(0, 10);
    vistaEl().innerHTML = `<div class="movimientos-page">
      <section class="card mov-contexto" aria-label="Lote y filtro">
        <div class="mov-contexto__campos">
          ${batchSelectorHtml("txn-lote")}
          <div class="field"><label for="txn-estado">Estado</label>
            <select id="txn-estado"><option value="">Todos</option>
              ${["sin_conciliar", "conciliado", "ignorado"].map((st) =>
                `<option value="${st}" ${txnFilter.status === st ? "selected" : ""}>${STATUS[st][0]}</option>`).join("")}
            </select></div>
        </div>
        <p class="mov-contexto__nota">El listado sigue el orden del estado de cuenta, renglón por renglón.</p>
      </section>
      <div class="mov-grid${canManageTransactions() ? "" : " mov-grid--una"}">
      ${canManageTransactions() ? `<section class="card mov-paso">
        <div class="mov-paso__head"><span class="mov-paso__num" aria-hidden="true">1</span>
          <div><h2>Importar estado de cuenta</h2>
          <p class="muted small">CSV o PDF del banco, para este lote. El original queda guardado intacto.</p></div></div>
        <form id="form-import">
          <div class="field"><label for="import-file">Archivo CSV o PDF</label>
            <input id="import-file" type="file" required></div>
          <button class="btn btn--primary btn--block" type="submit" id="import-btn">Importar movimientos</button>
          <div id="import-progress" hidden></div><div id="import-result" role="status"></div></form>
        <details class="mov-manual"><summary>Captura manual de un movimiento</summary>
        <form id="form-txn-manual"><div class="grid-2">
          <div class="field"><label for="tm-fecha">Fecha</label><input id="tm-fecha" name="txn_date" type="date" value="${today}" required></div>
          <div class="field"><label for="tm-monto">Monto (MXN)</label>
            <input id="tm-monto" name="amount" inputmode="decimal" required placeholder="-1234.56">
            <span class="hint">Cargo negativo, abono positivo.</span></div>
          <div class="field field--full"><label for="tm-desc">Descripción</label><input id="tm-desc" name="description" required placeholder="Ej. Pago con tarjeta…"></div>
          <div class="field"><label for="tm-ref">Referencia</label><input id="tm-ref" name="reference" placeholder="Opcional"></div>
          <div class="field"><label for="tm-saldo">Saldo después (MXN)</label>
            <input id="tm-saldo" name="balance" inputmode="decimal" placeholder="Opcional"></div>
        </div>
        <p class="form-error" id="tm-error" role="alert" hidden></p>
        <button class="btn btn--ghost" type="submit">Guardar movimiento</button></form></details>
      </section>` : ""}
      <section class="card mov-paso">
        <div class="mov-paso__head"><span class="mov-paso__num" aria-hidden="true">${canManageTransactions() ? "2" : "1"}</span>
          <div><h2>Documento en custodia <span class="mov-count">${statements.length}</span></h2>
          <p class="muted small">Compara el original, lado a lado, contra lo importado.</p></div></div>
        ${statementsError ? `<p class="form-error" role="alert">No se pudo cargar la custodia: ${esc(statementsError)}</p>`
          : statements.length ? `<ul class="mov-docs">${statements.map((st) => `<li class="mov-doc">
          <div class="mov-doc__main">
            <strong class="mov-doc__name" title="${esc(st.file_name || "Estado de cuenta")}">${esc(st.file_name || "Estado de cuenta")}</strong>
            <span class="muted small">${st.status === "error" ? "No se reconocieron movimientos" : `${esc(st.parsed_count ?? 0)} movimiento(s) · neto ${money(st.net_cents)}`}${st.first_txn_date ? ` · ${fmtDate(st.first_txn_date)} a ${fmtDate(st.last_txn_date)}` : ""}</span>
          </div>
          <span class="badge ${st.status === "error" ? "badge--bad" : "badge--ok"}">${st.status === "error" ? "Revisar" : "Guardado"}</span>
          <button class="btn btn--primary btn--sm" type="button" data-statement-view="${esc(st.id)}">Ver y comparar</button>
        </li>`).join("")}</ul>`
          : `<p class="mov-vacio">Aún no hay documento para este lote. Importa el estado de cuenta y aquí podrás abrirlo para comparar.</p>`}
      </section>
      </div>
      <section class="card" id="statement-viewer" hidden></section>
      <section class="card mov-tabla-card">
        <div class="mov-tabla-head">
          <h2>Movimientos del lote <span class="mov-count">${pagerState("movimientos").total}</span></h2>
          <p class="muted small">Concepto corto; el detalle completo está en «Ver detalle».</p>
        </div>
        ${txns.length ? `<div class="table-wrap mov-table-wrap" tabindex="0" aria-label="Movimientos del lote, desplázate para cotejar"><table class="mov-table">
          <thead><tr><th scope="col">Fecha</th><th scope="col">Concepto</th>
          <th scope="col">Estado</th><th scope="col" class="num">Monto</th><th scope="col" class="num">Conciliado</th>
          <th scope="col" class="num">Saldo</th><th scope="col"><span class="sr-only">Acciones</span></th></tr></thead>
          <tbody>${txns.map((t) => `<tr>
            <td data-label="Fecha" class="mov-fecha"><span class="nowrap">${fmtDate(t.txn_date)}</span>${t.statement_seq ? `<span class="muted small mov-seq">Renglón ${esc(t.statement_seq)}</span>` : ""}</td>
            <td data-label="Concepto" class="cell-memo mov-concepto">${memoCeldaHtml({ titulo: "Detalle del movimiento", subtitulo: fmtDate(t.txn_date), secciones: [["Concepto", t.description || "—"], ["Detalle / referencia", t.reference || ""], ["Monto", money(t.amount_cents)], ["Saldo después", t.balance_cents == null ? "" : money(t.balance_cents)]], etiqueta: "Ver detalle", forzarBoton: !!(t.reference && String(t.reference).trim()) })}</td>
            <td data-label="Estado" class="mov-estado">${badge(t.status)}${Number(t.amount_cents) === 0 ? `<span class="muted small mov-nosuma">Sin cargo ni depósito · no suma</span>` : ""}</td>
            <td data-label="Monto" class="num mov-monto ${Number(t.amount_cents) < 0 ? "neg" : Number(t.amount_cents) > 0 ? "pos" : "muted"}">${money(t.amount_cents)}</td>
            <td data-label="Conciliado" class="num ${Number(t.matched_cents) ? "" : "muted"}">${Number(t.matched_cents) ? money(t.matched_cents) : "—"}</td>
            <td data-label="Saldo" class="num">${t.balance_cents == null ? "—" : money(t.balance_cents)}</td>
            <td data-label="Acciones" class="cell-actions">
              ${canManageTransactions() && t.status !== "conciliado" ? (t.status === "ignorado"
                ? `<button class="btn btn--ghost btn--sm" type="button" data-txn-status="${esc(t.id)}:sin_conciliar">Dejar de ignorar</button>`
                : `<button class="btn btn--ghost btn--sm" type="button" data-txn-status="${esc(t.id)}:ignorado" title="Deja de contar para conciliar, sin borrarlo">Ignorar</button>`) : ""}
            </td></tr>`).join("")}</tbody></table></div>`
        : emptyState("Sin movimientos con ese filtro", canManageTransactions()
          ? "Importa arriba el estado de cuenta CSV o PDF del banco, captura un movimiento manual, o cambia el filtro de estado."
          : "Pide al contador o administrador que importe el estado de cuenta, o cambia el filtro de estado.")}
        ${pagerHtml("movimientos")}
      </section></div>`;
    bindBatchSelector("txn-lote", () => { pagerState("movimientos").page = 1; viewTransactions(); });
    bindPager("movimientos", viewTransactions);
    $$("[data-statement-view]").forEach((b) => b.addEventListener("click", () => {
      const st = statements.find((x) => String(x.id) === b.dataset.statementView);
      if (st) openStatementViewer(st);
    }));
    $("#txn-estado").addEventListener("change", (e) => { txnFilter.status = e.target.value; pagerState("movimientos").page = 1; viewTransactions(); });
    const imp = $("#form-import");
    if (imp) imp.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const file = $("#import-file").files[0];
      const result = $("#import-result");
      if (!file) { result.innerHTML = `<p class="form-error">Elige el archivo CSV o PDF del estado de cuenta.</p>`; return; }
      const fd = new FormData();
      fd.append("batch_id", store.batchId);
      fd.append("file", file);
      const btn = $("#import-btn"); setBusy(btn, true, "Importando…");
      try {
        showUploadProgress($("#import-progress"), 0, "Subiendo estado de cuenta…");
        const r = await apiUpload("/api/transactions/import", fd, (pct) => showUploadProgress($("#import-progress"), pct, pct >= 100 ? "Importando movimientos…" : "Subiendo estado de cuenta…"));
        const errors = Array.isArray(r.errors) ? r.errors : [];
        const errorCount = Array.isArray(r.errors) ? errors.length : (Number(r.errors) || 0);
        result.innerHTML = `<p class="${errorCount ? "form-error" : "form-ok"}">
          Importación terminada: <strong>${esc(r.imported ?? 0)}</strong> movimiento(s) nuevo(s),
          <strong>${esc(r.duplicates ?? 0)}</strong> duplicado(s) omitido(s),
          <strong>${errorCount}</strong> error(es).</p>
          ${errors.length ? `<ul>${errors.slice(0, 20).map((e) => `<li>${esc(typeof e === "string" ? e : (e.message || JSON.stringify(e)))}</li>`).join("")}</ul>` : ""}
          ${r.statement ? `<p class="muted small">El documento original quedó en custodia: justo arriba de «Movimientos del lote», en «Documento en custodia», puedes verlo y compararlo contra lo importado.</p>` : ""}`;
        toast("Importación terminada.");
        setTimeout(viewTransactions, 1600);
      } catch (err) { result.innerHTML = `<p class="form-error" role="alert"><strong>No se importó el estado de cuenta.</strong> ${esc(err.message)}</p>`; }
      finally { setBusy(btn, false); }
    });
    const manual = $("#form-txn-manual");
    if (manual) manual.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(manual), errEl = $("#tm-error"); errEl.hidden = true;
      try {
        await api("/api/transactions", { method: "POST", body: {
          batch_id: isNaN(Number(store.batchId)) ? store.batchId : Number(store.batchId),
          txn_date: f.txn_date, description: f.description.trim(), reference: f.reference.trim(),
          amount_cents: requireCents(f, "amount", "Monto"),
          balance_cents: f.balance.trim() ? requireCents(f, "balance", "Saldo", true) : null,
        } });
        toast("Movimiento guardado."); viewTransactions();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    $$("[data-txn-status]").forEach((b) => b.addEventListener("click", async () => {
      const [id, status] = b.dataset.txnStatus.split(":");
      if (status === "ignorado" && !await confirmDialog("Ignorar movimiento",
        "Este movimiento dejará de contar para conciliar. Puedes dejar de ignorarlo después.", "Ignorar")) return;
      setBusy(b, true, "Guardando…");
      try {
        await api("/api/transactions/" + encodeURIComponent(id), { method: "PUT", body: { status } });
        toast(status === "ignorado" ? "Movimiento ignorado." : "Movimiento activo de nuevo.");
        viewTransactions();
      } catch (err) { toast(err.message, true); setBusy(b, false); }
    }));
  } catch (err) { errorBox(err, "movimientos"); }
}

/* ---------- Conciliación ---------- */
async function viewReconciliation() {
  loading("Cargando conciliación…");
  try {
    await loadBatches();
    if (!state.batches.length) { vistaEl().innerHTML = noBatchHtml(); bindGoButtons(); return; }
    const batchId = store.batchId;
    const [docsResp, txnsResp, matchesResp, suggestions] = await Promise.all([
      api("/api/documents?" + pageParams("conciliar-docs", new URLSearchParams({batch_id: batchId, duplicates: "exclude", open: "1", sort: "escaneo", dir: "asc"}))),
      api("/api/transactions?" + pageParams("conciliar-txns", new URLSearchParams({batch_id: batchId, status: "sin_conciliar", sort: "documento", dir: "asc"}))), 
      api("/api/matches?" + pageParams("conciliaciones", new URLSearchParams({batch_id: batchId, sort: "fecha", dir: "desc"}))).catch(() => ({items: [], total: 0, total_pages: 1})),
      api("/api/matches/suggestions?batch_id=" + encodeURIComponent(batchId)).then(asList).catch(() => []),
    ]);
    const docs = asList(docsResp), txns = asList(txnsResp), matches = asList(matchesResp);
    pagerMeta("conciliar-docs", docsResp); pagerMeta("conciliar-txns", txnsResp); pagerMeta("conciliaciones", matchesResp);
    const docById = Object.fromEntries(docs.map((d) => [String(d.id), d]));
    const txnById = Object.fromEntries(txns.map((t) => [String(t.id), t]));
    const openDocs = docs.filter((d) => ["pendiente", "validado", "requiere_revision"].includes(d.status));
    const openTxns = txns.filter((t) => t.status === "sin_conciliar");
    const docsBloqueados = openDocs.filter(bloqueadoParaConciliar);
    const docsListos = openDocs.length - docsBloqueados.length;
    const docLabel = (d) => d ? `${d.issuer_name || "Comprobante"} · ${money(d.total_cents)} · ${fmtDate(d.issued_at)}` : "Comprobante";
    const txnLabel = (t) => t ? `${t.description || "Movimiento"} · ${money(t.amount_cents)} · ${fmtDate(t.txn_date)}` : "Movimiento";

    vistaEl().innerHTML = `
      <section class="card"><p class="muted small">Revisa comprobantes, importa movimientos y concilia.</p>
      <details><summary>Ver orden recomendado</summary>
        <p>1) Revisa o aprueba los comprobantes que lo pidan. 2) Importa el estado de cuenta en «Movimientos». 3) Concilia aquí. Al final, exporta la información y las pólizas para el contador.</p>
      </details>
      <div class="toolbar">${batchSelectorHtml("rec-lote")}
        ${canCloseExport() ? `<button class="btn btn--ghost" type="button" id="rec-export">Exportar conciliación CSV</button>
        <button class="btn btn--ghost" type="button" data-poliza="poliza-contpaqi" title="Archivo de póliza para importar en CONTPAQi">Póliza CONTPAQi</button>
        <button class="btn btn--ghost" type="button" data-poliza="poliza-aspel" title="Archivo de póliza para importar en Aspel COI">Póliza Aspel COI</button>
        <button class="btn btn--ghost" type="button" data-poliza="manifiesto" title="Qué entró y qué quedó excluido, con motivo; archivo separado de la póliza">Manifiesto de exportación CSV</button>` : ""}
      </div>
      ${canReconcile() ? `<form id="form-auto"><h2>Conciliación automática</h2>
        <p class="muted">Busca coincidencias entre comprobantes aprobados y cargos del banco.</p>
        <details><summary>¿Qué comprobantes se pueden conciliar?</summary>
          <p>El sistema compara monto y fecha, según las tolerancias elegidas. No concilia duplicados, cancelados, en revisión ni pendientes de aprobación; resuélvelos primero.</p>
        </details>
        <div class="toolbar">
          <div class="field"><label for="auto-tol-monto">Tolerancia de monto (MXN)</label><span class="hint">Diferencia máxima aceptada al emparejar. 0 = monto exacto.</span>
            <input id="auto-tol-monto" name="tolerance" inputmode="decimal" value="0.00"></div>
          <div class="field"><label for="auto-tol-dias">Tolerancia de días</label>
            <input id="auto-tol-dias" name="tolerance_days" type="number" min="0" max="60" value="3"></div>
          <button class="btn btn--primary" type="submit" id="auto-btn">Conciliar automáticamente</button>
        </div><div id="auto-result" role="status"></div></form>`
      : `<p class="form-ok">Tu rol (${esc(roleLabel())}) puede ver la conciliación. Conciliar lo hace el contador o el administrador.</p>`}
      </section>

      <div id="bank-rec"></div>
      <section class="card"><h2>Sugerencias (${suggestions.length})</h2>
        ${suggestions.length ? suggestions.map((s, i) => {
          const d = docById[String(s.document_id)], t = txnById[String(s.bank_transaction_id)];
          const score = Number(s.score);
          const pct = isNaN(score) ? "" : Math.round(score <= 1 ? score * 100 : score) + "% de coincidencia";
          return `<article class="suggestion"><div class="suggestion__main">
            <p><strong>${esc(docLabel(d))}</strong><br>↔ ${esc(txnLabel(t))}</p>
            <p class="small">${pct ? `<span class="score">${esc(pct)}</span> · ` : ""}${esc(s.explanation || "")}</p></div>
            <span>${d ? hallazgosBotonHtml(d, "", "Ver qué revisar") : ""} ${canReconcile() ? `<button class="btn btn--primary btn--sm" type="button" data-accept="${i}">Aceptar sugerencia</button>` : ""}</span>
          </article>`;
        }).join("")
        : emptyState("Sin sugerencias por ahora", !openTxns.length ? "Primero importa el estado de cuenta en Movimientos; sin movimientos no hay contra qué emparejar." : docsBloqueados.length && !docsListos ? "Los comprobantes de este lote están en revisión o esperando aprobación: resuélvelos en Comprobantes y vuelve aquí." : "Cuando haya comprobantes listos y movimientos parecidos, aparecerán aquí con su explicación. También puedes conciliar a mano abajo.")}
      </section>

      ${canReconcile() ? `<section class="card"><h2>Conciliar a mano</h2>
        <p class="muted">Selecciona los comprobantes y el movimiento que los pagó.</p>
        <details><summary>¿Cómo concilio varios comprobantes?</summary>
          <p>Marca uno o más comprobantes listos —por ejemplo, varios tickets pagados en un solo cargo— y elige el movimiento. No puedes conciliar comprobantes en revisión o pendientes de aprobación; abre «Ver qué revisar», resuélvelos y vuelve aquí.</p>
        </details>
        ${docsBloqueados.length ? `<p class="form-error" role="status">${docsBloqueados.length} de ${openDocs.length} comprobante(s) no se pueden conciliar todavía por revisión o aprobación pendiente. ${docsListos ? `Hay ${docsListos} listo(s) para conciliar.` : "Primero resuélvelos en Comprobantes."}</p>` : ""}
        <div class="match-grid">
          <fieldset style="border:0;padding:0;margin:0;min-width:0"><legend><strong>Comprobantes por conciliar (${pagerState("conciliar-docs").total})</strong></legend>
            <div class="pick-list" id="pick-docs">
            ${openDocs.length ? openDocs.map((d) => { const bloq = bloqueadoParaConciliar(d); const motivo = motivoCortoRevision(d);
              return `<div class="pick${bloq ? " pick--bloqueado" : ""}">
              <input type="checkbox" name="pick-doc" value="${esc(d.id)}" data-cents="${Math.trunc(Number(d.remaining_cents ?? d.total_cents) || 0)}" ${bloq ? `disabled aria-label="No se puede conciliar todavía: ${esc(d.issuer_name || "comprobante")}"` : `aria-label="Seleccionar ${esc(d.issuer_name || "comprobante")} para conciliar"`}>
              <span class="pick__main"><span class="pick__title">${esc(d.issuer_name || "Comprobante")}</span><br>
              <span class="muted small">${fmtDate(d.issued_at)}${d.folio ? " · " + esc(d.folio) : ""}</span> ${estadoCompactoHtml(d)}
              ${motivo ? `<br><span class="small">${bloq ? "<strong>Qué revisar:</strong> " : ""}${esc(motivo)}</span>` : ""}
              ${bloq ? `<br><span class="muted small">No se concilia hasta corregirlo o aprobarlo.</span>` : ""}
              <br>${hallazgosBotonHtml(d, "", "Ver qué revisar") || `<button class="btn btn--ghost btn--sm hallazgos-btn" type="button" data-ver-doc="${esc(d.id)}">Ver comprobante</button>`}</span>
              <strong class="num">${money(d.total_cents)}${Number(d.matched_cents) ? `<br><span class="muted small">Asignado ${money(d.matched_cents)} · falta ${money(d.remaining_cents)}</span>` : ""}</strong>
              ${bloq ? "" : `<label class="small">Monto a asignar (opcional, parcial)<input type="text" inputmode="decimal" data-alloc="${esc(d.id)}" placeholder="Todo lo que falta" aria-label="Monto a asignar de ${esc(d.issuer_name || "comprobante")}"></label>`}</div>`; }).join("")
            : `<p class="muted">No hay comprobantes pendientes en este lote. Sube comprobantes en la pantalla Comprobantes.</p>
               <button class="btn btn--ghost" type="button" data-go="comprobantes">Ir a Comprobantes</button>`}
            </div>${pagerHtml("conciliar-docs")}</fieldset>
          <fieldset style="border:0;padding:0;margin:0;min-width:0"><legend><strong>Movimientos sin conciliar (${pagerState("conciliar-txns").total})</strong></legend>
            <div class="pick-list" id="pick-txns">
            ${openTxns.length ? openTxns.map((t) => `<label class="pick">
              <input type="radio" name="pick-txn" value="${esc(t.id)}" data-cents="${Math.trunc(Number(t.amount_cents) || 0)}">
              <span class="pick__main"><span class="pick__title">${esc(t.description || "Movimiento")}</span><br>
              <span class="muted small">${fmtDate(t.txn_date)}${t.reference ? " · " + esc(t.reference) : ""}</span></span>
              <strong class="num ${Number(t.amount_cents) < 0 ? "neg" : "pos"}">${money(t.amount_cents)}${Number(t.matched_cents) ? `<br><span class="muted small">Asignado ${money(t.matched_cents)}</span>` : ""}</strong></label>`).join("")
            : `<div class="empty"><h3>Sin movimientos para conciliar</h3>
               <p>Primero importa el estado de cuenta (CSV o PDF) en <strong>Movimientos</strong>. Mientras tanto, revisa y aprueba los comprobantes de la izquierda con «Ver qué revisar».</p>
               <button class="btn btn--primary" type="button" data-go="movimientos">Ir a Movimientos a subir el estado de cuenta</button></div>`}
            </div>${pagerHtml("conciliar-txns")}</fieldset>
        </div>
        <p id="match-summary" class="form-ok" role="status" style="margin-top:1rem">${!openTxns.length ? "Falta el estado de cuenta: impórtalo en Movimientos para poder conciliar." : !docsListos && openDocs.length ? "Ningún comprobante está listo todavía: abre «Ver qué revisar» en cada tarjeta." : "Elige comprobantes listos y un movimiento para ver la suma."}</p>
        <p class="form-error" id="match-error" role="alert" hidden></p>
        <div class="actions"><button class="btn btn--primary" type="button" id="btn-match" ${!openTxns.length || !docsListos ? "disabled" : ""}>Conciliar selección</button></div>
      </section>` : ""}

      <section class="card"><h2>Conciliaciones hechas (${pagerState("conciliaciones").total})</h2>
        ${matches.length ? `<div class="table-wrap"><table>
          <thead><tr><th scope="col">Comprobante(s)</th><th scope="col">Movimiento</th>
          <th scope="col" class="num">Monto</th><th scope="col">Fecha</th><th scope="col">Acciones</th></tr></thead>
          <tbody>${matches.map((m) => {
            const docIds = m.document_ids || (m.document_id != null ? [m.document_id] : []);
            const docText = docIds.map((id) => docLabel(docById[String(id)])).join(" + ") ||
              m.document_label || m.issuer_name || "Comprobante";
            const txnText = txnLabel(txnById[String(m.bank_transaction_id)]) !== "Movimiento"
              ? txnLabel(txnById[String(m.bank_transaction_id)])
              : (m.transaction_description || m.bank_transaction_label || "Movimiento");
            return `<tr><td data-label="Comprobante(s)">${esc(docText)}</td>
              <td data-label="Movimiento">${esc(txnText)}</td>
              <td data-label="Monto" class="num">${m.allocated_cents == null ? ((m.document_total_cents ?? m.amount_cents) == null ? "—" : money(m.document_total_cents ?? m.amount_cents)) : money(m.allocated_cents) + (Number(m.document_total_cents) && Number(m.allocated_cents) < Number(m.document_total_cents) ? `<br><span class="muted small">parcial de ${money(m.document_total_cents)}</span>` : "")}</td>
              <td data-label="Fecha" class="nowrap">${fmtDateTime(m.created_at)}</td>
              <td data-label="Acciones" class="cell-actions">
                ${canReconcile() ? `<button class="btn btn--ghost btn--sm" type="button" data-undo="${esc(m.id)}">Deshacer</button>` : ""}
              </td></tr>`;
          }).join("")}</tbody></table></div>`
        : emptyState("Todavía no hay conciliaciones", "Acepta una sugerencia, usa la conciliación automática o empareja a mano.")}
        ${pagerHtml("conciliaciones")}
      </section>`;

    bindBatchSelector("rec-lote", () => { ["conciliar-docs","conciliar-txns","conciliaciones"].forEach(k=>pagerState(k).page=1); viewReconciliation(); });
    bindPager("conciliar-docs", viewReconciliation); bindPager("conciliar-txns", viewReconciliation); bindPager("conciliaciones", viewReconciliation);
    bindGoButtons();
    $$("[data-ver-doc]").forEach((b) => b.addEventListener("click", () => {
      go("comprobantes");
      let intentos = 0;
      const t = setInterval(() => {
        intentos++;
        if (document.querySelector("#doc-detalle")) { clearInterval(t); showDocument(b.dataset.verDoc); }
        else if (intentos > 40) clearInterval(t);
      }, 150);
    }));
    $$("[data-poliza]").forEach((b)=>b.addEventListener("click",()=>downloadExport(batchId,"csv",b.dataset.poliza)));
    loadBankRec(batchId, "bank-rec");
    const exp = $("#rec-export");
    if (exp) exp.addEventListener("click", async () => {
      setBusy(exp, true, "Descargando…");
      try { await downloadExport(batchId, "csv", "reconciliation"); }
      catch (err) { toast(err.message, true); }
      finally { setBusy(exp, false); }
    });
    const auto = $("#form-auto");
    if (auto) auto.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(auto), result = $("#auto-result");
      const btn = $("#auto-btn"); setBusy(btn, true, "Conciliando…");
      try {
        const r = await api("/api/matches/auto", { method: "POST", body: {
          batch_id: isNaN(Number(batchId)) ? batchId : Number(batchId),
          tolerance_cents: requireCents(f, "tolerance", "Tolerancia de monto", true),
          tolerance_days: Number(f.tolerance_days) || 0,
        } });
        const n = r.matched ?? r.created ?? r.count ?? asList(r).length;
        result.innerHTML = `<p class="form-ok">Conciliación automática terminada: ${esc(n)} emparejamiento(s) nuevo(s).</p>`;
        toast("Conciliación automática terminada.");
        setTimeout(viewReconciliation, 1100);
      } catch (err) { result.innerHTML = `<p class="form-error" role="alert">${esc(err.message)}</p>`; }
      finally { setBusy(btn, false); }
    });
    $$("[data-accept]").forEach((b) => b.addEventListener("click", async () => {
      const s = suggestions[Number(b.dataset.accept)];
      setBusy(b, true, "Conciliando…");
      try {
        await api("/api/matches", { method: "POST", body: {
          document_ids: [s.document_id], bank_transaction_id: s.bank_transaction_id,
        } });
        toast("Sugerencia aceptada y conciliada.");
        viewReconciliation();
      } catch (err) { toast(err.message, true); setBusy(b, false); }
    }));
    const summary = $("#match-summary");
    const updateSummary = () => {
      if (!summary) return;
      const picked = $$("input[name=pick-doc]:checked");
      const txn = $("input[name=pick-txn]:checked");
      const sum = picked.reduce((acc, i) => acc + Number(i.dataset.cents), 0);
      if (!picked.length && !txn) { summary.textContent = "Elige comprobantes y un movimiento para ver la suma."; return; }
      let text = `${picked.length} comprobante(s) suman ${money(sum)}.`;
      if (txn) {
        const diff = sum - Math.abs(Number(txn.dataset.cents));
        text += ` Movimiento: ${money(Number(txn.dataset.cents))}. ` +
          (diff === 0 ? "Cuadra exacto." : `Diferencia: ${money(diff)} (se registrará como diferencia).`);
      }
      summary.textContent = text;
    };
    $$("input[name=pick-doc], input[name=pick-txn]").forEach((i) => i.addEventListener("change", updateSummary));
    const matchBtn = $("#btn-match");
    if (matchBtn) matchBtn.addEventListener("click", async () => {
      const errEl = $("#match-error"); errEl.hidden = true;
      const picked = $$("input[name=pick-doc]:checked").map((i) =>
        isNaN(Number(i.value)) ? i.value : Number(i.value));
      const txn = $("input[name=pick-txn]:checked");
      try {
        if (!picked.length) throw new Error("Marca al menos un comprobante.");
        if (!txn) throw new Error("Elige el movimiento contra el que se concilia.");
        const allocations = {};
        for (const id of picked) {
          const input = document.querySelector(`[data-alloc="${CSS.escape(String(id))}"]`);
          const raw = input ? input.value.trim() : "";
          if (raw) {
            const cents = pesosToCents(raw);
            if (!cents || cents <= 0) throw new Error("El monto a asignar debe ser mayor a cero, en pesos (ej. 580.00).");
            allocations[String(id)] = cents;
          }
        }
        setBusy(matchBtn, true, "Conciliando…");
        await api("/api/matches", { method: "POST", body: {
          document_ids: picked,
          bank_transaction_id: isNaN(Number(txn.value)) ? txn.value : Number(txn.value),
          allocations,
        } });
        toast(picked.length > 1 ? "Grupo conciliado." : "Conciliado.");
        viewReconciliation();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; setBusy(matchBtn, false); }
    });
    $$("[data-undo]").forEach((b) => b.addEventListener("click", async () => {
      if (!await confirmDialog("Deshacer conciliación",
        "El comprobante y el movimiento volverán a quedar sin conciliar. No se borra ningún documento.", "Deshacer")) return;
      setBusy(b, true, "Deshaciendo…");
      try {
        await api("/api/matches/" + encodeURIComponent(b.dataset.undo), { method: "DELETE" });
        toast("Conciliación deshecha.");
        viewReconciliation();
      } catch (err) { toast(err.message, true); setBusy(b, false); }
    }));
  } catch (err) { errorBox(err, "conciliacion"); }
}


/* ---------- Catálogos de onboarding y lista 69-B ---------- */
const CATALOG_KINDS = [
  ["cuenta_contable", "Cuentas contables", "codigo,nombre"],
  ["categoria", "Categorías", "codigo,nombre"],
  ["centro_costo", "Centros de costo", "codigo,nombre"],
  ["proveedor", "Proveedores", "rfc,nombre"],
];
const catalogPagerKey = (kind) => `catalogos-${kind}`;
async function viewCatalogs() {
  loading("Cargando catálogos…");
  try {
    const [catalogPages, efos] = await Promise.all([
      Promise.all(CATALOG_KINDS.map(async ([kind]) => {
        const key = catalogPagerKey(kind);
        const params = pageParams(key, new URLSearchParams({ kind, sort: "nombre", dir: "asc" }));
        const resp = await api("/api/catalogs?" + params);
        pagerMeta(key, resp);
        return [kind, asList(resp)];
      })),
      api("/api/fiscal/efos").catch(() => null),
    ]);
    const itemsByKind = Object.fromEntries(catalogPages);
    const byKind = (kind) => itemsByKind[kind] || [];
    vistaEl().innerHTML = `
      <section class="card"><h2>Lista 69-B / EFOS</h2>
        <p class="muted">Consulta si el RFC del emisor aparece en la lista 69-B del SAT.</p>
        <details><summary>¿Cómo se actualiza la lista?</summary>
          <p>El administrador importa el archivo oficial descargado o actualiza la fuente configurada. Sin una lista vigente, ningún emisor se marca como limpio.</p>
        </details>
        ${efos ? `<p class="${efos.configured && !efos.stale ? "form-ok" : "form-error"}" role="status">${esc(efos.message)}${efos.configured ? ` Registros: ${esc(efos.entries_count)}.` : ""}${efos.required ? " Revisión obligatoria en esta instalación: sin lista limpia y vigente el CFDI no es deducible." : ""}</p>` : `<p class="form-error" role="status">No se pudo leer el estado de la lista 69-B.</p>`}
        ${isAdmin() ? `<div class="toolbar">
          <label class="btn btn--ghost">Importar lista 69-B (CSV)<input type="file" id="efos-file" accept=".csv,text/csv" hidden></label>
          <button class="btn btn--ghost" type="button" id="efos-refresh">Refrescar desde fuente configurada</button>
        </div><p class="form-error" id="efos-error" role="alert" hidden></p>`
        : `<p class="muted">Importar o refrescar la lista lo hace solo el administrador.</p>`}
      </section>
      ${CATALOG_KINDS.map(([kind, label, header]) => {
        const key = catalogPagerKey(kind);
        return `<section class="card"><h2>${esc(label)} (${pagerState(key).total})</h2>
        <p class="muted">CSV con encabezado <code>${esc(header)}</code>. Reimportar el mismo archivo actualiza y no duplica; un renglón malo rechaza todo el archivo con su línea.</p>
        ${isAdmin() ? `<div class="toolbar">
          <label class="btn btn--ghost">Importar CSV<input type="file" data-catalog-file="${kind}" accept=".csv,text/csv" hidden></label>
          <button class="btn btn--ghost" type="button" data-catalog-template="${kind}">Descargar plantilla</button>
        </div>
        <form data-catalog-form="${kind}" class="toolbar">
          <div class="field"><label>Código${kind === "proveedor" ? " (RFC)" : ""}<input name="code" required maxlength="30"></label></div>
          <div class="field"><label>Nombre<input name="name" required maxlength="200"></label></div>
          <button class="btn btn--primary" type="submit">Guardar</button>
        </form>` : ""}
        ${byKind(kind).length ? `<div class="table-wrap"><table><thead><tr><th scope="col">Código</th><th scope="col">Nombre</th><th scope="col">Estado</th>${isAdmin() ? `<th scope="col">Acciones</th>` : ""}</tr></thead>
          <tbody>${byKind(kind).map((i) => `<tr><td data-label="Código">${esc(i.code)}</td><td data-label="Nombre">${esc(i.name)}</td>
            <td data-label="Estado">${i.active ? "Activo" : "Desactivado"}</td>
            ${isAdmin() ? `<td data-label="Acciones" class="cell-actions"><button class="btn btn--ghost btn--sm" type="button" data-catalog-toggle="${esc(i.id)}" data-kind="${kind}" data-code="${esc(i.code)}" data-name="${esc(i.name)}" data-active="${i.active ? "0" : "1"}">${i.active ? "Desactivar" : "Reactivar"}</button></td>` : ""}</tr>`).join("")}</tbody></table></div>`
        : emptyState("Todavía no hay registros", isAdmin() ? "Importa el CSV de tu empresa o guarda el primero arriba." : "El administrador todavía no importa este catálogo.")}
        ${pagerHtml(key)}
      </section>`;
      }).join("")}`;
    CATALOG_KINDS.forEach(([kind]) => bindPager(catalogPagerKey(kind), viewCatalogs));
    const uploadCsv = async (path, file) => {
      const fd = new FormData();
      fd.append("file", file);
      return apiUpload(path, fd);
    };
    $$("[data-catalog-file]").forEach((input) => input.addEventListener("change", async () => {
      if (!input.files.length) return;
      try {
        const r = await uploadCsv("/api/catalogs/import?kind=" + encodeURIComponent(input.dataset.catalogFile), input.files[0]);
        pagerState(catalogPagerKey(input.dataset.catalogFile)).page = 1;
        toast(`Catálogo importado: ${r.created} nuevo(s), ${r.updated} actualizado(s).`);
        viewCatalogs();
      } catch (err) { toast(err.message, true); }
    }));
    $$("[data-catalog-template]").forEach((b) => b.addEventListener("click", async () => {
      try {
        const text = await api("/api/catalogs/template?kind=" + encodeURIComponent(b.dataset.catalogTemplate));
        const url = URL.createObjectURL(new Blob([text], { type: "text/csv" }));
        const a = document.createElement("a");
        a.href = url; a.download = "plantilla-" + b.dataset.catalogTemplate + ".csv"; a.click();
        URL.revokeObjectURL(url);
      } catch (err) { toast(err.message, true); }
    }));
    $$("[data-catalog-form]").forEach((form) => form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(form);
      try {
        await api("/api/catalogs", { method: "POST", body: { kind: form.dataset.catalogForm, code: f.code.trim(), name: f.name.trim(), rfc: form.dataset.catalogForm === "proveedor" ? f.code.trim() : "" } });
        pagerState(catalogPagerKey(form.dataset.catalogForm)).page = 1;
        toast("Guardado en el catálogo.");
        viewCatalogs();
      } catch (err) { toast(err.message, true); }
    }));
    $$("[data-catalog-toggle]").forEach((b) => b.addEventListener("click", async () => {
      try {
        await api("/api/catalogs/" + encodeURIComponent(b.dataset.catalogToggle), { method: "PUT", body: {
          kind: b.dataset.kind, code: b.dataset.code, name: b.dataset.name,
          rfc: b.dataset.kind === "proveedor" ? b.dataset.code : "", active: b.dataset.active === "1",
        } });
        pagerState(catalogPagerKey(b.dataset.kind)).page = 1;
        toast(b.dataset.active === "1" ? "Reactivado." : "Desactivado; no se borra el historial.");
        viewCatalogs();
      } catch (err) { toast(err.message, true); }
    }));
    const efosFile = $("#efos-file");
    if (efosFile) efosFile.addEventListener("change", async () => {
      if (!efosFile.files.length) return;
      const errEl = $("#efos-error");
      try {
        const r = await uploadCsv("/api/fiscal/efos/import", efosFile.files[0]);
        toast(`Lista 69-B importada: ${r.entries_count} RFC.`);
        viewCatalogs();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    const efosRefresh = $("#efos-refresh");
    if (efosRefresh) efosRefresh.addEventListener("click", async () => {
      const errEl = $("#efos-error");
      setBusy(efosRefresh, true, "Descargando…");
      try {
        const r = await api("/api/fiscal/efos/refresh", { method: "POST", body: {} });
        toast(`Lista 69-B actualizada: ${r.entries_count} RFC.`);
        viewCatalogs();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; setBusy(efosRefresh, false); }
    });
  } catch (err) { errorBox(err, "catalogos"); }
}

/* ---------- Fuentes de fondos ---------- */
async function viewSources() {
  loading("Cargando fuentes…");
  try {
    const allSources = await loadSources(true);
    const sourcesResp = await api("/api/funding-sources?" + pageParams("fuentes", new URLSearchParams({sort:"nombre",dir:"asc"})));
    const sources = asList(sourcesResp); pagerMeta("fuentes", sourcesResp);
    const editing = allSources.find((s) => String(s.id) === String(state.editingSourceId));
    vistaEl().innerHTML = `
      ${isAdmin() ? `<section class="card"><h2>${editing ? "Editar fuente" : "Nueva fuente de fondos"}</h2>
        <p class="muted">Registra de dónde sale el dinero. Cada comprobante elige una fuente y el sistema calcula el saldo.</p>
        <details><summary>Tipos de fuente</summary>
          <p>Banco, caja chica, tarjeta, efectivo de un empleado o anticipo/préstamo interno.</p>
        </details>
        <form id="form-source"><div class="grid-3">
          <div class="field"><label for="src-name">Nombre</label>
            <input id="src-name" name="name" required value="${esc(editing?.name || "")}" placeholder="Ej. BBVA nómina, Caja chica oficina"></div>
          <div class="field"><label for="src-type">Tipo</label>
            <select id="src-type" name="type">
              ${["banco", "caja_chica", "tarjeta", "efectivo_empleado", "anticipo"].map((t) =>
                `<option value="${t}" ${editing?.type === t ? "selected" : ""}>${STATUS[t][0]}</option>`).join("")}
            </select></div>
          <div class="field"><label for="src-bank">Banco</label>
            <input id="src-bank" name="bank" value="${esc(editing?.bank || "")}" placeholder="Ej. BBVA, Banorte…"></div>
          <div class="field"><label for="src-last4">Últimos 4 dígitos</label>
            <input id="src-last4" name="last4" maxlength="4" inputmode="numeric" value="${esc(editing?.last4 || "")}" placeholder="1234"></div>
          <div class="field"><label for="src-currency">Moneda</label>
            <input id="src-currency" name="currency" maxlength="3" value="${esc(editing?.currency || "MXN")}" style="text-transform:uppercase"></div>
          <div class="field"><label for="src-responsible">Responsable (anticipo / efectivo)</label>
            <input id="src-responsible" name="responsible_name" value="${esc(editing?.responsible_name || "")}" placeholder="Nombre de la persona">
            <span class="hint">Obligatorio en anticipo y efectivo empleado: es dinero de esa persona.</span></div>
          <div class="field"><label for="src-opening">Saldo inicial / anticipo entregado (MXN)</label>
            <input id="src-opening" name="opening" inputmode="decimal" value="${editing ? centsToInput(editing.opening_balance_cents) : "0.00"}">
            <span class="hint">En anticipo es lo entregado; en efectivo empleado normalmente 0.</span></div>
          <div class="field"><label for="src-limit">Límite de tarjeta (MXN)</label>
            <input id="src-limit" name="credit_limit" inputmode="decimal" value="${editing ? centsToInput(editing.credit_limit_cents) : "0.00"}">
            <span class="hint">Solo tarjeta. Sin límite no se valida crédito disponible.</span></div>
          <div class="field"><label for="src-fondo">Fondo fijo caja chica (MXN)</label>
            <input id="src-fondo" name="fixed_fund" inputmode="decimal" value="${editing ? centsToInput(editing.fixed_fund_cents) : "0.00"}">
            <span class="hint">Solo caja chica: monto fijo de la caja. Disponible = fondo − comprobado − por comprobar.</span></div>
          <label class="check"><input type="checkbox" name="active" ${!editing || editing.active !== false ? "checked" : ""}> Fuente activa</label>
        </div>
        <p class="form-error" id="src-error" role="alert" hidden></p>
        <div class="actions">
          <button class="btn btn--primary" type="submit">${editing ? "Guardar cambios" : "Crear fuente"}</button>
          ${editing ? `<button class="btn btn--ghost" type="button" id="src-cancel">Cancelar edición</button>` : ""}
        </div></form></section>` : ""}
      <section class="card"><h2>Fuentes (${pagerState("fuentes").total})</h2>
        ${sources.length ? `<div class="table-wrap"><table>
          <thead><tr><th scope="col">Nombre</th><th scope="col">Tipo</th><th scope="col">Banco / terminación</th>
          <th scope="col">Estado</th><th scope="col" class="num">Inicial</th><th scope="col" class="num">Entradas</th><th scope="col" class="num">Comprobado</th><th scope="col" class="num">Sin comprobante</th><th scope="col" class="num">Tránsito</th><th scope="col" class="num">Saldo</th><th scope="col" class="num">Disponible</th><th scope="col" class="num">Diferencia</th><th scope="col" class="num">Por reponer / reembolsar</th>
          <th scope="col">Acciones</th></tr></thead>
          <tbody>${sources.map((s) => `<tr>
            <td data-label="Nombre"><strong>${esc(s.name)}</strong>${s.responsible_name ? `<br><span class="muted small">${esc(s.responsible_name)}</span>` : ""}</td>
            <td data-label="Tipo">${badge(s.type)}</td>
            <td data-label="Banco / terminación">${esc(s.bank || "—")}${s.last4 ? " · ••" + esc(s.last4) : ""} · ${esc(s.currency || "MXN")}</td>
            <td data-label="Estado">${s.active === false ? `<span class="badge badge--neutral">Inactiva</span>` : `<span class="badge badge--ok">Activa</span>`}</td>
            <td data-label="Inicial" class="num">${money(s.opening_balance_cents)}</td>
            <td data-label="Entradas" class="num">${money(s.entradas_cents)}</td>
            <td data-label="Comprobado" class="num">${money(s.comprobado_cents)}</td>
            <td data-label="Sin comprobante" class="num">${money(s.sin_comprobante_cents)}</td>
            <td data-label="Tránsito" class="num">${money(s.transito_cents)}</td>
            <td data-label="Saldo" class="num"><strong>${money(s.balance_cents)}</strong></td>
            <td data-label="Disponible" class="num"><strong>${s.type === "tarjeta" && !(Number(s.credit_limit_cents) > 0) ? "sin límite" : money(s.disponible_cents)}</strong></td>
            <td data-label="Diferencia" class="num">${money(s.diferencia_cents)}</td>
            <td data-label="Por reponer / reembolsar" class="num"><strong>${money(Number(s.por_reponer_cents || 0) + Number(s.por_reembolsar_cents || 0))}</strong></td>
            <td data-label="Acciones" class="cell-actions">
              ${isAdmin() ? `<button class="btn btn--ghost btn--sm" type="button" data-source-edit="${esc(s.id)}">Editar</button>` : ""}
            </td></tr>`).join("")}</tbody></table></div>`
        : emptyState("Sin fuentes todavía", "Crea tu primer banco, tarjeta o caja chica; luego podrás crear lotes sobre esa fuente.")}
        ${pagerHtml("fuentes")}
      </section>`;
    bindPager("fuentes", viewSources);
    const form = $("#form-source");
    if (form) form.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(form), errEl = $("#src-error"); errEl.hidden = true;
      try {
        if (f.last4 && !/^\d{4}$/.test(f.last4.trim())) throw new Error("Los últimos dígitos deben ser exactamente 4 números.");
        const body = {
          name: f.name.trim(), type: f.type, bank: f.bank.trim(), last4: f.last4.trim(),
          currency: (f.currency.trim() || "MXN").toUpperCase(),
          opening_balance_cents: requireCents(f, "opening", "Saldo inicial", true),
          fixed_fund_cents: requireCents(f, "fixed_fund", "Fondo fijo", true),
          credit_limit_cents: requireCents(f, "credit_limit", "Límite de tarjeta", true),
          responsible_name: (f.responsible_name || "").trim(),
          active: !!form.querySelector("[name=active]").checked,
        };
        if (editing) await api("/api/funding-sources/" + encodeURIComponent(editing.id), { method: "PUT", body });
        else await api("/api/funding-sources", { method: "POST", body });
        state.editingSourceId = null;
        toast(editing ? "Fuente actualizada." : "Fuente creada.");
        viewSources();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    const cancel = $("#src-cancel");
    if (cancel) cancel.addEventListener("click", () => { state.editingSourceId = null; viewSources(); });
    $$("[data-source-edit]").forEach((b) => b.addEventListener("click", () => {
      state.editingSourceId = b.dataset.sourceEdit; viewSources();
      window.scrollTo({ top: 0, behavior: "smooth" });
    }));
  } catch (err) { errorBox(err, "fuentes"); }
}

/* ---------- Aprobaciones pendientes (solo administrador) ---------- */
const approvalFilters = { category: "" };
const APPROVAL_CATEGORIES = [
  ["", "Todas"], ["extemporaneo", "Extemporáneos"], ["sin_fondos", "Sin fondos"],
  ["gasto_pendiente", "Gastos por aprobar"], ["no_duplicado", "No es duplicado"],
  ["reverso", "Reversos"],
];
async function viewApprovals() {
  if (!isAdmin()) { go("panel"); return; }
  loading("Cargando aprobaciones pendientes…");
  try {
    const params = pageParams("aprobaciones", new URLSearchParams({ sort: "prioridad", dir: "asc" }));
    if (approvalFilters.category) params.set("category", approvalFilters.category);
    const resp = await api("/api/approvals/pending?" + params);
    const items = asList(resp); pagerMeta("aprobaciones", resp);
    const pg = pagerState("aprobaciones");
    const catLabel = (c) => ({ extemporaneo: "Extemporáneo", sin_fondos: "Sin fondos", gasto_pendiente: "Gasto por aprobar", no_duplicado: "No es duplicado", reverso: "Reverso" }[c] || c);
    vistaEl().innerHTML = `
      <section class="card"><h2>Bandeja del administrador (${pg.total})</h2>
        <p class="muted">Revisa las solicitudes pendientes. Solo el administrador decide; cada decisión requiere motivo y queda auditada.</p>
        <details><summary>Reglas de aprobación</summary>
          <p>La bandeja ordena primero los bloqueos y las solicitudes más antiguas. Incluye extemporáneos, casos sin fondos, gastos por aprobar, solicitudes de no duplicado y reversos. No puedes decidir una solicitud propia: debe hacerlo otro administrador. Los gastos sin fondos no se aprueban hasta resolver su origen; sí se pueden rechazar con motivo.</p>
        </details>
        <form id="form-aprobaciones-filtro" class="toolbar" style="align-items:end">
          <div class="field"><label for="ap-cat">Tipo</label>
            <select id="ap-cat">${APPROVAL_CATEGORIES.map(([v, label]) =>
              `<option value="${v}" ${approvalFilters.category === v ? "selected" : ""}>${label}</option>`).join("")}</select></div>
          <div class="field"><label for="ap-q">Buscar</label>
            <input id="ap-q" value="${esc(pg.q || "")}" placeholder="Emisor, folio, motivo o quién lo pidió"></div>
          <button class="btn btn--primary" type="submit">Filtrar</button>
        </form>
        <div class="actions"><button class="btn btn--primary" type="button" id="ap-lote" disabled>Aprobar seleccionados (0/20)</button>
        <span class="muted small">Hasta 20 gastos elegibles, con un motivo común.</span></div>
        <details><summary>¿Qué gastos entran en el lote?</summary>
          <p>Solo gastos por aprobar sin condiciones especiales y que no hayas solicitado ni capturado. Cada gasto se revalida antes de aprobarse. Los extemporáneos, casos sin fondos, solicitudes de no duplicado y reversos requieren una decisión individual.</p>
        </details>
        ${items.length ? `<div class="table-wrap"><table class="approvals-table">
          <thead><tr><th scope="col">Lote</th><th scope="col">Prioridad</th><th scope="col">Tipo</th><th scope="col">Comprobante</th><th scope="col" class="num">Monto</th>
          <th scope="col">Motivo</th><th scope="col">Lo pidió / capturó</th><th scope="col">Fecha</th><th scope="col">Decisión</th></tr></thead>
          <tbody>${items.map((it, idx) => {
            const cats = Array.isArray(it.categories) && it.categories.length ? it.categories : [it.category];
            const sinFondos = cats.includes("sin_fondos");
            const prioTone = it.priority === "alta" ? "bad" : it.priority === "media" ? "warn" : "neutral";
            return `<tr>
            <td data-label="Lote">${it.batch_eligible
              ? `<input type="checkbox" data-ap-lote="${idx}" aria-label="Seleccionar para lote seguro">`
              : `<span class="muted small" title="${esc(it.batch_block_reason || "Decisión individual")}" aria-label="Decisión individual">IND</span>`}</td>
            <td data-label="Prioridad"><span class="badge badge--${prioTone}">${esc(it.priority || "baja")}</span><br><span class="muted small">${esc(it.age_days ?? 0)} día(s) esperando</span></td>
            <td data-label="Tipo">${cats.map((c) => `<span class="badge badge--warn">${esc(it.category === c && it.category_label ? it.category_label : catLabel(c))}</span>`).join(" ")}</td>
            <td data-label="Comprobante"><strong>${esc(it.title || it.issuer_name || "Comprobante")}</strong>${it.folio ? `<br><span class="muted small">Folio ${esc(it.folio)}</span>` : ""}
              <br><button class="btn btn--ghost btn--sm" type="button" data-ap-ver="${esc(it.document_id)}">Ver comprobante</button></td>
            <td data-label="Monto" class="num"><strong>${money(it.total_cents)}</strong> ${esc(it.currency || "MXN")}</td>
            <td data-label="Motivo" class="cell-memo">${memoCeldaHtml({
              titulo: "Motivo de la aprobación pendiente",
              subtitulo: `${it.title || it.issuer_name || "Comprobante"}${it.folio ? " · Folio " + it.folio : ""} · ${money(it.total_cents)} ${it.currency || "MXN"}`,
              secciones: [["Prioridad", it.priority_reason || "—"], ["Motivo", it.reason || "Sin motivo registrado."], ...(sinFondos ? [["Sin fondos", "No se aprueba hasta reponer, autorizar o cambiar el origen."]] : [])],
              resumen: sinFondos ? "Sin fondos suficientes. " + textoCortoTabla(it.reason || "", 72) : undefined,
              forzarBoton: true,
            })}</td>
            <td data-label="Lo pidió / capturó">${esc(it.requested_by_name || "—")}</td>
            <td data-label="Fecha" class="nowrap">${fmtDateTime(it.created_at)}</td>
            <td data-label="Decisión" class="cell-actions">${it.can_decide === false
              ? `<span class="muted small">Lo creaste o solicitaste tú: lo decide otro administrador.</span>`
              : `<button class="btn btn--primary btn--sm" type="button" data-ap-ok="${idx}" ${sinFondos ? `disabled title="Sin fondos suficientes: primero resuelve los fondos"` : ""}>Aprobar</button>
                 <button class="btn btn--danger btn--sm" type="button" data-ap-no="${idx}">Rechazar</button>`}</td>
          </tr>`; }).join("")}</tbody></table></div>`
        : emptyState("Sin aprobaciones pendientes", approvalFilters.category || pg.q
            ? "Nada pendiente con ese filtro. Quita el filtro para ver toda la bandeja."
            : "No hay extemporáneos, sin fondos, no duplicado ni reversos esperando tu decisión.")}
        ${pagerHtml("aprobaciones")}
      </section>`;
    bindPager("aprobaciones", viewApprovals);
    $("#form-aprobaciones-filtro").addEventListener("submit", (ev) => {
      ev.preventDefault();
      approvalFilters.category = $("#ap-cat").value;
      pg.q = $("#ap-q").value.trim(); pg.page = 1;
      viewApprovals();
    });
    $$("[data-ap-ver]").forEach((b) => b.addEventListener("click", () => {
      go("comprobantes");
      let intentos = 0;
      const t = setInterval(() => {
        intentos++;
        if (document.querySelector("#doc-detalle")) { clearInterval(t); showDocument(b.dataset.apVer); }
        else if (intentos > 40) clearInterval(t);
      }, 150);
    }));
    const loteBtn = $("#ap-lote");
    const loteSeleccion = () => $$("[data-ap-lote]:checked").map((c) => items[Number(c.dataset.apLote)]);
    const refrescaLote = () => {
      const n = loteSeleccion().length;
      loteBtn.disabled = n === 0 || n > 20;
      loteBtn.textContent = `Aprobar seleccionados en lote seguro (${n}/20)`;
    };
    $$("[data-ap-lote]").forEach((c) => c.addEventListener("change", refrescaLote));
    loteBtn.addEventListener("click", async () => {
      const sel = loteSeleccion();
      if (!sel.length || sel.length > 20) { toast("Selecciona de 1 a 20 gastos elegibles para el lote seguro.", true); return; }
      const total = sel.reduce((a, it) => a + (Number(it.total_cents) || 0), 0);
      const reason = await motivoDialog({
        titulo: `Aprobar ${sel.length} gasto(s) en lote seguro`,
        texto: `Total ${money(total)}. Revisaremos fondos, periodo, total y autoría de cada gasto. Si alguno no cumple, no se aprueba ninguno. El motivo quedará auditado.`,
        okLabel: "Aprobar lote",
        placeholder: "Qué revisaste en estos gastos (mínimo 10 caracteres)",
        onSubmit: (r) => api("/api/approvals/batch-approve", { method: "POST", body: { reason: r, items: sel.map((it) => ({ document_id: it.document_id, expected_total_cents: it.total_cents })) } }),
      });
      if (reason == null) return;
      toast(`${sel.length} gasto(s) aprobados en lote seguro y registrados en auditoría.`);
      viewApprovals();
    });
    const decide = async (it, decision) => {
      const path = it.category === "reverso"
        ? "/api/period-adjustments/" + encodeURIComponent(it.id) + "/approval"
        : "/api/documents/" + encodeURIComponent(it.document_id) +
          (it.category === "no_duplicado" ? "/not-duplicate/approval" : "/approval");
      const reason = await motivoDialog({
        titulo: (decision === "aprobado" ? "Aprobar: " : "Rechazar: ") + (it.category_label || catLabel(it.category)),
        texto: `${it.title || "Comprobante"} por ${money(it.total_cents)}. Tu decisión queda en auditoría con tu nombre y el motivo.`,
        okLabel: decision === "aprobado" ? "Aprobar" : "Rechazar",
        placeholder: "Qué revisaste y por qué decides así",
        onSubmit: (r) => api(path, { method: "POST", body: { decision, reason: r, expected_total_cents: it.total_cents, ...(it.category === "reverso" || it.category === "no_duplicado" ? {} : { expected_approval_status: "pendiente" }) } }),
      });
      if (reason == null) return;
      toast(decision === "aprobado" ? "Aprobado y registrado en auditoría." : "Rechazado y registrado en auditoría.");
      if (items.length === 1 && pg.page > 1) pg.page--;
      viewApprovals();
    };
    $$("[data-ap-ok]").forEach((b) => b.addEventListener("click", () => decide(items[Number(b.dataset.apOk)], "aprobado")));
    $$("[data-ap-no]").forEach((b) => b.addEventListener("click", () => decide(items[Number(b.dataset.apNo)], "rechazado")));
  } catch (err) { errorBox(err, "aprobaciones"); }
}

/* ---------- Mi perfil (todos los roles) ---------- */
async function viewProfile() {
  loading("Cargando tu perfil…");
  try {
    const me = await api("/api/me");
    const u = me.user || {}, t = me.tenant || {};
    vistaEl().innerHTML = `
      <section class="card"><h2>Mi perfil</h2>
        <p class="muted">Aquí editas tu nombre. Tu correo, tu rol y si tu cuenta está activa los decide el administrador en Usuarios.</p>
        <form id="form-profile"><div class="grid-2">
          <div class="field"><label for="pf-name">Nombre</label>
            <input id="pf-name" name="name" required maxlength="200" value="${esc(u.name || "")}" autocomplete="name"></div>
          <div class="field"><label for="pf-email">Correo (no editable)</label>
            <input id="pf-email" value="${esc(u.email || "")}" disabled></div>
          <div class="field"><label for="pf-role">Rol (lo asigna el administrador)</label>
            <input id="pf-role" value="${esc(roleLabel())}" disabled></div>
          <div class="field"><label for="pf-company">Empresa</label>
            <input id="pf-company" value="${esc(t.name || "")}" disabled></div>
        </div>
        <p class="form-error" id="pf-error" role="alert" hidden></p>
        <button class="btn btn--primary" type="submit">Guardar mi nombre</button></form></section>`;
    $("#form-profile").addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const errEl = $("#pf-error"); errEl.hidden = true;
      try {
        const name = $("#pf-name").value.trim();
        if (!name) throw new Error("Escribe tu nombre.");
        const r = await api("/api/me", { method: "PUT", body: { name } });
        if (r.user) store.saveSession({ user: r.user });
        const nu = store.user || {};
        $("#user-info").innerHTML = `<strong>${esc(nu.name || nu.email || "")}</strong><br><span class="muted">${esc(roleLabel())}</span>`;
        $("#topbar-user").innerHTML = `${esc(nu.name || "")}<br>${esc(roleLabel())}${(store.tenant && store.tenant.name) ? " · " + esc(store.tenant.name) : ""}`;
        toast("Perfil actualizado.");
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
  } catch (err) { errorBox(err, "perfil"); }
}

/* Editar usuario (admin): nombre y rol en modal; desactivar/reactivar va
   aparte con confirmación. El backend decide; aquí solo se muestra. */
function editUserDialog(u, onSaved) {
  const dlg = document.createElement("dialog");
  dlg.className = "memo-dialog";
  const esYo = String(u.id) === String((store.user || {}).id || "");
  const roles = [["digitalizador", "Digitalizador"], ["aprobador", "Aprobador"], ["lectura", "Solo lectura"], ["contador", "Contador"], ...(String(u.role || "").toLowerCase() === "admin" ? [["admin", "Administrador"]] : [])];
  dlg.innerHTML = `
    <h2>Editar usuario</h2>
    <p class="muted">${esc(u.email || "")} · ${u.active === false ? "Desactivado" : "Activo"}</p>
    <form id="form-edit-user"><div class="grid-2">
      <div class="field"><label for="eu-name">Nombre</label>
        <input id="eu-name" required maxlength="200" value="${esc(u.name || "")}"></div>
      <div class="field"><label for="eu-role">Rol</label>
        <select id="eu-role" ${esYo ? "disabled" : ""}>
          ${roles.map(([v, label]) => `<option value="${v}" ${String(u.role || "").toLowerCase() === v ? "selected" : ""}>${label}</option>`).join("")}
        </select>
        ${esYo ? `<span class="hint">No puedes cambiar tu propio rol; lo hace otro administrador.</span>`
               : `<span class="hint">Si cambias el rol, sus sesiones abiertas se cierran al instante.</span>`}</div>
    </div>
    <p class="form-error" id="eu-error" role="alert" hidden></p>
    <div class="dialog-actions">
      <button class="btn btn--ghost" type="button" data-eu-cancelar>Cancelar</button>
      <button class="btn btn--primary" type="submit">Guardar cambios</button>
    </div></form>`;
  document.body.appendChild(dlg);
  const cerrar = () => { if (dlg.open) dlg.close(); dlg.remove(); };
  dlg.querySelector("[data-eu-cancelar]").addEventListener("click", cerrar);
  dlg.addEventListener("cancel", () => setTimeout(cerrar, 0));
  dlg.querySelector("#form-edit-user").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const errEl = dlg.querySelector("#eu-error"); errEl.hidden = true;
    try {
      const body = { name: dlg.querySelector("#eu-name").value.trim() };
      if (!body.name) throw new Error("Escribe el nombre.");
      if (!esYo) body.role = dlg.querySelector("#eu-role").value;
      await api("/api/users/" + encodeURIComponent(u.id), { method: "PUT", body });
      cerrar(); toast("Usuario actualizado."); onSaved();
    } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
  });
  dlg.showModal();
  dlg.querySelector("#eu-name").focus();
}

/* ---------- Usuarios (admin) ---------- */
async function viewUsers() {
  if (!isAdmin()) { go("panel"); return; }
  loading("Cargando usuarios…");
  try {
    const usersResp = await api("/api/users?" + pageParams("usuarios", new URLSearchParams({sort:"nombre",dir:"asc"}))); const users = asList(usersResp); pagerMeta("usuarios", usersResp); const activation = await api("/api/admin/activation").catch(()=>({items:[]})); const me = await api("/api/me").catch(()=>({user:{}}));
    vistaEl().innerHTML = `
      <section class="card"><h2>Empresa</h2>
        <p class="muted">Personaliza el nombre y RFC que se muestran en la aplicación.</p>
        <form id="form-company"><div class="grid-2">
          <div class="field"><label for="co-name">Nombre de la empresa</label><input id="co-name" name="name" required value="${esc((store.tenant && store.tenant.name) || "")}"></div>
          <div class="field"><label for="co-rfc">RFC</label><input id="co-rfc" name="rfc" required maxlength="13" value="${esc((store.tenant && store.tenant.rfc) || "")}"></div>
          <div class="field"><label for="co-limite">Límite de aprobación (MXN)</label>
            <input id="co-limite" name="approval_limit" inputmode="decimal" value="${centsToInput((store.tenant && store.tenant.approval_limit_cents) ?? 500000)}">
            <span class="hint">Arriba de este monto, solo el administrador aprueba. 0 = todo gasto exige su aprobación.</span></div>
        </div><p class="form-error" id="co-error" role="alert" hidden></p>
        <button class="btn btn--primary" type="submit">Guardar empresa</button></form></section>
      <section class="card"><h2>Activación por cliente</h2><p class="muted">Funciones opcionales por empresa (SAT, MFA obligatorio, HTTPS, respaldo). Aquí solo se consulta el estado: <strong>no hay botón para encenderlas en esta pantalla</strong>; las activa quien instala el sistema, por configuración, cuando el cliente las necesita. Todo apagado en desarrollo es lo esperado.</p>
      ${(activation.items||[]).map((i)=>`<p><strong>${esc(i.name)}:</strong> <span class="badge ${i.enabled?"badge--ok":"badge--neutral"}">${i.enabled?"Encendido":"Apagado"}</span><br><span class="muted small">Configuración: ${esc(i.switch)}. Para activarla falta: ${esc(i.missing)}</span></p>`).join("")}</section>
      <section class="card"><h2>Mi MFA (código extra al entrar)</h2>
      <p class="muted small">MFA pide un código de 6 dígitos de una app autenticadora en tu teléfono, además de tu contraseña. Es opcional en uso local; actívalo solo si tienes la app lista y guarda los códigos de recuperación.</p><p class="muted">${me.user&&me.user.mfa_enabled?"MFA activado en tu cuenta.":"MFA apagado en tu cuenta. Actívalo cuando quieras; no bloquea el uso local."}</p>
      ${me.user&&me.user.mfa_enabled?`<div class="grid-2"><div class="field"><label for="mfa-disable-password">Tu contraseña</label><input id="mfa-disable-password" type="password" autocomplete="current-password"></div><div class="field"><label for="mfa-disable-code">Código MFA vigente</label><input id="mfa-disable-code" inputmode="numeric" autocomplete="one-time-code"></div></div><div class="actions"><button class="btn btn--ghost" type="button" id="mfa-disable">Desactivar MFA</button></div>`:`<div class="field"><label for="mfa-enroll-password">Tu contraseña</label><input id="mfa-enroll-password" type="password" autocomplete="current-password"></div><div class="actions"><button class="btn btn--primary" type="button" id="mfa-enroll">Activar MFA</button></div>`}<div id="mfa-box"></div></section>
      <section class="card"><h2>Invitar / crear usuario</h2>
        <p class="muted"><strong>Digitalizador:</strong> sube y captura, no cierra ni exporta. <strong>Aprobador:</strong> no decide aprobaciones ni firma la muestra de control (solo el administrador). <strong>Lectura:</strong> solo consulta. <strong>Contador:</strong> concilia, cierra y exporta; no decide aprobaciones ni firma la muestra. <strong>Administrador:</strong> todo, incluidos usuarios, la bandeja de aprobaciones pendientes y la revisión de muestra. No se crea otro administrador con contraseña temporal conocida: eso permitiría aprobar gastos propios entrando como la otra cuenta.</p>
        <form id="form-user"><div class="grid-2">
          <div class="field"><label for="usr-name">Nombre</label><input id="usr-name" name="name" required placeholder="Nombre y apellidos"></div>
          <div class="field"><label for="usr-email">Correo</label><input id="usr-email" name="email" type="email" required placeholder="persona@empresa.mx"></div>
          <div class="field"><label for="usr-password">Contraseña temporal (mínimo 10, con mayúscula, número y símbolo)</label>
            <input id="usr-password" name="password" type="password" autocomplete="new-password" required minlength="10" maxlength="72"></div>
          <div class="field"><label for="usr-role">Rol</label>
            <select id="usr-role" name="role">
              <option value="digitalizador">Digitalizador</option><option value="aprobador">Aprobador</option><option value="lectura">Solo lectura</option>
              <option value="contador">Contador</option>
            </select></div>
        </div>
        <p class="form-error" id="usr-error" role="alert" hidden></p>
        <button class="btn btn--primary" type="submit">Crear usuario</button></form></section>
      <section class="card"><h2>Usuarios de la empresa (${pagerState("usuarios").total})</h2>
        ${users.length ? `<div class="table-wrap"><table>
          <thead><tr><th scope="col">Nombre</th><th scope="col">Correo</th><th scope="col">Rol</th><th scope="col">Estado</th><th scope="col">Acciones</th></tr></thead>
          <tbody>${users.map((u) => `<tr>
            <td data-label="Nombre"><strong>${esc(u.name || "—")}</strong></td>
            <td data-label="Correo">${esc(u.email || "—")}</td>
            <td data-label="Rol"><span class="badge badge--info">${esc({ admin: "Administrador", contador: "Contador", digitalizador: "Digitalizador", aprobador: "Aprobador", lectura: "Solo lectura" }[String(u.role || "").toLowerCase()] || u.role || "—")}</span></td>
            <td data-label="Estado">${u.active === false ? `<span class="badge badge--neutral">Desactivado</span>` : `<span class="badge badge--ok">Activo</span>`}</td>
            <td data-label="Acciones" class="cell-actions">
              <button class="btn btn--ghost btn--sm" type="button" data-user-edit="${esc(u.id)}">Editar</button>
              ${String(u.id) === String((store.user || {}).id || "")
                ? `<span class="muted small">Eres tú: no puedes desactivarte.</span>`
                : u.active === false
                  ? `<button class="btn btn--ghost btn--sm" type="button" data-user-reactivate="${esc(u.id)}">Reactivar</button>`
                  : `<button class="btn btn--ghost btn--sm" type="button" data-user-deactivate="${esc(u.id)}">Desactivar</button>`}
            </td>
          </tr>`).join("")}</tbody></table></div>
        <p class="muted small">Desactivar no borra al usuario ni su historial: deja de poder entrar, sus sesiones abiertas se cierran al instante y puedes reactivarlo cuando quieras.</p>`
        : emptyState("Sin usuarios", "Crea el primer usuario de tu equipo.")}
        ${pagerHtml("usuarios")}
      </section>`;
    bindPager("usuarios", viewUsers);
    $$("[data-user-edit]").forEach((b) => b.addEventListener("click", () => {
      const u = users.find((x) => String(x.id) === String(b.dataset.userEdit));
      if (u) editUserDialog(u, viewUsers);
    }));
    $$("[data-user-deactivate]").forEach((b) => b.addEventListener("click", async () => {
      const u = users.find((x) => String(x.id) === String(b.dataset.userDeactivate));
      if (!u) return;
      if (!await confirmDialog("Desactivar usuario", `¿Desactivar a ${u.name || u.email}? No podrá entrar y sus sesiones abiertas se cerrarán al instante. Su historial se conserva y podrás reactivarlo.`, "Desactivar")) return;
      try { await api("/api/users/" + encodeURIComponent(u.id), { method: "PUT", body: { active: false } }); toast("Usuario desactivado. Su historial se conserva."); viewUsers(); }
      catch (err) { toast(err.message, true); }
    }));
    $$("[data-user-reactivate]").forEach((b) => b.addEventListener("click", async () => {
      const u = users.find((x) => String(x.id) === String(b.dataset.userReactivate));
      if (!u) return;
      if (!await confirmDialog("Reactivar usuario", `¿Reactivar a ${u.name || u.email}? Podrá entrar de nuevo con su contraseña de siempre.`, "Reactivar")) return;
      try { await api("/api/users/" + encodeURIComponent(u.id), { method: "PUT", body: { active: true } }); toast("Usuario reactivado."); viewUsers(); }
      catch (err) { toast(err.message, true); }
    }));
    const disBtn=$("#mfa-disable"); if(disBtn) disBtn.addEventListener("click",async()=>{try{await api("/api/auth/mfa/disable",{method:"POST",body:{password:$("#mfa-disable-password").value,code:$("#mfa-disable-code").value.trim()}});toast("MFA desactivado.");viewUsers();}catch(e){toast(e.message,true);}});
    const meBtn=$("#mfa-enroll"); if(meBtn) meBtn.addEventListener("click",async()=>{try{const r=await api("/api/auth/mfa/enroll",{method:"POST",body:{password:($("#mfa-enroll-password")||{}).value||""}});$("#mfa-box").innerHTML=`<p>1. Agrega esta clave en tu app autenticadora. 2. Escribe abajo el código de 6 dígitos que genere. 3. Confirma y guarda los códigos de recuperación:</p><p><code>${esc(r.secret)}</code></p><p class="muted small">${esc(r.otpauth_url)}</p><div class="field"><label for="mfa-code">Código de 6 dígitos</label><input id="mfa-code" inputmode="numeric"></div><button class="btn btn--primary" type="button" id="mfa-confirm">Confirmar MFA</button>`;$("#mfa-confirm").addEventListener("click",async()=>{try{const c=await api("/api/auth/mfa/confirm",{method:"POST",body:{code:$("#mfa-code").value.trim()}});$("#mfa-box").innerHTML=`<p><strong>MFA activado.</strong> Guarda estos códigos de recuperación fuera del sistema:</p><p><code>${esc((c.recovery_codes||[]).join(" · "))}</code></p>`;toast("MFA activado.");}catch(e){toast(e.message,true);}});}catch(e){toast(e.message,true);}});
    $("#form-company").addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(ev.target), errEl = $("#co-error"); errEl.hidden = true;
      try {
        const t = await api("/api/company", { method: "PUT", body: { name: f.name.trim(), rfc: f.rfc.trim().toUpperCase(), approval_limit_cents: requireCents(f, "approval_limit", "Límite de aprobación", true) } });
        store.saveSession({ tenant: t }); $("#tenant-info").textContent = [t.name, t.rfc].filter(Boolean).join(" · ");
        toast("Empresa actualizada.");
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
    $("#form-user").addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const f = formData(ev.target), errEl = $("#usr-error"); errEl.hidden = true;
      try {
        if (!/^(?=.*[a-z])(?=.*[A-Z])(?=.*\d)(?=.*[^A-Za-z0-9]).{10,}$/.test(f.password)) throw new Error("La contraseña debe tener al menos 10 caracteres, con mayúscula, minúscula, número y símbolo.");
        await api("/api/users", { method: "POST", body: {
          name: f.name.trim(), email: f.email.trim(), password: f.password, role: f.role,
        } });
        toast("Usuario creado."); viewUsers();
      } catch (err) { errEl.textContent = err.message; errEl.hidden = false; }
    });
  } catch (err) { errorBox(err, "usuarios"); }
}

/* ---------- Sesiones ---------- */
async function viewSessions() {
  loading("Cargando tus sesiones…");
  try {
    const sessionsResp = await api("/api/auth/sessions?" + pageParams("sesiones", new URLSearchParams())); const sessions = asList(sessionsResp); pagerMeta("sesiones", sessionsResp);
    vistaEl().innerHTML = `<section class="card"><h2>Sesiones abiertas (${pagerState("sesiones").total})</h2>
      <p class="muted">Cada fila es un dispositivo con tu cuenta abierta. Si ves uno que no reconoces, revoca su sesión: ese dispositivo tendrá que iniciar sesión de nuevo. Revocar no borra datos.</p>
      ${sessions.length ? `<div class="table-wrap"><table>
        <thead><tr><th scope="col">Dispositivo</th><th scope="col">Creada</th><th scope="col">Último uso</th>
        <th scope="col">Estado</th><th scope="col">Acciones</th></tr></thead>
        <tbody>${sessions.map((s) => `<tr>
          <td data-label="Dispositivo">${esc(s.device || s.user_agent || "Dispositivo")}${s.ip ? `<br><span class="muted small">IP ${esc(s.ip)}</span>` : ""}</td>
          <td data-label="Creada" class="nowrap">${fmtDateTime(s.created_at)}</td>
          <td data-label="Último uso" class="nowrap">${fmtDateTime(s.last_seen_at || s.last_used_at || s.updated_at)}</td>
          <td data-label="Estado">${s.current || s.is_current
            ? `<span class="badge badge--ok">Esta sesión</span>`
            : `<span class="badge badge--info">Activa</span>`}</td>
          <td data-label="Acciones" class="cell-actions">
            <button class="btn btn--ghost btn--sm" type="button" data-revoke="${esc(s.id)}">Revocar sesión</button>
          </td></tr>`).join("")}</tbody></table></div>`
      : emptyState("Sin sesiones registradas", "Cuando inicies sesión en otros dispositivos, aparecerán aquí.")}
      ${pagerHtml("sesiones")}
    </section>`;
    bindPager("sesiones", viewSessions);
    $$("[data-revoke]").forEach((b) => b.addEventListener("click", async () => {
      if (!await confirmDialog("Revocar sesión",
        "Ese dispositivo tendrá que iniciar sesión de nuevo. Si es esta sesión, saldrás de la aplicación.", "Revocar")) return;
      setBusy(b, true, "Revocando…");
      try {
        await api("/api/auth/sessions/" + encodeURIComponent(b.dataset.revoke), { method: "DELETE" });
        toast("Sesión revocada.");
        viewSessions();
      } catch (err) { toast(err.message, true); setBusy(b, false); }
    }));
  } catch (err) { errorBox(err, "sesiones"); }
}

/* ---------- Auditoría ---------- */
async function viewAudit() {
  loading("Cargando auditoría…");
  try {
    const auditResp = await api("/api/audit?" + pageParams("auditoria", new URLSearchParams({sort:"fecha",dir:"desc"}))); const rows = asList(auditResp); pagerMeta("auditoria", auditResp);
    vistaEl().innerHTML = `<section class="card"><h2>Qué ha pasado</h2>
      <p class="muted">Registro de acciones importantes: quién hizo qué y cuándo. Sirve para explicar cierres, aprobaciones, reversos y conciliaciones. No se edita desde aquí.</p>
      ${rows.length ? `<div class="table-wrap"><table>
        <thead><tr><th scope="col">Quién</th><th scope="col">Qué hizo</th><th scope="col">Cuándo</th></tr></thead>
        <tbody>${rows.map((r) => `<tr>
          <td data-label="Quién"><strong>${esc(r.actor_name || "Sistema")}</strong></td>
          <td data-label="Qué hizo" class="cell-memo">${memoCeldaHtml({ titulo: "Detalle de auditoría", subtitulo: `${r.actor_name || "Sistema"} · ${fmtDateTime(r.created_at)}`, secciones: [["Qué hizo", r.summary || r.action || "—"]], etiqueta: "Ver detalle" })}</td>
          <td data-label="Cuándo" class="nowrap">${fmtDateTime(r.created_at)}</td>
        </tr>`).join("")}</tbody></table></div>`
      : emptyState("Sin movimientos en auditoría", "Las acciones importantes (cierres, conciliaciones, sesiones) aparecerán aquí.")}
      ${pagerHtml("auditoria")}
    </section>`;
    bindPager("auditoria", viewAudit);
  } catch (err) { errorBox(err, "auditoria"); }
}

async function viewSecurityAudit() {
  loading("Cargando eventos de seguridad…");
  try {
    const sec = await api("/api/security-events?" + pageParams("eventos-seguridad", new URLSearchParams({sort:"fecha",dir:"desc"}))); pagerMeta("eventos-seguridad", sec);
    const secEvents = asList(sec.events || sec);
    const secResumen = sec.resumen || {};
    const sevLabel = { alta: "Alta", media: "Media", baja: "Baja" };
    vistaEl().innerHTML = `<section class="card"><h2>Eventos de seguridad detectados</h2>
      <p class="muted">Accesos rechazados y solicitudes bloqueadas. Eventos recientes: ${esc(secResumen.total ?? secEvents.length)}.</p>
      <details><summary>¿Qué eventos se registran?</summary>
        <p>Inicios de sesión fallidos, tokens alterados, intentos de acceder a otra empresa, permisos insuficientes, solicitudes mal formadas o demasiado grandes, inyecciones, XSS, archivos rechazados y límites de peticiones. No se incluyen contraseñas ni tokens. Severidad: alta ${esc(secResumen.alta ?? 0)}, media ${esc(secResumen.media ?? 0)}, baja ${esc(secResumen.baja ?? 0)}.</p>
      </details>
      ${secEvents.length ? `<div class="table-wrap"><table>
        <thead><tr><th scope="col">Severidad</th><th scope="col">Qué se detectó</th><th scope="col">Ruta</th><th scope="col">Veces</th><th scope="col">Cuándo</th></tr></thead>
        <tbody>${secEvents.map((e) => `<tr>
          <td data-label="Severidad"><strong>${esc(sevLabel[e.severity] || e.severity || "—")}</strong></td>
          <td data-label="Qué se detectó" class="cell-memo">${memoCeldaHtml({ titulo: "Evento de seguridad", subtitulo: fmtDateTime(e.last_at || e.created_at), secciones: [["Qué se detectó", e.message || e.type || "—"], ...(e.actor_name ? [["Usuario", e.actor_name]] : [])], etiqueta: "Ver detalle" })}</td>
          <td data-label="Ruta" class="cell-memo">${memoCeldaHtml({ titulo: "Ruta del evento", subtitulo: fmtDateTime(e.last_at || e.created_at), secciones: [["Ruta", `${e.method || ""} ${e.path || ""} · HTTP ${e.status ?? ""}`], ...(e.ip ? [["IP", e.ip]] : [])], etiqueta: "Ver ruta" })}</td>
          <td data-label="Veces">${esc(e.count ?? 1)}</td>
          <td data-label="Cuándo" class="nowrap">${fmtDateTime(e.last_at || e.created_at)}</td>
        </tr>`).join("")}</tbody></table></div>`
      : emptyState("Sin eventos de seguridad recientes", "Si alguien intenta entrar sin permiso o mandar datos maliciosos, aparecerá aquí con su severidad.")}
      ${pagerHtml("eventos-seguridad")}
    </section>`;
    bindPager("eventos-seguridad", viewSecurityAudit);
  } catch (err) { errorBox(err, "seguridad"); }
}

/* ---------- Piloto y salida ---------- */
async function viewPilot() {
  loading("Cargando checklist del piloto…");
  try {
    const [check, diag] = await Promise.all([api("/api/pilot/checklist"), api("/api/pilot/diagnostics")]);
    const items = asList(check.items || check);
    const estadoBadge = { listo: "Listo", pendiente: "Pendiente", revisar: "Revisar" };
    const conteos = diag.conteos || {};
    vistaEl().innerHTML = `
      <section class="card"><h2>Salida fácil: llévate todo</h2>
        <p class="muted">Descarga tus datos para continuar en otro sistema o con otro proveedor.</p>
        <details><summary>¿Qué incluye el paquete?</summary>
          <p>El ZIP incluye los originales verificados con SHA-256, datos en CSV y Excel, manifiesto de excluidos con sus motivos, auditoría reciente y checklist. No incluye contraseñas ni secretos y no sustituye el respaldo completo de la base de datos y originales.</p>
          <p class="muted small">Límite: 10,000 comprobantes, 5,000 originales y 200 MB de originales. Si necesitas más, descarga por lote desde «Lotes»; el paquete nunca se entrega truncado en silencio.</p>
        </details>
        <div class="actions">
          <button class="btn btn--primary" type="button" id="btn-paquete-empresa">Paquete de salida empresa completa (ZIP)</button>
          <button class="btn btn--ghost" type="button" id="btn-diagnostico">Diagnóstico seguro para soporte (TXT)</button>
        </div>
        <p class="muted small">El diagnóstico no incluye contraseñas ni secretos.</p>
        <details><summary>¿Qué contiene el diagnóstico?</summary>
          <p>Comprobantes: ${esc(conteos.comprobantes ?? 0)} · Que cuentan: ${esc(conteos.comprobantes_que_cuentan ?? 0)} · Requiere revisión: ${esc(conteos.requiere_revision ?? 0)} · Movimientos sin conciliar: ${esc(conteos.movimientos_sin_conciliar ?? 0)}. Solo incluye conteos y estados; nunca compartas el archivo de configuración ni contraseñas con soporte.</p>
        </details>
      </section>
      <section class="card"><h2>Checklist del piloto</h2>
        <p class="muted">Estado calculado con tus datos de hoy. «Revisar» es lo que el sistema no puede comprobar solo, como tu respaldo externo.</p>
        <div class="table-wrap"><table data-local-page-size="15"><thead><tr><th scope="col">Punto</th><th scope="col">Estado</th><th scope="col">Detalle</th><th scope="col">Qué hacer</th></tr></thead>
        <tbody>${items.map((i) => `<tr>
          <td data-label="Punto"><strong>${esc(i.titulo)}</strong></td>
          <td data-label="Estado">${badge(estadoBadge[i.estado] || i.estado)}</td>
          <td data-label="Detalle" class="cell-memo">${memoCeldaHtml({ titulo: i.titulo, subtitulo: estadoBadge[i.estado] || i.estado, secciones: [["Detalle", i.detalle || "—"]], etiqueta: "Ver detalle" })}</td>
          <td data-label="Qué hacer">${esc(i.accion || "")}</td>
        </tr>`).join("")}</tbody></table></div>
        <details><summary>Alcance del sistema</summary>
          <p class="muted small">Es conciliación de gastos y entrega limpia a contabilidad; no sustituye contabilidad general, ERP, declaraciones ni certificación SAT. La clasificación la confirma tu contador.</p>
        </details>
      </section>`;
    const paquete = $("#btn-paquete-empresa");
    paquete.addEventListener("click", async () => {
      setBusy(paquete, true, "Armando paquete…");
      try { await downloadPilotPackage(""); }
      catch (err) { toast(err.message, true); }
      finally { setBusy(paquete, false); }
    });
    const diagBtn = $("#btn-diagnostico");
    diagBtn.addEventListener("click", async () => {
      setBusy(diagBtn, true, "Descargando…");
      try { await downloadBlob("/api/pilot/diagnostics?format=txt", "diagnostico-seguro.txt"); }
      catch (err) { toast(err.message, true); }
      finally { setBusy(diagBtn, false); }
    });
  } catch (err) { errorBox(err, "piloto"); }
}

/* ---------- Inicio ---------- */
document.addEventListener("DOMContentLoaded", async () => {
  setupAuth();
  /* Al recargar, el access en memoria se perdió a propósito: se recupera
     con la cookie HttpOnly de refresh (con CSRF) y luego /api/me. */
  if (await doRefresh()) {
    try {
      const me = await api("/api/me");
      if (me && (me.user || me.id)) {
        store.saveSession(me.user ? me : { user: me, tenant: me.tenant });
        showApp(); return;
      }
    } catch { /* sesión vencida: login */ }
    store.clear();
  }
  showAuth();
});

/* ---------- Cierre mensual/anual, saldos y reversos ----------
   El backend decide checklist, bloqueos y saldos. Aquí solo se muestra
   y se capturan motivos; nunca se calcula un saldo en el navegador. */
async function viewPeriods() {
  loading("Cargando periodos de conciliación…");
  try {
    const periodsResp = await api("/api/accounting-periods?" + pageParams("periodos", new URLSearchParams({sort:"periodo",dir:"asc"})));
    const periods = asList(periodsResp); pagerMeta("periodos", periodsResp);
    const lastResp = await api("/api/accounting-periods?page=1&page_size=1&sort=periodo&dir=desc").catch(()=>({items:[]}));
    const last = asList(lastResp)[0] || periods[periods.length - 1] || null;
    const now = new Date();
    vistaEl().innerHTML = `
      <section class="card"><h2>Cierre del periodo</h2>
        <p>Revisa los pendientes antes de cerrar. Un periodo cerrado no se modifica.</p>
        <details><summary>¿Qué pasa con los casos especiales?</summary>
          <p>Esto es conciliación de gastos, no contabilidad general. El cierre deja una entrega limpia al contador. Si llega un comprobante de un mes anterior, se revisa si es duplicado; si no lo es, queda como extemporáneo y espera la aprobación del administrador. Si se aprueba, entra como ajuste separado en el periodo abierto. Al cerrar, se abre el siguiente con saldos iniciales iguales a los finales (banco, caja, proveedores, IVA y tránsito). Los errores aprobados o de meses cerrados se corrigen con un reverso trazable en el periodo abierto; el original no se borra.</p>
        </details>
        ${canCloseExport() ? `<form id="form-periodo"><div class="grid-3">
          <div class="field"><label for="per-mes">Mes a abrir</label>
            <select id="per-mes" name="period_month">${MESES.map((m, i) => `<option value="${i + 1}" ${i === now.getMonth() ? "selected" : ""}>${m}</option>`).join("")}</select></div>
          <div class="field"><label for="per-anio">Año</label>
            <input id="per-anio" name="period_year" type="number" min="2000" max="2100" value="${now.getFullYear()}" required></div>
        </div><p class="hint">Solo puedes abrir el primer periodo o el siguiente mes. Al cerrar, el sistema abre el siguiente.</p>
        <p class="form-error" id="per-error" role="alert" hidden></p>
        <button class="btn btn--primary" type="submit">Abrir periodo</button></form>` : `<p class="muted">Tu rol puede consultar; abrir/cerrar periodos es de contador o administrador.</p>`}
      </section>
      <section class="card"><h2>Periodos (${pagerState("periodos").total})</h2>
        ${periods.length ? `<div class="table-wrap"><table>
          <thead><tr><th scope="col">Periodo</th><th scope="col">Estado</th><th scope="col">Cierres</th><th scope="col">Acciones</th></tr></thead>
          <tbody>${periods.map((p) => `<tr>
            <td data-label="Periodo"><strong>${esc(p.label || periodo(p))}</strong></td>
            <td data-label="Estado">${badge(p.status)}</td>
            <td data-label="Cierres">veces cerrado: ${esc(p.close_version || 0)}${p.reopen_count ? ` · reaperturas ${esc(p.reopen_count)}` : ""}</td>
            <td data-label="Acciones" class="cell-actions"><button class="btn btn--ghost btn--sm" type="button" data-period-report="${esc(p.id)}">Ver revisión de cierre y saldos</button></td>
          </tr>`).join("")}</tbody></table></div>`
        : emptyState("Sin periodos todavía", "Abre el primer mes de operación; de ahí los saldos se arrastran en cadena.", "")}
        ${pagerHtml("periodos")}
        <div id="periodo-detalle"></div>
      </section>
      <section class="card"><h2>Reversos (corrección de errores)</h2>
        <p class="muted">El contador registra el reverso con motivo; solo el administrador lo aprueba. El comprobante original se conserva.</p>
        <details><summary>¿Cómo funciona un reverso?</summary>
          <p>El reverso puede ser total o parcial y se registra en el periodo abierto. Lo registra el contador o administrador con motivo obligatorio; lo decide solo el administrador en «Aprobaciones pendientes» o aquí. Nunca se borra el documento original.</p>
        </details>
        <div id="reversos-lista"><p class="muted">Cargando reversos…</p></div>
      </section>
      ${last && last.period_month === 12 && last.status === "cerrado" && canCloseExport() ? `
      <section class="card"><h2>Cierre anual de conciliación del ejercicio ${esc(last.period_year)}</h2>
        <p>Bloquea el ejercicio, reinicia el gasto acumulado y arrastra saldos a enero. No sustituye el cierre contable.</p>
        <details><summary>¿Qué pasa con documentos del ejercicio cerrado?</summary>
          <p>Un documento del año cerrado entra después como ajuste extemporáneo y requiere aprobación del administrador.</p>
        </details>
        <button class="btn btn--primary" type="button" id="btn-cierre-anual" data-year="${esc(last.period_year)}">Cerrar ejercicio ${esc(last.period_year)}</button>
      </section>` : ""}`;
    const form = $("#form-periodo");
    if (form) form.addEventListener("submit", async (e) => {
      e.preventDefault();
      const fd = new FormData(form);
      try {
        await api("/api/accounting-periods", { method: "POST", body: { period_year: Number(fd.get("period_year")), period_month: Number(fd.get("period_month")) } });
        toast("Periodo abierto.");
        viewPeriods();
      } catch (err) { const el = $("#per-error"); el.hidden = false; el.textContent = err.message || "No se pudo abrir el periodo."; }
    });
    bindPager("periodos", viewPeriods);
    $$("[data-period-report]").forEach((b) => b.addEventListener("click", () => showPeriodReport(b.dataset.periodReport)));
    const annual = $("#btn-cierre-anual");
    if (annual) annual.addEventListener("click", async () => {
      let ac;
      const reason = await motivoDialog({
        titulo: "Cierre anual del ejercicio " + annual.dataset.year,
        texto: "Bloquea el ejercicio en este proceso y arrastra saldos de control a enero. No sustituye el cierre contable del contador.",
        okLabel: "Cerrar ejercicio",
        onSubmit: async (r) => { ac = await api("/api/accounting-periods/annual-close", { method: "POST", body: { year: Number(annual.dataset.year), reason: r } }); },
      });
      if (reason == null) return;
      try {
        toast(ac.explanation || "Ejercicio cerrado.");
        viewPeriods();
      } catch (err) { toast(err.message || "No se pudo cerrar el ejercicio.", true); }
    });
    loadAdjustments();
    if (last) showPeriodReport(last.id);
  } catch (err) { errorBox(err, "cierres"); }
}

async function loadAdjustments() {
  const el = $("#reversos-lista");
  if (!el) return;
  try {
    const adjResp = await api("/api/period-adjustments?" + pageParams("reversos", new URLSearchParams({sort:"fecha",dir:"desc"}))); const items = asList(adjResp); pagerMeta("reversos", adjResp);
    el.innerHTML = items.length ? `<div class="table-wrap"><table>
      <thead><tr><th scope="col">Tipo</th><th scope="col">Origen → registro</th><th scope="col" class="num">Importe</th><th scope="col">Estado</th><th scope="col">Motivo y efecto</th><th scope="col">Acciones</th></tr></thead>
      <tbody>${items.map((a) => `<tr>
        <td data-label="Tipo">${esc(String(a.kind || "").replace(/_/g, " "))}</td>
        <td data-label="Origen → registro">${esc(periodoHallazgo(a.origin_period))} → ${esc(periodoHallazgo(a.target_period))}</td>
        <td data-label="Importe" class="num">${money(a.amount_cents)}</td>
        <td data-label="Estado">${badge(a.status)}</td>
        <td data-label="Motivo y efecto" class="cell-memo">${memoCeldaHtml({ titulo: "Motivo y efecto del reverso", subtitulo: `${periodoHallazgo(a.origin_period)} → ${periodoHallazgo(a.target_period)} · ${money(a.amount_cents)}`, secciones: [["Motivo", a.reason || "Sin motivo registrado."], ["Efecto", a.effect || ""]], forzarBoton: true })}</td>
        <td data-label="Acciones" class="cell-actions">${a.status === "pendiente" && isAdmin() && String(a.created_by || "") !== String((store.user || {}).id || "") ? `
          <button class="btn btn--ghost btn--sm" type="button" data-reversal-ok="${esc(a.id)}">Aprobar</button>
          <button class="btn btn--ghost btn--sm" type="button" data-reversal-no="${esc(a.id)}">Rechazar</button>`
          : a.status === "pendiente" ? `<span class="muted small">Lo decide solo el administrador${a.created_by_name ? " (lo pidió " + esc(a.created_by_name) + ")" : ""}.</span>` : ""}</td>
      </tr>`).join("")}</tbody></table></div>`
      : `<p class="muted">Sin reversos registrados.</p>`;
    el.innerHTML += pagerHtml("reversos"); bindPager("reversos", loadAdjustments);
    const decide = async (id, decision) => {
      const reason = await motivoDialog({
        titulo: decision === "aprobado" ? "Aprobar reverso" : "Rechazar reverso",
        texto: "La decisión queda en auditoría con tu nombre. Nadie aprueba su propio reverso.",
        okLabel: decision === "aprobado" ? "Aprobar reverso" : "Rechazar reverso",
        onSubmit: (r) => api("/api/period-adjustments/" + encodeURIComponent(id) + "/approval", { method: "POST", body: { decision, reason: r } }),
      });
      if (reason == null) return;
      try {
        toast("Reverso " + decision + ".");
        viewPeriods();
      } catch (err) { toast(err.message || "No se pudo decidir el reverso.", true); }
    };
    $$("[data-reversal-ok]").forEach((b) => b.addEventListener("click", () => decide(b.dataset.reversalOk, "aprobado")));
    $$("[data-reversal-no]").forEach((b) => b.addEventListener("click", () => decide(b.dataset.reversalNo, "rechazado")));
  } catch (err) { el.innerHTML = `<p class="form-error">${esc(err.message || "No se pudieron cargar los reversos.")}</p>`; }
}

async function showPeriodReport(id) {
  const el = $("#periodo-detalle");
  if (!el) return;
  el.innerHTML = `<p class="muted">Cargando revisión de cierre y saldos…</p>`;
  try {
    const r = await api("/api/accounting-periods/" + encodeURIComponent(id));
    const p = r.period || {};
    const balances = asList(r.balances);
    const checklist = asList(r.checklist);
    el.innerHTML = `
      <h3>${esc(p.label || periodo(p))} ${badge(p.status)}</h3>
      <p>${esc(r.explanation || "")}</p>
      ${r.next_period ? `<p class="muted">Siguiente periodo: <strong>${esc(r.next_period.label || periodo(r.next_period))}</strong> (${esc(r.next_period.status)}), con saldos iniciales arrastrados.</p>` : ""}
      <h4>Revisión antes de cerrar</h4><p class="muted small">Bloqueo = no se puede cerrar hasta resolverlo. Advertencia = se puede cerrar con motivo escrito y queda registrado. Correcto = sin problema.</p>
      <ul>${checklist.map((c) => `<li><strong>${c.severity === "bloqueo" ? "Bloqueo" : c.severity === "advertencia" ? "Advertencia" : "Correcto"}:</strong> ${esc(c.message)} <span class="muted">${esc(c.action || "")}</span></li>`).join("")}</ul>
      <h4>Saldos: inicial + movimientos normales + ajustes = final</h4>
      ${balances.length ? `<div class="table-wrap"><table>
        <thead><tr><th scope="col">Cuenta</th><th scope="col" class="num">Saldo inicial</th><th scope="col" class="num">Movimientos normales</th><th scope="col" class="num">Ajustes extemporáneos/reversos</th><th scope="col" class="num">Saldo final</th></tr></thead>
        <tbody>${balances.map((b) => `<tr>
          <td data-label="Cuenta">${esc(b.account_label || b.account_key)}${b.note ? `<br><span class="muted small">${esc(b.note)}</span>` : ""}</td>
          <td data-label="Saldo inicial" class="num">${money(b.opening_cents)}</td>
          <td data-label="Movimientos normales" class="num">${money(b.movements_cents)}</td>
          <td data-label="Ajustes" class="num">${money(b.adjustments_cents)}</td>
          <td data-label="Saldo final" class="num"><strong>${money(b.closing_cents)}</strong></td>
        </tr>`).join("")}</tbody></table></div>` : `<p class="muted">Sin saldos todavía.</p>`}
      ${canCloseExport() && p.status !== "cerrado" ? `<div class="actions">
        <button class="btn btn--ghost" type="button" id="btn-period-review" title="Marca el mes como en revisión de cierre, antes de cerrarlo">Poner en revisión de cierre</button>
        <button class="btn btn--primary" type="button" id="btn-period-close" ${asList(r.blockers).length ? "disabled" : ""}>Cerrar mes y abrir el siguiente</button>
        ${asList(r.blockers).length ? `<span class="muted">Hay bloqueos: resuélvelos antes de cerrar.</span>` : ""}
      </div>` : ""}
      ${canCloseExport() && p.status === "cerrado" ? `<div class="actions">
        <button class="btn btn--ghost" type="button" id="btn-period-reopen">Reabrir excepcionalmente (con motivo)</button>
      </div>` : ""}`;
    const review = $("#btn-period-review");
    if (review) review.addEventListener("click", async () => {
      try { await api("/api/accounting-periods/" + encodeURIComponent(id) + "/review", { method: "POST", body: {} }); toast("Periodo en revisión de cierre."); viewPeriods(); }
      catch (err) { toast(err.message || "No se pudo poner en revisión.", true); }
    });
    const close = $("#btn-period-close");
    if (close) close.addEventListener("click", async () => {
      const warnings = asList(r.warnings);
      let reason = "";
      if (warnings.length) {
        reason = await motivoDialog({
          titulo: "Cerrar mes con advertencias",
          texto: "El periodo tiene advertencias:\n- " + warnings.join("\n- ") + "\n\nEscribe el motivo para cerrar así (las partidas en tránsito se arrastran explicadas).",
          okLabel: "Cerrar mes así",
        });
        if (reason == null) return;
      }
      try {
        const out = await api("/api/accounting-periods/" + encodeURIComponent(id) + "/close", { method: "POST", body: { reason, override: warnings.length > 0 } });
        toast("Mes cerrado. Siguiente periodo abierto con saldos arrastrados" + (out.next_period ? ": " + (out.next_period.label || "") : "") + ".");
        viewPeriods();
      } catch (err) { toast(err.message || "No se pudo cerrar el mes.", true); }
    });
    const reopen = $("#btn-period-reopen");
    if (reopen) reopen.addEventListener("click", async () => {
      const reason = await motivoDialog({
        titulo: "Reabrir mes cerrado",
        texto: "Reabrir un mes cerrado es excepcional. Lo normal es un ajuste/reverso en el mes abierto.",
        okLabel: "Reabrir mes",
      });
      if (reason == null) return;
      try { await api("/api/accounting-periods/" + encodeURIComponent(id) + "/reopen", { method: "POST", body: { reason } }); toast("Periodo reabierto en revisión."); viewPeriods(); }
      catch (err) { toast(err.message || "No se pudo reabrir.", true); }
    });
  } catch (err) { el.innerHTML = `<p class="form-error">${esc(err.message || "No se pudo cargar el periodo.")}</p>`; }
}
