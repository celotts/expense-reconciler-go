package reconciliation

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"time"

	"expense-reconciler-go/internal/domain/audit"
	domauth "expense-reconciler-go/internal/domain/auth"
	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
	"expense-reconciler-go/internal/domain/tenant"
)

// Paquete de salida del piloto: todo lo de la empresa (o de un lote) en un
// ZIP que el cliente se puede llevar sin pedir permiso ni depender de este
// sistema: originales intactos verificados por SHA-256, datos en CSV/XLSX,
// manifiesto con excluidos y motivo, diagnóstico sin secretos y checklist.
// No es respaldo de base de datos ni contabilidad/ERP: es la entrega limpia
// y la salida fácil. El respaldo sigue siendo `make backup`.

type PilotLimits struct {
	MaxDocuments     int
	MaxOriginalFiles int
	MaxOriginalBytes int64
	MaxFileBytes     int64
	MaxAuditRows     int
}

func DefaultPilotLimits() PilotLimits {
	return PilotLimits{
		MaxDocuments:     10000,
		MaxOriginalFiles: 5000,
		MaxOriginalBytes: 200 << 20, // 200 MB de originales por paquete
		MaxFileBytes:     32 << 20,
		MaxAuditRows:     5000,
	}
}

type pilotOriginalReader interface {
	Read(ctx context.Context, path string) ([]byte, error)
}
type pilotAuditLister interface {
	ListForExport(ctx context.Context, tenantID string, limit int) ([]audit.Log, error)
}
type pilotStatementLister interface {
	ListBankStatementsForExport(ctx context.Context, tenantID, batchID string) ([]rec.BankStatement, error)
}
type pilotCatalogLister interface {
	ListCatalogItems(ctx context.Context, tenantID, kind string, onlyActive bool) ([]rec.CatalogItem, error)
}

// PilotConfigSummary: solo interruptores sí/no para soporte. Nunca URLs,
// rutas, contraseñas, tokens ni valores de .env.
type PilotConfigSummary struct {
	Ambiente             string `json:"ambiente"` // local|test|produccion
	DemoActiva           bool   `json:"demo_activa"`
	SATActivo            bool   `json:"sat_activo"`
	HTTPSForzado         bool   `json:"https_forzado"`
	LecturaIAConfigurada bool   `json:"lectura_ia_configurada"`
	RespaldoExternoConf  bool   `json:"respaldo_externo_configurado"`
	RegistroPublico      bool   `json:"registro_publico"`
	MFARequeridoAlgunRol bool   `json:"mfa_requerido_algun_rol"`
}

type PilotPackageService struct {
	Repo    rec.Repository
	Storage pilotOriginalReader
	Audit   pilotAuditLister
	Users   interface {
		ListUsers(ctx context.Context, tenantID string) ([]domauth.User, error)
	}
	Tenants interface {
		GetByID(ctx context.Context, id string) (*tenant.Tenant, error)
	}
	Config PilotConfigSummary
	Limits PilotLimits
	Now    func() time.Time
}

func (s PilotPackageService) limits() PilotLimits {
	l := s.Limits
	d := DefaultPilotLimits()
	if l.MaxDocuments <= 0 {
		l.MaxDocuments = d.MaxDocuments
	}
	if l.MaxOriginalFiles <= 0 {
		l.MaxOriginalFiles = d.MaxOriginalFiles
	}
	if l.MaxOriginalBytes <= 0 {
		l.MaxOriginalBytes = d.MaxOriginalBytes
	}
	if l.MaxFileBytes <= 0 {
		l.MaxFileBytes = d.MaxFileBytes
	}
	if l.MaxAuditRows <= 0 {
		l.MaxAuditRows = d.MaxAuditRows
	}
	return l
}

func (s PilotPackageService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type PilotExcluded struct {
	Tipo   string `json:"tipo"` // comprobante|original_comprobante|estado_cuenta|auditoria
	ID     string `json:"id,omitempty"`
	Nombre string `json:"nombre,omitempty"`
	Folio  string `json:"folio,omitempty"`
	UUID   string `json:"uuid,omitempty"`
	Total  string `json:"total,omitempty"`
	Motivo string `json:"motivo"`
}

type PilotFileEntry struct {
	Ruta   string `json:"ruta"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type PilotSummary struct {
	Alcance         string   `json:"alcance"` // empresa_completa|lote
	LoteFolio       string   `json:"lote_folio,omitempty"`
	Documentos      int      `json:"documentos"`
	QueCuentan      int      `json:"que_cuentan"`
	Excluidos       int      `json:"excluidos"`
	Originales      int      `json:"originales_incluidos"`
	OriginalesBytes int64    `json:"originales_bytes"`
	EstadosCuenta   int      `json:"estados_cuenta_incluidos"`
	Movimientos     int      `json:"movimientos"`
	Conciliaciones  int      `json:"conciliaciones"`
	ArchivosEnZip   int      `json:"archivos_en_zip"`
	Incompleto      bool     `json:"incompleto"`
	Avisos          []string `json:"avisos,omitempty"`
}

type pilotData struct {
	tenant     *tenant.Tenant
	batch      *rec.Batch
	batches    []rec.Batch
	funding    []rec.FundingSource
	docs       []rec.Document
	txns       []rec.BankTransaction
	matches    []rec.Match
	statements []rec.BankStatement
	users      []domauth.User
	auditRows  []audit.Log
	auditTrunc bool
	complete   bool
}

func (s PilotPackageService) load(ctx context.Context, tenantID, batchID string) (*pilotData, error) {
	d := &pilotData{complete: true}
	exp := ExportService{Repo: s.Repo}
	if s.Tenants != nil {
		t, err := s.Tenants.GetByID(ctx, tenantID)
		if err != nil {
			return nil, err
		}
		d.tenant = t
	}
	batches, err := s.Repo.ListBatches(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, b := range batches {
		if b.TenantID != tenantID {
			continue // defensa: jamás otra empresa en el paquete
		}
		if batchID != "" && b.ID != batchID {
			continue
		}
		d.batches = append(d.batches, b)
		if batchID != "" {
			bb := b
			d.batch = &bb
		}
	}
	if batchID != "" && d.batch == nil {
		return nil, shared.NotFound("no se encontró el lote en tu empresa")
	}
	funding, err := s.Repo.ListFunding(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	for _, f := range funding {
		if f.TenantID == tenantID {
			d.funding = append(d.funding, f) // defensa: jamás otra empresa
		}
	}
	docs, complete, err := exp.documentsForExport(ctx, tenantID, batchID)
	if err != nil {
		return nil, err
	}
	d.complete = d.complete && complete
	for _, doc := range docs {
		if doc.TenantID == tenantID {
			d.docs = append(d.docs, doc)
		}
	}
	txns, complete, err := exp.transactionsForExport(ctx, tenantID, batchID, "")
	if err != nil {
		return nil, err
	}
	d.complete = d.complete && complete
	for _, t := range txns {
		if t.TenantID == tenantID {
			d.txns = append(d.txns, t)
		}
	}
	matches, complete, err := exp.matchesForExport(ctx, tenantID, batchID)
	if err != nil {
		return nil, err
	}
	d.complete = d.complete && complete
	for _, m := range matches {
		if m.TenantID == tenantID {
			d.matches = append(d.matches, m)
		}
	}
	// Estados de cuenta originales por lote, sin tope de pantalla.
	if lister, ok := s.Repo.(pilotStatementLister); ok {
		for _, b := range d.batches {
			sts, err := lister.ListBankStatementsForExport(ctx, tenantID, b.ID)
			if err != nil {
				return nil, err
			}
			for _, st := range sts {
				if st.TenantID == tenantID {
					d.statements = append(d.statements, st)
				}
			}
		}
	} else {
		d.complete = false
	}
	if s.Users != nil {
		if d.users, err = s.Users.ListUsers(ctx, tenantID); err != nil {
			return nil, err
		}
		kept := d.users[:0]
		for _, u := range d.users {
			if u.TenantID == tenantID {
				kept = append(kept, u)
			}
		}
		d.users = kept
	}
	if s.Audit != nil {
		lim := s.limits().MaxAuditRows
		rows, err := s.Audit.ListForExport(ctx, tenantID, lim)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if r.TenantID == tenantID {
				d.auditRows = append(d.auditRows, r)
			}
		}
		d.auditTrunc = len(rows) >= lim
	}
	return d, nil
}

func pilotSafeName(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		s = "archivo"
	}
	if len(s) > 100 {
		s = s[len(s)-100:]
	}
	return s
}

func pilotSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func centsStr(c int64) string { return shared.Cents(c).String() }

// BuildPackage arma el ZIP completo. Si supera los límites no entrega un
// paquete truncado en silencio: devuelve error claro para exportar por lote.
func (s PilotPackageService) BuildPackage(ctx context.Context, tenantID, batchID string) (string, []byte, PilotSummary, error) {
	var summary PilotSummary
	lim := s.limits()
	d, err := s.load(ctx, tenantID, batchID)
	if err != nil {
		return "", nil, summary, err
	}
	if len(d.docs) > lim.MaxDocuments {
		return "", nil, summary, shared.Validation(fmt.Sprintf("el paquete supera el límite de %d comprobantes (%d); exporta por lote para no truncar en silencio", lim.MaxDocuments, len(d.docs)))
	}
	// Límite de tamaño antes de leer originales a memoria.
	var declaredBytes int64
	declaredFiles := 0
	for _, doc := range d.docs {
		if doc.StoragePath != "" {
			declaredFiles++
			declaredBytes += doc.SizeBytes
		}
	}
	for _, st := range d.statements {
		if st.StoragePath != "" {
			declaredFiles++
			declaredBytes += st.SizeBytes
		}
	}
	if declaredFiles > lim.MaxOriginalFiles || declaredBytes > lim.MaxOriginalBytes {
		return "", nil, summary, shared.Validation(fmt.Sprintf("los originales superan el límite del paquete (%d archivos, %d MB; límite %d archivos y %d MB); exporta por lote", declaredFiles, declaredBytes>>20, lim.MaxOriginalFiles, lim.MaxOriginalBytes>>20))
	}

	files := map[string][]byte{}
	var excluded []PilotExcluded
	var warnings []string
	originalPathByDoc := map[string]string{}

	addOriginal := func(kind, id, fileName, storagePath, wantSHA string, size int64) string {
		if storagePath == "" {
			excluded = append(excluded, PilotExcluded{Tipo: kind, ID: id, Nombre: fileName, Motivo: "sin archivo original en custodia (captura manual o dato demo); sus datos sí van en CSV/XLSX"})
			return ""
		}
		if s.Storage == nil {
			excluded = append(excluded, PilotExcluded{Tipo: kind, ID: id, Nombre: fileName, Motivo: "almacenamiento de originales no disponible en este servidor"})
			return ""
		}
		if size > lim.MaxFileBytes {
			excluded = append(excluded, PilotExcluded{Tipo: kind, ID: id, Nombre: fileName, Motivo: fmt.Sprintf("original supera el límite por archivo de %d MB; pídelo por lote o respaldo", lim.MaxFileBytes>>20)})
			return ""
		}
		data, err := s.Storage.Read(ctx, storagePath)
		if err != nil {
			excluded = append(excluded, PilotExcluded{Tipo: kind, ID: id, Nombre: fileName, Motivo: "el original ya no está en el almacenamiento; no se inventa ni se sustituye"})
			return ""
		}
		if int64(len(data)) > lim.MaxFileBytes {
			excluded = append(excluded, PilotExcluded{Tipo: kind, ID: id, Nombre: fileName, Motivo: "original supera el límite por archivo; no va truncado"})
			return ""
		}
		got := pilotSHA(data)
		if wantSHA != "" && !strings.EqualFold(got, wantSHA) {
			excluded = append(excluded, PilotExcluded{Tipo: kind, ID: id, Nombre: fileName, Motivo: "la huella SHA-256 del archivo guardado no coincide con la custodia; no se entrega como íntegro hasta revisarlo"})
			return ""
		}
		dir := "originales/comprobantes/"
		if kind == "estado_cuenta" {
			dir = "originales/estados-cuenta/"
		}
		path := dir + pilotSafeName(id) + "-" + pilotSafeName(fileName)
		files[path] = data
		summary.Originales++
		summary.OriginalesBytes += int64(len(data))
		if kind == "estado_cuenta" {
			summary.EstadosCuenta++
		}
		return path
	}

	queCuentan := 0
	for _, raw := range d.docs {
		doc := serverDoc(raw)
		if doc.CountsInTotal() {
			queCuentan++
		} else {
			excluded = append(excluded, PilotExcluded{Tipo: "comprobante", ID: doc.ID, Nombre: doc.IssuerName, Folio: doc.Folio, UUID: doc.UUID, Total: centsStr(doc.TotalCents), Motivo: doc.ExclusionReason() + " (sus datos y su original sí van en el paquete; solo no suma en totales)"})
		}
		if p := addOriginal("original_comprobante", doc.ID, doc.FileName, doc.StoragePath, doc.SHA256, doc.SizeBytes); p != "" {
			originalPathByDoc[doc.ID] = p
		}
	}
	for _, st := range d.statements {
		addOriginal("estado_cuenta", st.ID, st.FileName, st.StoragePath, st.SHA256, st.SizeBytes)
	}
	if d.auditTrunc {
		excluded = append(excluded, PilotExcluded{Tipo: "auditoria", Motivo: fmt.Sprintf("auditoría incluida: los %d registros más recientes; hay más historia en el sistema", lim.MaxAuditRows)})
		warnings = append(warnings, "La auditoría del paquete trae los registros más recientes hasta el límite indicado en el manifiesto.")
	}
	if !d.complete {
		warnings = append(warnings, "OJO: una fuente no garantizó lectura completa sin truncar; revisa el manifiesto antes de dar el paquete por completo.")
	}

	exp := ExportService{Repo: s.Repo}
	addRows := func(base string, rows [][]string, xlsx bool) error {
		files["datos/"+base+".csv"] = RenderCSV(rows)
		if xlsx {
			data, err := RenderXLSX(base, rows)
			if err != nil {
				return err
			}
			files["datos/"+base+".xlsx"] = data
		}
		return nil
	}
	// Comprobantes: TODOS, cuenten o no, con motivo y ruta de su original.
	docRows := [][]string{{"ID", "Lote", "Fecha", "Emisor", "RFC emisor", "RFC receptor", "Folio", "UUID", "Tipo CFDI", "Estado", "Aprobación", "Cuenta en totales", "Motivo si no cuenta", "Subtotal", "IVA", "IEPS", "Impuestos totales", "Descuento", "Retención ISR", "Retención IVA", "Total", "Moneda", "IVA acreditable", "IVA por acreditar", "IVA no acreditable", "Forma pago", "Método pago", "Uso CFDI", "Estado CFDI", "Sello CFDI", "Detalle sello", "Lista 69-B", "Detalle 69-B", "Cuenta contable", "Centro de costo", "Categoría", "Responsable", "Archivo original en este ZIP", "SHA-256 original", "Nombre original"}}
	batchFolio := map[string]string{}
	for _, b := range d.batches {
		batchFolio[b.ID] = b.Folio
	}
	for _, raw := range d.docs {
		doc := serverDoc(raw)
		docRows = append(docRows, []string{doc.ID, batchFolio[doc.BatchID], docDate(doc), doc.IssuerName, doc.IssuerRFC, doc.ReceiverRFC, doc.Folio, doc.UUID, doc.CFDIType, doc.Status, doc.ApprovalStatus, yesNo(doc.CountsInTotal()), doc.ExclusionReason(), centsStr(doc.SubtotalCents), centsStr(doc.IVACents), centsStr(doc.IEPSCents), centsStr(doc.TaxCents), centsStr(doc.DiscountCents), centsStr(doc.RetentionISRCents), centsStr(doc.RetentionIVACents), centsStr(doc.TotalCents), doc.Currency, centsStr(doc.CreditableIVACents), centsStr(doc.PendingCreditableIVACents), centsStr(doc.NonCreditableIVACents), doc.PaymentForm, doc.PaymentMethod, doc.CFDIUse, doc.CFDIStatus, doc.CFDISealStatus, doc.CFDISealMessage, doc.EFOSStatus, doc.EFOSMessage, doc.AccountingAccount, doc.CostCenter, doc.Category, doc.ResponsibleName, originalPathByDoc[doc.ID], doc.SHA256, doc.FileName})
	}
	if err := addRows("comprobantes", docRows, true); err != nil {
		return "", nil, summary, err
	}
	txnRows := [][]string{{"ID", "Lote", "Fecha", "Descripción", "Referencia", "Monto", "Saldo", "Estado", "Conciliado", "Estado de cuenta ID", "Renglón en estado"}}
	for _, t := range d.txns {
		saldo := ""
		if t.BalanceCents != nil {
			saldo = centsStr(*t.BalanceCents)
		}
		txnRows = append(txnRows, []string{t.ID, batchFolio[t.BatchID], t.TxnDate, t.Description, t.Reference, centsStr(t.AmountCents), saldo, t.Status, centsStr(t.MatchedCents), t.StatementID, fmt.Sprint(t.StatementSeq)})
	}
	if err := addRows("movimientos", txnRows, true); err != nil {
		return "", nil, summary, err
	}
	for _, spec := range []struct {
		typ, base string
		xlsx      bool
	}{
		{"reconciliation", "conciliacion", true},
		{"accounting", "clasificacion-contable", true},
		{"pending", "pendientes", false},
		{"differences", "diferencias", false},
		{"periodo", "cierre-periodo", false},
		{"manifiesto", "manifiesto-exportacion", false},
	} {
		_, rows, err := exp.Rows(ctx, tenantID, batchID, spec.typ)
		if err != nil {
			return "", nil, summary, err
		}
		if err := addRows(spec.base, rows, spec.xlsx); err != nil {
			return "", nil, summary, err
		}
	}
	// Empresa, usuarios (sin contraseñas ni secretos MFA), fuentes y lotes.
	empRows := [][]string{{"Sección", "Nombre", "RFC / correo", "Rol", "Activo", "MFA activado"}}
	if d.tenant != nil {
		empRows = append(empRows, []string{"Empresa", d.tenant.Name, d.tenant.RFC, "", "", ""})
	}
	for _, u := range d.users {
		empRows = append(empRows, []string{"Usuario", u.Name, u.Email, u.Role, yesNo(u.Active), yesNo(u.MFAEnabled)})
	}
	if err := addRows("empresa-y-usuarios", empRows, false); err != nil {
		return "", nil, summary, err
	}
	fundRows := [][]string{{"Fuente", "Tipo", "Banco", "Últimos 4", "Moneda", "Saldo inicial", "Fondo fijo", "Límite crédito", "Responsable", "Activa"}}
	for _, f := range d.funding {
		fundRows = append(fundRows, []string{f.Name, f.Type, f.Bank, f.Last4, f.Currency, centsStr(f.OpeningBalanceCents), centsStr(f.FixedFundCents), centsStr(f.CreditLimitCents), f.ResponsibleName, yesNo(f.Active)})
	}
	if err := addRows("fuentes-de-fondos", fundRows, false); err != nil {
		return "", nil, summary, err
	}
	// Catálogos de onboarding (cuentas/categorías/centros/proveedores):
	// salen en el paquete para reimportarlos en otro sistema. La lista
	// 69-B importada no se exporta como dato propio: su estado por
	// comprobante ya va en comprobantes.csv.
	if cl, ok := s.Repo.(pilotCatalogLister); ok {
		items, err := cl.ListCatalogItems(ctx, tenantID, "", false)
		if err != nil {
			return "", nil, summary, err
		}
		catRows := [][]string{{"Tipo", "Código", "Nombre", "RFC", "Activo"}}
		for _, it := range items {
			if it.TenantID != tenantID {
				continue // defensa: jamás otra empresa en el paquete
			}
			catRows = append(catRows, []string{it.Kind, it.Code, it.Name, it.RFC, yesNo(it.Active)})
		}
		if err := addRows("catalogos", catRows, false); err != nil {
			return "", nil, summary, err
		}
	}
	batchRows := [][]string{{"Lote", "Periodo", "Estado", "Fuente", "Esperado", "Comprobantes que cuentan", "Banco", "Conciliado", "Diferencia", "Motivo cierre"}}
	for _, b := range d.batches {
		batchRows = append(batchRows, []string{b.Folio, fmt.Sprintf("%04d-%02d", b.PeriodYear, b.PeriodMonth), b.Status, b.FundingSourceName, centsStr(b.ExpectedTotalCents), centsStr(b.DocumentsTotalCents), centsStr(b.BankTotalCents), centsStr(b.MatchedTotalCents), centsStr(b.DifferenceCents), b.CloseReason})
	}
	if err := addRows("lotes", batchRows, false); err != nil {
		return "", nil, summary, err
	}
	auditRows := [][]string{{"Fecha", "Quién", "Acción", "Qué pasó", "Huella del registro"}}
	for _, r := range d.auditRows {
		auditRows = append(auditRows, []string{r.CreatedAt.Format(time.RFC3339), r.ActorName, r.Action, r.Summary, r.EntryHash})
	}
	if err := addRows("auditoria", auditRows, false); err != nil {
		return "", nil, summary, err
	}

	diag := s.diagnosticsFrom(d)
	diagJSON, _ := json.MarshalIndent(diag, "", "  ")
	files["diagnostico.json"] = append(diagJSON, '\n')
	files["diagnostico.txt"] = []byte(diag.Text())
	check := s.checklistFrom(d)
	checkRows := [][]string{{"Punto", "Estado", "Detalle", "Qué hacer"}}
	for _, c := range check {
		checkRows = append(checkRows, []string{c.Titulo, c.Estado, c.Detalle, c.Accion})
	}
	if err := addRows("checklist-piloto", checkRows, false); err != nil {
		return "", nil, summary, err
	}

	summary.Alcance = "empresa_completa"
	if d.batch != nil {
		summary.Alcance = "lote"
		summary.LoteFolio = d.batch.Folio
	}
	summary.Documentos = len(d.docs)
	summary.QueCuentan = queCuentan
	summary.Excluidos = len(excluded)
	summary.Movimientos = len(d.txns)
	summary.Conciliaciones = len(d.matches)
	summary.Avisos = warnings
	summary.Incompleto = len(warnings) > 0 || hasMissingOriginal(excluded)

	files["LEEME-salida.txt"] = []byte(pilotReadme(summary, d))

	// Manifiesto: lista datos+originales (no a sí mismo ni SHA256SUMS,
	// que sí lo cubre a él). Cada excluido va con motivo.
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	entries := make([]PilotFileEntry, 0, len(paths))
	for _, p := range paths {
		entries = append(entries, PilotFileEntry{Ruta: p, Bytes: int64(len(files[p])), SHA256: pilotSHA(files[p])})
	}
	manifest := map[string]any{
		"generado_en": s.now().Format(time.RFC3339),
		"resumen":     summary,
		"limites":     lim,
		"archivos":    entries,
		"excluidos":   excluded,
		"nota":        "manifiesto.json/csv no se listan a sí mismos; SHA256SUMS.txt cubre todo el ZIP excepto a sí mismo. Excluido de totales no significa borrado: sus datos y original van en el paquete salvo que el motivo diga que el original falta o su huella no coincide.",
		"no_es":       "No es contabilidad general, ERP, declaración ni certificación SAT/NOM. Es la entrega limpia de conciliación y la salida de datos del cliente.",
	}
	if d.tenant != nil {
		manifest["empresa"] = d.tenant.Name
		manifest["rfc"] = d.tenant.RFC
	}
	manJSON, _ := json.MarshalIndent(manifest, "", "  ")
	files["manifiesto.json"] = append(manJSON, '\n')
	manRows := [][]string{{"Ruta", "Bytes", "SHA-256"}}
	for _, e := range entries {
		manRows = append(manRows, []string{e.Ruta, fmt.Sprint(e.Bytes), e.SHA256})
	}
	manRows = append(manRows, []string{"EXCLUIDOS", "Motivo", ""})
	for _, e := range excluded {
		manRows = append(manRows, []string{e.Tipo + " " + e.Nombre + " " + e.Folio + " " + e.UUID, e.Motivo, e.Total})
	}
	files["manifiesto.csv"] = RenderCSV(manRows)

	allPaths := make([]string, 0, len(files))
	for p := range files {
		allPaths = append(allPaths, p)
	}
	sort.Strings(allPaths)
	var sums strings.Builder
	for _, p := range allPaths {
		fmt.Fprintf(&sums, "%s  %s\n", pilotSHA(files[p]), p)
	}
	files["SHA256SUMS.txt"] = []byte(sums.String())
	summary.ArchivosEnZip = len(files)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	stamp := s.now()
	for _, p := range append(allPaths, "SHA256SUMS.txt") {
		hdr := &zip.FileHeader{Name: p, Method: zip.Deflate}
		hdr.SetModTime(stamp)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return "", nil, summary, err
		}
		if _, err := w.Write(files[p]); err != nil {
			return "", nil, summary, err
		}
	}
	if err := zw.Close(); err != nil {
		return "", nil, summary, err
	}
	name := "salida-empresa-completa"
	if d.batch != nil {
		name = "salida-lote-" + pilotSafeName(d.batch.Folio)
	}
	return name, buf.Bytes(), summary, nil
}

func hasMissingOriginal(excluded []PilotExcluded) bool {
	for _, e := range excluded {
		if e.Tipo == "original_comprobante" || e.Tipo == "estado_cuenta" {
			if strings.Contains(e.Motivo, "ya no está") || strings.Contains(e.Motivo, "no coincide") || strings.Contains(e.Motivo, "supera el límite") {
				return true
			}
		}
	}
	return false
}

func pilotReadme(s PilotSummary, d *pilotData) string {
	var b strings.Builder
	b.WriteString("PAQUETE DE SALIDA — Expense Reconciler (piloto)\n\n")
	if d.tenant != nil {
		fmt.Fprintf(&b, "Empresa: %s (%s)\n", d.tenant.Name, d.tenant.RFC)
	}
	if s.Alcance == "lote" {
		fmt.Fprintf(&b, "Alcance: lote %s\n", s.LoteFolio)
	} else {
		b.WriteString("Alcance: empresa completa (todos los lotes)\n")
	}
	fmt.Fprintf(&b, "Comprobantes: %d (cuentan en totales: %d) · Movimientos: %d · Conciliaciones: %d · Originales incluidos: %d\n\n", s.Documentos, s.QueCuentan, s.Movimientos, s.Conciliaciones, s.Originales)
	b.WriteString("Qué trae:\n- originales/ : comprobantes y estados de cuenta intactos, verificados por SHA-256 contra la custodia.\n- datos/ : CSV y Excel (comprobantes, movimientos, conciliación, clasificación, pendientes, diferencias, cierre, empresa/usuarios sin contraseñas, fuentes, lotes, auditoría reciente, checklist).\n- manifiesto.json y manifiesto.csv: cada archivo con su huella y cada excluido con su motivo. Excluido de totales (cancelado, duplicado, rechazado, en revisión) no es borrado: va en datos y, si existe, su original también.\n- SHA256SUMS.txt: huellas de todo el ZIP excepto de sí mismo. Verificación en Mac/Linux: descomprime y corre `shasum -a 256 -c SHA256SUMS.txt` dentro de la carpeta.\n- diagnostico.txt/json: estado para soporte, sin contraseñas, tokens, rutas ni valores de configuración secreta.\n\n")
	b.WriteString("Salida fácil: este paquete es tuyo. Con los CSV/Excel y los originales puedes seguir en tu sistema contable o con otro proveedor sin pedirnos los datos. No incluye contraseñas ni secretos, y no es un respaldo restaurable de la base de datos: para eso está el respaldo completo (base + originales) que hace el administrador.\n\n")
	b.WriteString("Límites honestos: no es contabilidad general ni ERP, no genera declaraciones y no certifica ante el SAT. La clasificación y la póliza de entrega las confirma tu contador contra su catálogo.\n")
	if s.Incompleto {
		b.WriteString("\nOJO — paquete con avisos: revisa manifiesto.json (excluidos/avisos) antes de darlo por completo. Nada se truncó en silencio.\n")
		for _, w := range s.Avisos {
			b.WriteString("- ")
			b.WriteString(w)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// ---- Diagnóstico seguro y checklist ----

type PilotDiagnostics struct {
	GeneradoEn     string             `json:"generado_en"`
	Empresa        string             `json:"empresa,omitempty"`
	RFC            string             `json:"rfc,omitempty"`
	Config         PilotConfigSummary `json:"configuracion_sin_secretos"`
	GoVersion      string             `json:"go_version"`
	Conteos        map[string]int     `json:"conteos"`
	UsuariosPorRol map[string]int     `json:"usuarios_activos_por_rol"`
	Nota           string             `json:"nota"`
}

func (s PilotPackageService) diagnosticsFrom(d *pilotData) PilotDiagnostics {
	counts := map[string]int{
		"lotes": len(d.batches), "fuentes": len(d.funding), "comprobantes": len(d.docs),
		"movimientos": len(d.txns), "conciliaciones": len(d.matches), "estados_cuenta": len(d.statements),
		"usuarios": len(d.users), "auditoria_reciente": len(d.auditRows),
	}
	for _, doc := range d.docs {
		switch {
		case doc.CountsInTotal():
			counts["comprobantes_que_cuentan"]++
		case doc.IsCancelled():
			counts["cfdi_cancelados"]++
		case doc.Status == "duplicado":
			counts["duplicados"]++
		case doc.Status == "requiere_revision":
			counts["requiere_revision"]++
		}
		if doc.ApprovalStatus == "pendiente" && doc.RequiresApproval {
			counts["aprobaciones_pendientes"]++
		}
		if doc.StoragePath == "" {
			counts["sin_original"]++
		}
		if doc.MissingComplement {
			counts["ppd_sin_rep"]++
		}
	}
	for _, t := range d.txns {
		if t.Status == "sin_conciliar" {
			counts["movimientos_sin_conciliar"]++
		}
	}
	roles := map[string]int{}
	for _, u := range d.users {
		if u.Active {
			roles[u.Role]++
		}
		if u.MFAEnabled {
			counts["usuarios_con_mfa"]++
		}
	}
	diag := PilotDiagnostics{
		GeneradoEn: s.now().Format(time.RFC3339), Config: s.Config,
		GoVersion: runtime.Version(), Conteos: counts, UsuariosPorRol: roles,
		Nota: "Diagnóstico para soporte: solo conteos e interruptores sí/no. Sin contraseñas, tokens, rutas del servidor, URLs internas ni valores de .env. Compártelo solo con quien te da soporte.",
	}
	if d.tenant != nil {
		diag.Empresa, diag.RFC = d.tenant.Name, d.tenant.RFC
	}
	return diag
}

func (diag PilotDiagnostics) Text() string {
	var b strings.Builder
	b.WriteString("DIAGNÓSTICO SEGURO — Expense Reconciler (piloto)\n")
	fmt.Fprintf(&b, "Generado: %s\nEmpresa: %s (%s)\n", diag.GeneradoEn, diag.Empresa, diag.RFC)
	c := diag.Config
	fmt.Fprintf(&b, "Ambiente: %s · Demo activa: %s · SAT: %s · HTTPS forzado: %s · Lectura IA configurada: %s · Respaldo externo configurado: %s · Registro público: %s · MFA requerido a algún rol: %s\n",
		c.Ambiente, yesNo(c.DemoActiva), yesNo(c.SATActivo), yesNo(c.HTTPSForzado), yesNo(c.LecturaIAConfigurada), yesNo(c.RespaldoExternoConf), yesNo(c.RegistroPublico), yesNo(c.MFARequeridoAlgunRol))
	keys := make([]string, 0, len(diag.Conteos))
	for k := range diag.Conteos {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s: %d\n", k, diag.Conteos[k])
	}
	fmt.Fprintln(&b, diag.Nota)
	return b.String()
}

func (s PilotPackageService) Diagnostics(ctx context.Context, tenantID string) (PilotDiagnostics, error) {
	d, err := s.load(ctx, tenantID, "")
	if err != nil {
		return PilotDiagnostics{}, err
	}
	return s.diagnosticsFrom(d), nil
}

type PilotCheckItem struct {
	ID      string `json:"id"`
	Titulo  string `json:"titulo"`
	Estado  string `json:"estado"` // listo|pendiente|revisar
	Detalle string `json:"detalle"`
	Accion  string `json:"accion"`
}

func (s PilotPackageService) checklistFrom(d *pilotData) []PilotCheckItem {
	diag := s.diagnosticsFrom(d)
	c := diag.Conteos
	item := func(id, titulo string, ok bool, detalle, accion string) PilotCheckItem {
		estado := "pendiente"
		if ok {
			estado = "listo"
		}
		return PilotCheckItem{ID: id, Titulo: titulo, Estado: estado, Detalle: detalle, Accion: accion}
	}
	admins := diag.UsuariosPorRol[domauth.RoleAdmin]
	fuentesActivas := 0
	for _, f := range d.funding {
		if f.Active {
			fuentesActivas++
		}
	}
	lotesCerrados := 0
	for _, b := range d.batches {
		if b.Status == "cerrado" {
			lotesCerrados++
		}
	}
	items := []PilotCheckItem{
		item("empresa", "Empresa y administrador", d.tenant != nil && admins >= 1,
			fmt.Sprintf("Administradores activos: %d. Solo el administrador decide aprobaciones y firma la revisión de muestra.", admins),
			"Deja al menos un administrador activo; nadie aprueba lo suyo."),
		item("fuentes", "Fuentes de fondos (banco/caja)", fuentesActivas >= 1,
			fmt.Sprintf("Fuentes activas: %d de %d.", fuentesActivas, len(d.funding)),
			"Crea banco y caja chica con saldo inicial en Fuentes de fondos."),
		item("lote", "Lote del periodo", len(d.batches) >= 1,
			fmt.Sprintf("Lotes: %d (cerrados: %d).", len(d.batches), lotesCerrados),
			"Crea el lote del mes antes de subir comprobantes."),
		item("comprobantes", "Comprobantes cargados", c["comprobantes"] >= 1,
			fmt.Sprintf("Comprobantes: %d; cuentan en totales: %d; sin original: %d.", c["comprobantes"], c["comprobantes_que_cuentan"], c["sin_original"]),
			"Sube CFDI/tickets; el original queda intacto junto a sus datos."),
		item("revision", "Sin revisión ni aprobaciones atoradas", c["requiere_revision"] == 0 && c["aprobaciones_pendientes"] == 0,
			fmt.Sprintf("Requiere revisión: %d · Aprobaciones pendientes: %d · Duplicados fuera de totales: %d · CFDI cancelados: %d · PPD sin REP: %d.", c["requiere_revision"], c["aprobaciones_pendientes"], c["duplicados"], c["cfdi_cancelados"], c["ppd_sin_rep"]),
			"Corrige contra el original; el administrador decide aprobaciones con motivo."),
		item("estado-cuenta", "Estado de cuenta importado", c["estados_cuenta"] >= 1 || c["movimientos"] >= 1,
			fmt.Sprintf("Estados en custodia: %d · Movimientos: %d.", c["estados_cuenta"], c["movimientos"]),
			"Importa el estado en Movimientos y compara contra el original con Ver y comparar."),
		item("conciliacion", "Conciliación avanzada", c["conciliaciones"] >= 1 && c["movimientos_sin_conciliar"] == 0,
			fmt.Sprintf("Conciliaciones: %d · Movimientos sin conciliar: %d.", c["conciliaciones"], c["movimientos_sin_conciliar"]),
			"Concilia o explica cada diferencia; no se borra para cuadrar."),
		item("cierre", "Cierre del periodo", lotesCerrados >= 1,
			fmt.Sprintf("Lotes cerrados: %d de %d.", lotesCerrados, len(d.batches)),
			"Cierra el lote/mes solo con diferencia explicada; errores con reverso trazable."),
		{ID: "respaldo", Titulo: "Respaldo probado", Estado: "revisar",
			Detalle: "El sistema no puede ver tu respaldo externo. Un respaldo válido es base de datos + originales con SHA-256 y restauración aislada probada.",
			Accion:  "El administrador corre el respaldo y la prueba de restauración y guarda la copia fuera de esta máquina."},
		item("salida", "Salida fácil probada", c["comprobantes"] >= 1,
			"El paquete ZIP trae originales, CSV/Excel, manifiesto con excluidos y huellas SHA-256.",
			"Descarga el paquete de salida, descomprímelo y verifica SHA256SUMS antes de necesitarlo."),
		{ID: "soporte", Titulo: "Diagnóstico para soporte", Estado: "listo",
			Detalle: "El diagnóstico trae conteos e interruptores sí/no, sin contraseñas, tokens ni rutas.",
			Accion:  "Si algo falla, manda el diagnóstico y la captura de la pantalla exacta; nunca tu .env ni contraseñas."},
	}
	if s.Config.DemoActiva {
		items = append(items, PilotCheckItem{ID: "demo", Titulo: "Demo apagada en datos reales", Estado: "revisar",
			Detalle: "La demo está activa en este ambiente (solo local/test). No mezcles datos reales del cliente con la Empresa Demo.",
			Accion:  "Para el piloto real usa la empresa del cliente; fuera de local/test la demo no debe sembrarse ni verse."})
	}
	if !s.Config.SATActivo {
		items = append(items, PilotCheckItem{ID: "sat", Titulo: "Verificación SAT", Estado: "revisar",
			Detalle: "La verificación SAT está apagada (interruptor por cliente). Los CFDI no se confirman contra el SAT hasta activarla.",
			Accion:  "Acuerda con el cliente si se activa; no prometas vigencia SAT mientras esté apagada."})
	}
	return items
}

func (s PilotPackageService) Checklist(ctx context.Context, tenantID string) ([]PilotCheckItem, error) {
	d, err := s.load(ctx, tenantID, "")
	if err != nil {
		return nil, err
	}
	return s.checklistFrom(d), nil
}
