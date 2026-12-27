package reconciliation

import (
	"context"
	"fmt"
	"strings"
	"time"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

// Operación sin fricción (frente 2): onboarding guiado con estado real,
// límites claros, cola priorizada, preparación del contador y lote seguro.
// Nada de esto delega la decisión: solo el administrador decide, nadie
// aprueba lo suyo y el contador prepara/revisa pero no decide.

const MaxBatchApprovals = 20

type operationRepo interface {
	OperationSnapshot(ctx context.Context, tenantID string) (*rec.OperationSnapshot, error)
}

type OperationService struct {
	Repo  rec.Repository
	Audit AuditFunc
	Now   func() time.Time
}

func (s OperationService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s OperationService) snapshot(ctx context.Context, a Actor) (*rec.OperationSnapshot, error) {
	if strings.TrimSpace(a.TenantID) == "" {
		return nil, shared.Forbidden("tu sesión no trae empresa; inicia sesión de nuevo")
	}
	repo, ok := s.Repo.(operationRepo)
	if !ok || repo == nil {
		return nil, shared.Validation("el resumen de operación no está disponible en este servidor")
	}
	return repo.OperationSnapshot(ctx, a.TenantID)
}

type OnboardingStep struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Status     string `json:"status"` // listo | pendiente | atencion
	Done       bool   `json:"done"`
	Detail     string `json:"detail"`
	NextAction string `json:"next_action"`
	View       string `json:"view"`
	OwnerRole  string `json:"owner_role"`
}

type OperationChecklist struct {
	CompanyName string           `json:"company_name"`
	Role        string           `json:"role"`
	CanDecide   bool             `json:"can_decide"`
	ProgressPct int              `json:"progress_pct"`
	NextStepID  string           `json:"next_step_id,omitempty"`
	Steps       []OnboardingStep `json:"steps"`
	Limits      []string         `json:"limits"`
	RoleNote    string           `json:"role_note"`
}

// OperationLimits son los límites del producto en lenguaje claro, los
// mismos en UI y docs: prometer de más rompe la confianza.
func OperationLimits() []string {
	return []string{
		"No es sistema contable ni ERP: concilia gastos y entrega información limpia a contabilidad; no genera pólizas oficiales, balanza ni declaraciones.",
		"La IA/OCR propone la lectura y el backend valida: si no cuadra, queda en Requiere revisión con motivo y el original al lado. Nunca se aprueba en silencio.",
		"El documento original se guarda intacto; corregir datos no lo altera y cada decisión queda en auditoría con motivo.",
		"Solo el administrador decide aprobaciones y firma la revisión de muestra. El contador prepara, concilia, cierra y exporta, pero no decide; nadie aprueba lo suyo.",
		"Un gasto sin fondos no se aprueba hasta resolver el origen del dinero; el lote seguro no salta esa regla.",
		"Lote seguro: máximo 20 gastos por aprobar, sin condiciones especiales y con un motivo común; cada gasto se revalida individualmente. Los extemporáneos, casos sin fondos, solicitudes de no duplicado y reversos requieren una decisión individual.",
		"Los recordatorios de esta pantalla son en la app al entrar; no se envía correo ni WhatsApp automático.",
		"Sin certificación SAT/NOM ni promesa de cero errores: lo que no cuadra se ve, no se esconde.",
	}
}

func roleNote(role string) string {
	switch role {
	case "admin":
		return "Eres el administrador: decides aprobaciones con motivo. Para no aprobar lo tuyo, conviene un segundo administrador activo."
	case "contador":
		return "Como contador preparas la cola: corriges revisión, concilias, cierras y exportas. La decisión de aprobación es solo del administrador."
	case "digitalizador":
		return "Como digitalizador capturas comprobantes con su original. Si algo queda pendiente de aprobación, lo decide el administrador."
	case "aprobador":
		return "Tu rol solicita y consulta; por regla de la empresa la decisión final es solo del administrador."
	default:
		return "Tu rol es de consulta: ves el estado real, sin capturar ni decidir."
	}
}

// Checklist arma el onboarding desde el estado real (conteos del tenant),
// no desde una casilla que alguien marcó a mano.
func (s OperationService) Checklist(ctx context.Context, a Actor) (*OperationChecklist, error) {
	snap, err := s.snapshot(ctx, a)
	if err != nil {
		return nil, err
	}
	step := func(id, title, status, detail, next, view, owner string) OnboardingStep {
		return OnboardingStep{ID: id, Title: title, Status: status, Done: status == "listo",
			Detail: detail, NextAction: next, View: view, OwnerRole: owner}
	}
	steps := []OnboardingStep{}

	empresaStatus, empresaNext := "listo", "Revisa nombre, RFC y límite de aprobación cuando cambie la política."
	if strings.TrimSpace(snap.TenantName) == "" || strings.TrimSpace(snap.TenantRFC) == "" {
		empresaStatus, empresaNext = "pendiente", "Completa nombre y RFC de la empresa."
	}
	limitTxt := "todo gasto exige aprobación"
	if snap.ApprovalLimitCents > 0 {
		limitTxt = "exige aprobación arriba de " + shared.Cents(snap.ApprovalLimitCents).String()
	}
	steps = append(steps, step("empresa", "Empresa y límite de aprobación", empresaStatus,
		fmt.Sprintf("%s · RFC %s · %s.", snap.TenantName, snap.TenantRFC, limitTxt), empresaNext, "perfil", "admin"))

	equipoStatus, equipoNext := "listo", "Mantén roles al día; desactiva sin borrar historial."
	equipoDetail := fmt.Sprintf("%d usuario(s) activo(s): %d administrador(es), %d contador(es), %d digitalizador(es).",
		snap.ActiveUsers, snap.ActiveAdmins, snap.ActiveContadores, snap.ActiveDigitalizadores)
	if snap.ActiveAdmins < 2 {
		equipoStatus = "atencion"
		equipoNext = "Crea un segundo administrador: si el único administrador captura un gasto, nadie puede aprobarlo sin romper la regla."
	} else if snap.ActiveContadores == 0 && snap.ActiveDigitalizadores == 0 {
		equipoStatus = "pendiente"
		equipoNext = "Agrega contador o digitalizador para que el administrador no capture y decida todo."
	}
	steps = append(steps, step("equipo", "Equipo y roles", equipoStatus, equipoDetail, equipoNext, "usuarios", "admin"))

	fuentesStatus, fuentesNext := "listo", "Revisa saldos en el Tablero banco y caja."
	if snap.ActiveFunding == 0 {
		fuentesStatus, fuentesNext = "pendiente", "Crea la primera fuente: banco, caja chica, tarjeta, efectivo o anticipo."
	}
	steps = append(steps, step("fuentes", "Fuentes de fondos", fuentesStatus,
		fmt.Sprintf("%d fuente(s) activa(s) (%d banco, %d caja chica). Todo gasto necesita origen del dinero.",
			snap.ActiveFunding, snap.BankFunding, snap.CashFunding), fuentesNext, "fuentes", "admin"))

	catStatus, catNext := "listo", "Mantén cuentas, categorías, centros y proveedores al día; reimportar actualiza sin duplicar."
	if snap.CatalogItems == 0 {
		catStatus, catNext = "pendiente", "Importa los catálogos de tu empresa (cuentas, categorías, centros, proveedores) y la lista 69-B oficial que descargaste; sin lista ningún emisor se marca limpio."
	} else if snap.EFOSEntries == 0 {
		catStatus, catNext = "atencion", "Importa la lista 69-B oficial que descargaste: sin ella ningún emisor se marca limpio."
	}
	steps = append(steps, step("catalogos", "Catálogos y lista 69-B", catStatus,
		fmt.Sprintf("%d registro(s) de catálogo activo(s); lista 69-B con %d RFC importado(s).", snap.CatalogItems, snap.EFOSEntries), catNext, "catalogos", "admin"))

	loteStatus, loteNext := "listo", "Trabaja en el lote abierto del periodo."
	if snap.OpenBatches == 0 {
		loteStatus, loteNext = "pendiente", "Crea el lote del periodo para la fuente que vas a conciliar."
	}
	steps = append(steps, step("lote", "Lote del periodo", loteStatus,
		fmt.Sprintf("%d lote(s) abierto(s) de %d en total.", snap.OpenBatches, snap.TotalBatches), loteNext, "lotes", "contador"))

	docStatus, docNext := "listo", "Sigue subiendo comprobantes al lote; el original queda intacto."
	docDetail := fmt.Sprintf("%d comprobante(s), %d en Requiere revisión, %d duplicado(s) fuera de totales.",
		snap.Documents, snap.DocumentsReview, snap.DocumentsDuplicate)
	if snap.Documents == 0 {
		docStatus, docNext = "pendiente", "Sube los primeros CFDI/tickets o captura uno manual con su original."
	} else if snap.DocumentsReview > 0 {
		docStatus, docNext = "atencion", "Corrige primero Requiere revisión contra el original; eso prepara la aprobación."
	}
	steps = append(steps, step("comprobantes", "Comprobantes", docStatus, docDetail, docNext, "comprobantes", "digitalizador"))

	movStatus, movNext := "listo", "Compara el estado de cuenta original contra lo importado."
	if snap.Transactions == 0 {
		movStatus, movNext = "pendiente", "Importa el estado de cuenta del lote (PDF/CSV) o captura movimientos."
	}
	steps = append(steps, step("movimientos", "Movimientos bancarios", movStatus,
		fmt.Sprintf("%d movimiento(s) de %d estado(s) de cuenta en custodia; %d sin conciliar.",
			snap.Transactions, snap.BankStatements, snap.TransactionsUnmatched), movNext, "movimientos", "contador"))

	concStatus, concNext := "listo", "Deja la diferencia explicada antes de cerrar."
	if snap.Matches == 0 {
		concStatus, concNext = "pendiente", "Concilia comprobantes contra cargos; sin doble descuento bancario."
	} else if snap.TransactionsUnmatched > 0 {
		concStatus, concNext = "atencion", "Quedan cargos sin comprobante: concilia o explica la diferencia."
	}
	steps = append(steps, step("conciliacion", "Conciliación", concStatus,
		fmt.Sprintf("%d conciliación(es) hecha(s).", snap.Matches), concNext, "conciliacion", "contador"))

	apStatus, apNext := "listo", "Sin cola: el administrador no tiene decisiones esperando."
	if snap.PendingApprovals > 0 {
		apStatus = "atencion"
		if a.Role == "admin" {
			apNext = "Decide en Aprobaciones pendientes, en orden de prioridad, con motivo."
		} else {
			apNext = "Prepara la cola (datos, fondos, conciliación) y avisa al administrador: solo él decide."
		}
	}
	steps = append(steps, step("aprobaciones", "Aprobaciones pendientes", apStatus,
		fmt.Sprintf("%d decisión(es) esperando al administrador por %s.", snap.PendingApprovals, shared.Cents(snap.PendingTotalCents)),
		apNext, "aprobaciones", "admin"))

	cierreStatus, cierreNext := "pendiente", "Cuando el mes cuadre, cierra el periodo y exporta la entrega a contabilidad."
	if snap.ClosedPeriods > 0 {
		cierreStatus, cierreNext = "listo", "Periodo cerrado inmutable: errores se corrigen con reverso trazable."
	}
	steps = append(steps, step("cierre", "Cierre y entrega a contabilidad", cierreStatus,
		fmt.Sprintf("%d periodo(s) abierto(s), %d cerrado(s).", snap.OpenPeriods, snap.ClosedPeriods),
		cierreNext, "cierres", "contador"))

	done, nextID := 0, ""
	for _, st := range steps {
		if st.Done {
			done++
		} else if nextID == "" {
			nextID = st.ID
		}
	}
	pct := 0
	if len(steps) > 0 {
		pct = done * 100 / len(steps)
	}
	return &OperationChecklist{
		CompanyName: snap.TenantName, Role: a.Role, CanDecide: a.Role == "admin",
		ProgressPct: pct, NextStepID: nextID, Steps: steps,
		Limits: OperationLimits(), RoleNote: roleNote(a.Role),
	}, nil
}

type OperationReminder struct {
	Level string `json:"level"` // alta | media | baja
	Text  string `json:"text"`
	View  string `json:"view"`
}

type OperationSummary struct {
	Role               string              `json:"role"`
	CanDecide          bool                `json:"can_decide"`
	PendingApprovals   int                 `json:"pending_approvals"`
	PendingTotalCents  int64               `json:"pending_total_cents"`
	ByCategory         map[string]int      `json:"by_category"`
	PendingOver3Days   int                 `json:"pending_over_3_days"`
	PendingOver7Days   int                 `json:"pending_over_7_days"`
	OldestPendingDays  int                 `json:"oldest_pending_days"`
	DocumentsReview    int                 `json:"documents_review"`
	DocumentsDuplicate int                 `json:"documents_duplicate"`
	UnmatchedTxns      int                 `json:"unmatched_transactions"`
	Reminders          []OperationReminder `json:"reminders"`
	Preparation        []string            `json:"preparation"`
	DelegationNote     string              `json:"delegation_note"`
}

// Summary es el resumen/recordatorio en app para administrador y contador.
// El contador lo ve para preparar; can_decide=false y la bandeja/decisión
// le siguen respondiendo 403. Delegar preparación sí, delegar decisión no.
func (s OperationService) Summary(ctx context.Context, a Actor) (*OperationSummary, error) {
	if a.Role != "admin" && a.Role != "contador" {
		return nil, shared.Forbidden("el resumen de operación es para administrador y contador; tu rol consulta su checklist en el Panel")
	}
	snap, err := s.snapshot(ctx, a)
	if err != nil {
		return nil, err
	}
	oldestDays := 0
	if snap.OldestPendingAt != nil && s.now().After(*snap.OldestPendingAt) {
		oldestDays = int(s.now().Sub(*snap.OldestPendingAt).Hours() / 24)
	}
	reminders := []OperationReminder{}
	if snap.PendingSinFondos > 0 {
		reminders = append(reminders, OperationReminder{"alta",
			fmt.Sprintf("%d gasto(s) sin fondos: no se aprueban hasta reponer, autorizar o cambiar el origen.", snap.PendingSinFondos), "aprobaciones"})
	}
	if snap.PendingOver7Days > 0 {
		reminders = append(reminders, OperationReminder{"alta",
			fmt.Sprintf("%d aprobación(es) llevan 7 días o más esperando al administrador.", snap.PendingOver7Days), "aprobaciones"})
	} else if snap.PendingOver3Days > 0 {
		reminders = append(reminders, OperationReminder{"media",
			fmt.Sprintf("%d aprobación(es) llevan 3 días o más esperando al administrador.", snap.PendingOver3Days), "aprobaciones"})
	}
	if snap.DocumentsReview > 0 {
		reminders = append(reminders, OperationReminder{"media",
			fmt.Sprintf("%d comprobante(s) en Requiere revisión: corrígelos contra el original antes de pedir decisión.", snap.DocumentsReview), "comprobantes"})
	}
	if snap.TransactionsUnmatched > 0 {
		reminders = append(reminders, OperationReminder{"media",
			fmt.Sprintf("%d cargo(s) sin comprobante por conciliar o explicar.", snap.TransactionsUnmatched), "conciliacion"})
	}
	if len(reminders) == 0 {
		reminders = append(reminders, OperationReminder{"baja", "Sin bloqueos de operación: cola de aprobaciones y revisión en cero.", "panel"})
	}
	prep := []string{}
	if snap.DocumentsReview > 0 {
		prep = append(prep, "Contador/digitalizador: dejar Requiere revisión en cero contra el original.")
	}
	if snap.DocumentsDuplicate > 0 {
		prep = append(prep, "Contador: revisar duplicados y solicitar «no es duplicado» solo con motivo y evidencia.")
	}
	if snap.TransactionsUnmatched > 0 {
		prep = append(prep, "Contador: conciliar cargos o dejar la diferencia explicada.")
	}
	if snap.PendingApprovals > 0 {
		prep = append(prep, "Contador: verificar fondos y datos de la cola para que el administrador decida sin retrabajo.")
	}
	if len(prep) == 0 {
		prep = append(prep, "Nada por preparar: sigue el checklist del Panel.")
	}
	return &OperationSummary{
		Role: a.Role, CanDecide: a.Role == "admin",
		PendingApprovals: snap.PendingApprovals, PendingTotalCents: snap.PendingTotalCents,
		ByCategory: map[string]int{
			rec.ApprovalCategoryExtemporaneo: snap.PendingExtemporaneo,
			rec.ApprovalCategorySinFondos:    snap.PendingSinFondos,
			rec.ApprovalCategoryGasto:        snap.PendingGasto,
			rec.ApprovalCategoryNoDuplicado:  snap.PendingNoDuplicado,
			rec.ApprovalCategoryReverso:      snap.PendingReverso,
		},
		PendingOver3Days: snap.PendingOver3Days, PendingOver7Days: snap.PendingOver7Days,
		OldestPendingDays: oldestDays, DocumentsReview: snap.DocumentsReview,
		DocumentsDuplicate: snap.DocumentsDuplicate, UnmatchedTxns: snap.TransactionsUnmatched,
		Reminders: reminders, Preparation: prep,
		DelegationNote: "Se delega la preparación (contador/digitalizador), nunca la decisión: solo el administrador aprueba o rechaza, con motivo y auditoría, y nadie aprueba lo suyo.",
	}, nil
}

type BatchApprovalItem struct {
	DocumentID         string `json:"document_id"`
	ExpectedTotalCents *int64 `json:"expected_total_cents"`
}

type BatchApprovalResult struct {
	DocumentID string `json:"document_id"`
	Status     string `json:"status"` // aprobado | bloqueado | error
	Detail     string `json:"detail"`
}

// BatchDecider ejecuta la decisión individual existente (guardas, fondos,
// periodo, auditoría). El lote no crea un atajo: llama lo mismo por fila.
type BatchDecider func(ctx context.Context, a Actor, documentID, reason string, expectedTotalCents *int64) error

// BatchApprove aprueba en lote seguro, fail-closed: valida TODO antes de
// decidir nada; si una fila no es elegible, no se aprueba ninguna y se
// devuelve el motivo por fila. Si una decisión falla a mitad (carrera),
// se detiene y reporta qué sí quedó aprobado: nunca éxito silencioso.
func (s OperationService) BatchApprove(ctx context.Context, a Actor, items []BatchApprovalItem, reason string, decide BatchDecider) ([]BatchApprovalResult, error) {
	if err := requireAdminDecision(a, "aprobar gastos en lote"); err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if len([]rune(reason)) < 10 || len([]rune(reason)) > 500 {
		return nil, shared.Validation("escribe el motivo común del lote (10 a 500 caracteres): qué revisaste; queda en auditoría en cada gasto")
	}
	if len(items) == 0 || len(items) > MaxBatchApprovals {
		return nil, shared.Validation(fmt.Sprintf("el lote seguro admite de 1 a %d gastos por vez", MaxBatchApprovals))
	}
	if decide == nil {
		return nil, shared.Validation("la decisión en lote no está disponible en este servidor")
	}
	seen := map[string]bool{}
	for _, it := range items {
		id := strings.TrimSpace(it.DocumentID)
		if id == "" || seen[id] {
			return nil, shared.Validation("el lote trae un comprobante vacío o repetido; recarga la bandeja y selecciona de nuevo")
		}
		seen[id] = true
	}
	// Foto actual de la bandeja (paginada en backend) para elegibilidad.
	pending := map[string]rec.PendingApproval{}
	inbox := ApprovalInboxService{Repo: s.Repo}
	for page := 1; page <= 20; page++ {
		rows, total, err := inbox.List(ctx, a, "", shared.PageRequest{Page: page, PageSize: 100, Sort: "fecha", Dir: "asc"})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			pending[row.DocumentID] = row
		}
		if int64(page*100) >= total || len(rows) == 0 {
			break
		}
	}
	results := make([]BatchApprovalResult, 0, len(items))
	blocked := 0
	for _, it := range items {
		row, ok := pending[it.DocumentID]
		detail := ""
		switch {
		case !ok:
			detail = "ya no está en la bandeja pendiente de tu empresa; recarga antes de decidir"
		case rec.BatchApprovalBlockReason(row) != "":
			detail = rec.BatchApprovalBlockReason(row)
		case it.ExpectedTotalCents == nil:
			detail = "falta el total que viste al seleccionar; recarga la bandeja"
		case *it.ExpectedTotalCents != row.TotalCents:
			detail = "el total cambió mientras seleccionabas; recarga y revisa los datos nuevos"
		}
		if detail != "" {
			blocked++
			results = append(results, BatchApprovalResult{it.DocumentID, "bloqueado", detail})
		} else {
			results = append(results, BatchApprovalResult{it.DocumentID, "elegible", "listo para aprobar en lote"})
		}
	}
	if blocked > 0 {
		return results, shared.Validation(fmt.Sprintf("lote no aplicado: %d de %d gasto(s) no son elegibles para lote seguro; no se aprobó ninguno. Resuélvelos individualmente o quítalos del lote", blocked, len(items)))
	}
	for i, it := range items {
		if err := decide(ctx, a, it.DocumentID, reason, it.ExpectedTotalCents); err != nil {
			results[i].Status = "error"
			results[i].Detail = err.Error()
			for j := i + 1; j < len(results); j++ {
				results[j].Status = "bloqueado"
				results[j].Detail = "no se intentó: el lote se detuvo en un error para no decidir a ciegas"
			}
			return results, shared.Conflict(fmt.Sprintf("el lote se detuvo: %d gasto(s) ya quedaron aprobados y el resto no se decidió; recarga la bandeja y revisa el motivo", i))
		}
		results[i].Status = "aprobado"
		results[i].Detail = "aprobado con motivo y auditoría, revalidado individualmente"
	}
	if s.Audit != nil {
		s.Audit(ctx, a.TenantID, a.ID, a.Name, "aprobacion_lote_seguro",
			fmt.Sprintf("%s aprobó en lote seguro %d gasto(s) por aprobar. Motivo común: %s", a.Name, len(items), reason))
	}
	return results, nil
}
