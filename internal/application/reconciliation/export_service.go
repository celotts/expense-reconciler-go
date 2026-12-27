package reconciliation

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type ExportService struct{ Repo rec.Repository }

// Listas sin tope para exportar. El repo de PostgreSQL las implementa sin
// LIMIT: exportar con ListDocuments/ListMatches (tope 1000/2000) truncaba
// en silencio. Si el Repo no las trae (dobles de prueba), se usa la lista
// normal y el manifiesto lo dice explícito, nunca se finge completitud.
type documentExportLister interface {
	ListDocumentsForExport(ctx context.Context, tenantID, batchID string) ([]rec.Document, error)
}
type matchExportLister interface {
	ListMatchesForExport(ctx context.Context, tenantID, batchID string) ([]rec.Match, error)
}
type transactionExportLister interface {
	ListTransactionsForExport(ctx context.Context, tenantID, batchID, status string) ([]rec.BankTransaction, error)
}

// Defensa en profundidad: el repositorio ya filtra por empresa y lote,
// pero la exportación nunca confía en eso. Si una fuente devolviera un
// registro de otra empresa (o de otro lote cuando se pidió uno), aquí se
// descarta antes de que llegue a CSV/XLSX/manifiesto/paquete del piloto.
// Solo se descarta el tenant/lote distinto y no vacío: en producción el
// repositorio siempre los puebla, y un registro ajeno trae el suyo.
// La completitud se juzga sobre lo recibido sin filtrar: el tope de la
// lista normal pudo truncar aunque luego se descarten ajenos.
func (s ExportService) documentsForExport(ctx context.Context, tenantID, batchID string) ([]rec.Document, bool, error) {
	if tenantID == "" {
		// Sin empresa del token no se exporta nada: cerrado, nunca "todas".
		return nil, false, shared.ErrUnauthorized
	}
	var docs []rec.Document
	var complete bool
	var err error
	if l, ok := s.Repo.(documentExportLister); ok {
		docs, err = l.ListDocumentsForExport(ctx, tenantID, batchID)
		complete = err == nil
	} else {
		docs, err = s.Repo.ListDocuments(ctx, tenantID, batchID, "", "")
		// ListDocuments topa en 1000: por debajo del tope no hubo truncamiento;
		// exactamente en el tope no se puede saber y se marca incompleto.
		complete = err == nil && len(docs) < 1000
	}
	if err != nil {
		return nil, false, err
	}
	kept := make([]rec.Document, 0, len(docs))
	for _, d := range docs {
		if d.TenantID != "" && d.TenantID != tenantID {
			continue
		}
		if batchID != "" && d.BatchID != "" && d.BatchID != batchID {
			continue
		}
		kept = append(kept, d)
	}
	return kept, complete, nil
}

func (s ExportService) matchesForExport(ctx context.Context, tenantID, batchID string) ([]rec.Match, bool, error) {
	if tenantID == "" {
		return nil, false, shared.ErrUnauthorized
	}
	var matches []rec.Match
	var complete bool
	var err error
	if l, ok := s.Repo.(matchExportLister); ok {
		matches, err = l.ListMatchesForExport(ctx, tenantID, batchID)
		complete = err == nil
	} else {
		matches, err = s.Repo.ListMatches(ctx, tenantID, batchID)
		complete = err == nil && len(matches) < 2000
	}
	if err != nil {
		return nil, false, err
	}
	kept := make([]rec.Match, 0, len(matches))
	for _, m := range matches {
		if m.TenantID != "" && m.TenantID != tenantID {
			continue
		}
		if batchID != "" && m.BatchID != "" && m.BatchID != batchID {
			continue
		}
		kept = append(kept, m)
	}
	return kept, complete, nil
}

func (s ExportService) transactionsForExport(ctx context.Context, tenantID, batchID, status string) ([]rec.BankTransaction, bool, error) {
	if tenantID == "" {
		return nil, false, shared.ErrUnauthorized
	}
	var txns []rec.BankTransaction
	var complete bool
	var err error
	if l, ok := s.Repo.(transactionExportLister); ok {
		txns, err = l.ListTransactionsForExport(ctx, tenantID, batchID, status)
		complete = err == nil
	} else {
		txns, err = s.Repo.ListTransactions(ctx, tenantID, batchID, status)
		complete = err == nil && len(txns) < 2000
	}
	if err != nil {
		return nil, false, err
	}
	kept := make([]rec.BankTransaction, 0, len(txns))
	for _, t := range txns {
		if t.TenantID != "" && t.TenantID != tenantID {
			continue
		}
		if batchID != "" && t.BatchID != "" && t.BatchID != batchID {
			continue
		}
		kept = append(kept, t)
	}
	return kept, complete, nil
}

// serverDoc devuelve copia con IVA/IEPS separados e IVA acreditable
// recalculado en servidor: la exportación nunca confía en el acreditable
// guardado ni en lo que haya mandado el cliente.
func serverDoc(d rec.Document) rec.Document {
	d.ApplyServerTaxRules()
	return d
}

func docDate(d rec.Document) string {
	if d.IssuedAt == nil {
		return ""
	}
	return *d.IssuedAt
}

func yesNo(v bool) string {
	if v {
		return "sí"
	}
	return "no"
}

// manifestRows cierra toda exportación: qué contó, totales que cuadran con
// los renglones incluidos, cada excluido con su motivo y si la lectura fue
// completa o pudo truncar. Ningún comprobante desaparece en silencio.
func manifestRows(kind string, included, excluded []rec.Document, complete bool, read int) [][]string {
	var subtotal, iva, ieps, tax, discount, retISR, retIVA, total int64
	var creditable, pending, nonCreditable int64
	for _, raw := range included {
		d := serverDoc(raw)
		subtotal += d.SubtotalCents
		iva += d.IVACents
		ieps += d.IEPSCents
		tax += d.TaxCents
		discount += d.DiscountCents
		retISR += d.RetentionISRCents
		retIVA += d.RetentionIVACents
		total += d.TotalCents
		creditable += d.CreditableIVACents
		pending += d.PendingCreditableIVACents
		nonCreditable += d.NonCreditableIVACents
	}
	rows := [][]string{
		{"MANIFIESTO", kind, "Comprobantes que cuentan", fmt.Sprint(len(included)), "Comprobantes excluidos", fmt.Sprint(len(excluded))},
		{"TOTALES QUE CUENTAN", "Subtotal", shared.Cents(subtotal).String(), "IVA", shared.Cents(iva).String(), "IEPS", shared.Cents(ieps).String(), "Impuestos totales", shared.Cents(tax).String(), "Descuento", shared.Cents(discount).String(), "Retención ISR", shared.Cents(retISR).String(), "Retención IVA", shared.Cents(retIVA).String(), "Total", shared.Cents(total).String(), "IVA acreditable", shared.Cents(creditable).String(), "IVA por acreditar (PPD sin REP)", shared.Cents(pending).String(), "IVA no acreditable", shared.Cents(nonCreditable).String()},
	}
	for _, raw := range excluded {
		d := serverDoc(raw)
		rows = append(rows, []string{"EXCLUIDO", docDate(d), d.IssuerName, d.Folio, d.UUID, shared.Cents(d.TotalCents).String(), d.ExclusionReason()})
	}
	if complete {
		rows = append(rows, []string{"COMPLETITUD", fmt.Sprintf("Lectura completa sin truncar: %d registro(s) leídos.", read)})
	} else {
		rows = append(rows, []string{"COMPLETITUD", fmt.Sprintf("OJO: la fuente no garantiza lectura completa (%d registro(s) recibidos); puede haber truncamiento. Exporta desde el servidor con la lista sin tope.", read)})
	}
	return rows
}

// ExportManifest es el manifiesto solo, para ofrecerlo como descarga
// separada junto a la póliza (el archivo de póliza CONTPAQi/Aspel no debe
// llevar renglones extra que rompan su importación).
func (s ExportService) ExportManifest(ctx context.Context, tenantID, batchID string) (string, [][]string, error) {
	docs, complete, err := s.documentsForExport(ctx, tenantID, batchID)
	if err != nil {
		return "", nil, err
	}
	var included, excluded []rec.Document
	for _, d := range docs {
		if d.CountsInTotal() {
			included = append(included, d)
		} else {
			excluded = append(excluded, d)
		}
	}
	rows := [][]string{{"Sección", "Fecha", "Emisor", "Folio", "UUID", "Total", "Motivo"}}
	rows = append(rows, manifestRows("manifiesto", included, excluded, complete, len(docs))...)
	return "manifiesto-exportacion", rows, nil
}

// Rows builds a table for type=reconciliation|pending|differences|accounting|periodo|manifiesto.
// Solo cuentan los comprobantes de CountsInTotal (nunca cancelado); los
// demás van en el manifiesto final con motivo, no en los datos ni totales.
func (s ExportService) Rows(ctx context.Context, tenantID, batchID, typ string) (string, [][]string, error) {
	switch typ {
	case "manifiesto":
		return s.ExportManifest(ctx, tenantID, batchID)
	case "", "reconciliation":
		matches, complete, err := s.matchesForExport(ctx, tenantID, batchID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Lote", "Comprobante", "Emisor", "Folio", "UUID", "Fecha comprobante", "Asignado a este movimiento", "Total comprobante", "Movimiento banco", "Fecha banco", "Monto banco", "Tipo", "Puntaje", "Explicación", "Cuenta contable", "Centro de costo", "Categoría", "Deducible", "IVA", "IEPS", "IVA acreditable", "IVA por acreditar", "IVA no acreditable", "Retención ISR", "Retención IVA", "Método pago", "Estado CFDI", "Falta complemento", "Responsable", "Aprobación"}}
		batches := map[string]string{}
		seenIncluded := map[string]bool{}
		var included, excluded []rec.Document
		for _, m := range matches {
			doc, docErr := s.Repo.GetDocument(ctx, tenantID, m.DocumentID)
			if docErr != nil || doc == nil || (doc.TenantID != "" && doc.TenantID != tenantID) {
				excluded = append(excluded, rec.Document{ID: m.DocumentID, TotalCents: m.DocumentTotalCents, Status: "no_leido"})
				continue
			}
			d := serverDoc(*doc)
			if !d.CountsInTotal() {
				excluded = append(excluded, d)
				continue
			}
			txn, _ := s.Repo.GetTransaction(ctx, tenantID, m.BankTransactionID)
			folio, ok := batches[m.BatchID]
			if !ok {
				if b, err := s.Repo.GetBatch(ctx, tenantID, m.BatchID); err == nil && (b.TenantID == "" || b.TenantID == tenantID) {
					folio = b.Folio
				}
				batches[m.BatchID] = folio
			}
			ded := "no"
			if d.Deductible != nil && *d.Deductible {
				ded = "sí"
			}
			// Asignación parcial: el renglón muestra lo asignado a este
			// movimiento, no el total repetido por cada asignación.
			allocated := m.AllocatedCents
			if allocated <= 0 {
				allocated = m.DocumentTotalCents
			}
			row := []string{folio, m.DocumentID, d.IssuerName, d.Folio, d.UUID, docDate(d),
				shared.Cents(allocated).String(), shared.Cents(d.TotalCents).String(), m.BankDescription, "", "", m.Kind, fmt.Sprint(m.Score), m.Explanation,
				d.AccountingAccount, d.CostCenter, d.Category, ded,
				shared.Cents(d.IVACents).String(), shared.Cents(d.IEPSCents).String(),
				shared.Cents(d.CreditableIVACents).String(), shared.Cents(d.PendingCreditableIVACents).String(), shared.Cents(d.NonCreditableIVACents).String(),
				shared.Cents(d.RetentionISRCents).String(), shared.Cents(d.RetentionIVACents).String(),
				d.PaymentMethod, d.CFDIStatus, yesNo(d.MissingComplement), d.ResponsibleName, d.ApprovalStatus}
			if txn != nil && (txn.TenantID == "" || txn.TenantID == tenantID) {
				row[9] = txn.TxnDate
				row[10] = shared.Cents(txn.AmountCents).String()
			}
			rows = append(rows, row)
			if !seenIncluded[d.ID] {
				seenIncluded[d.ID] = true
				included = append(included, d)
			}
		}
		rows = append(rows, manifestRows("conciliacion", included, excluded, complete, len(matches))...)
		return "conciliacion", rows, nil
	case "pending":
		docs, docsComplete, err := s.documentsForExport(ctx, tenantID, batchID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Tipo", "Fecha", "Descripción", "Emisor/Referencia", "Estado", "Monto", "Motivo"}}
		var pendingDocs, excluded []rec.Document
		waitingCargo := 0
		for _, raw := range docs {
			d := serverDoc(raw)
			if d.Status == "conciliado" && d.CountsInTotal() {
				continue // ya conciliado y cuenta: no es pendiente ni excluido
			}
			if d.IsCancelled() || d.Status == "duplicado" || d.ApprovalStatus == "rechazado" {
				excluded = append(excluded, d)
				continue
			}
			if d.CountsInTotal() {
				waitingCargo++ // validado que cuenta, en espera de cargo
				continue
			}
			pendingDocs = append(pendingDocs, d)
			rows = append(rows, []string{"Comprobante", docDate(d), d.Description, d.IssuerName, d.Status, shared.Cents(d.TotalCents).String(), d.ExclusionReason()})
		}
		txns, txnsComplete, err := s.transactionsForExport(ctx, tenantID, batchID, "sin_conciliar")
		if err != nil {
			return "", nil, err
		}
		for _, t := range txns {
			rows = append(rows, []string{"Movimiento banco", t.TxnDate, t.Description, t.Reference, t.Status, shared.Cents(t.AmountCents).String(), "cargo/abono sin comprobante conciliado"})
		}
		// En pendientes el manifiesto lista lo excluido definitivo; los
		// pendientes mismos ya van como datos, no como "que cuentan".
		rows = append(rows, manifestRows("pendientes", nil, excluded, docsComplete && txnsComplete, len(docs)+len(txns))...)
		rows = append(rows, []string{"EN ESPERA DE CARGO", fmt.Sprint(waitingCargo), "comprobantes validados que cuentan y aún no tienen cargo; no son pendientes de revisión"})
		return "pendientes", rows, nil
	case "differences":
		batches, err := s.Repo.ListBatches(ctx, tenantID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Lote", "Fuente", "Periodo", "Estado", "Esperado", "Comprobantes", "Banco", "Conciliado", "Diferencia"}}
		var docsTotal, bankTotal, matchedTotal int64
		n := 0
		for _, b := range batches {
			if b.TenantID != "" && b.TenantID != tenantID {
				continue // defensa: jamás otra empresa en la exportación
			}
			if batchID != "" && b.ID != batchID {
				continue
			}
			n++
			docsTotal += b.DocumentsTotalCents
			bankTotal += b.BankTotalCents
			matchedTotal += b.MatchedTotalCents
			rows = append(rows, []string{b.Folio, b.FundingSourceName, fmt.Sprintf("%04d-%02d", b.PeriodYear, b.PeriodMonth), b.Status,
				shared.Cents(b.ExpectedTotalCents).String(), shared.Cents(b.DocumentsTotalCents).String(),
				shared.Cents(b.BankTotalCents).String(), shared.Cents(b.MatchedTotalCents).String(),
				shared.Cents(b.DifferenceCents).String()})
		}
		rows = append(rows,
			[]string{"MANIFIESTO", "diferencias", "Lotes incluidos", fmt.Sprint(n), "Comprobantes y conciliado solo suman lo que cuenta (sin cancelados ni duplicados)"},
			[]string{"TOTALES QUE CUENTAN", "Comprobantes", shared.Cents(docsTotal).String(), "Banco", shared.Cents(bankTotal).String(), "Conciliado", shared.Cents(matchedTotal).String(), "Diferencia", shared.Cents(docsTotal - bankTotal).String()},
			[]string{"COMPLETITUD", fmt.Sprintf("Lectura completa sin truncar: %d lote(s) leídos.", len(batches))})
		return "diferencias", rows, nil
	case "accounting":
		docs, complete, err := s.documentsForExport(ctx, tenantID, batchID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Fecha", "Emisor", "RFC emisor", "RFC receptor", "Folio", "UUID", "Subtotal", "IVA", "IEPS", "Impuestos totales", "Descuento", "Retención ISR", "Retención IVA", "Total", "Cuenta contable", "Centro de costo", "Categoría", "Deducible", "Motivo deducible", "IVA acreditable", "IVA por acreditar", "IVA no acreditable", "Forma pago", "Método pago", "Uso CFDI", "Estado CFDI", "Falta complemento", "Origen del dinero", "Responsable", "Aprobación", "Aprobador", "Estado"}}
		var included, excluded []rec.Document
		for _, raw := range docs {
			d := serverDoc(raw)
			if !d.CountsInTotal() {
				excluded = append(excluded, d)
				continue
			}
			included = append(included, d)
			ded := "no"
			if d.Deductible != nil && *d.Deductible {
				ded = "sí"
			}
			origin := d.FundingType
			if d.FundingSourceName != "" {
				origin = strings.TrimSpace(origin + " " + d.FundingSourceName)
			}
			rows = append(rows, []string{docDate(d), d.IssuerName, d.IssuerRFC, d.ReceiverRFC, d.Folio, d.UUID,
				shared.Cents(d.SubtotalCents).String(), shared.Cents(d.IVACents).String(), shared.Cents(d.IEPSCents).String(),
				shared.Cents(d.TaxCents).String(), shared.Cents(d.DiscountCents).String(),
				shared.Cents(d.RetentionISRCents).String(), shared.Cents(d.RetentionIVACents).String(), shared.Cents(d.TotalCents).String(),
				d.AccountingAccount, d.CostCenter, d.Category, ded, d.DeductibleReason,
				shared.Cents(d.CreditableIVACents).String(), shared.Cents(d.PendingCreditableIVACents).String(), shared.Cents(d.NonCreditableIVACents).String(),
				d.PaymentForm, d.PaymentMethod, d.CFDIUse, d.CFDIStatus, yesNo(d.MissingComplement), origin, d.ResponsibleName, d.ApprovalStatus, d.ApproverName, d.Status})
		}
		rows = append(rows, manifestRows("clasificacion-contable", included, excluded, complete, len(docs))...)
		return "clasificacion-contable", rows, nil
	case "periodo", "cierre":
		periods, err := s.Repo.ListAccountingPeriods(ctx, tenantID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Periodo", "Estado periodo", "Cuenta", "Fuente", "Moneda", "Saldo inicial", "Movimientos normales", "Ajustes extemporáneos/reversos", "Saldo final", "Nota"}}
		balanceRows := 0
		periodCount := 0
		for _, p := range periods {
			if p.TenantID != "" && p.TenantID != tenantID {
				continue // defensa: jamás otra empresa en la exportación
			}
			periodCount++
			balances, err := s.Repo.ListPeriodBalances(ctx, tenantID, p.ID)
			if err != nil {
				return "", nil, err
			}
			for _, b := range balances {
				if b.TenantID != "" && b.TenantID != tenantID {
					continue
				}
				balanceRows++
				rows = append(rows, []string{rec.PeriodLabel(p.PeriodYear, p.PeriodMonth), p.Status, b.AccountLabel, b.FundingName, b.Currency,
					shared.Cents(b.OpeningCents).String(), shared.Cents(b.MovementsCents).String(),
					shared.Cents(b.AdjustmentsCents).String(), shared.Cents(b.ComputedClosing()).String(), b.Note})
			}
		}
		adjs, err := s.Repo.ListPeriodAdjustments(ctx, tenantID, 0, 0)
		if err != nil {
			return "", nil, err // antes se tragaba el error: reversos fuera en silencio
		}
		adjCount := 0
		for _, a := range adjs {
			if a.TenantID != "" && a.TenantID != tenantID {
				continue
			}
			adjCount++
			rows = append(rows, []string{rec.PeriodLabel(a.TargetYear, a.TargetMonth), a.Status, "Reverso " + a.Kind,
				"Origen " + rec.PeriodLabel(a.OriginYear, a.OriginMonth), "MXN", "", "",
				shared.Cents(a.SignedEffectCents()).String(), "", a.Reason + " | " + a.Effect})
		}
		rows = append(rows,
			[]string{"MANIFIESTO", "cierre-periodo", "Periodos", fmt.Sprint(periodCount), "Saldos", fmt.Sprint(balanceRows), "Reversos", fmt.Sprint(adjCount)},
			[]string{"COMPLETITUD", "Lectura completa sin truncar de periodos, saldos y reversos."})
		return "cierre-periodo", rows, nil
	default:
		return "", nil, shared.Validation("el tipo de exportación debe ser reconciliation, pending, differences, accounting, periodo o manifiesto")
	}
}

func RenderCSV(rows [][]string) []byte {
	var buf bytes.Buffer
	buf.Write([]byte{0xEF, 0xBB, 0xBF}) // BOM so Excel opens accents correctly
	w := csv.NewWriter(&buf)
	for _, row := range rows {
		safe := make([]string, len(row))
		for i, cell := range row {
			safe[i] = csvSafeCell(cell)
		}
		_ = w.Write(safe)
	}
	w.Flush()
	return buf.Bytes()
}

// csvSafeCell neutraliza inyección de fórmulas en Excel/Sheets: una celda
// que empieza con = + - @ (y no es un número) se marca como texto. El
// inicio se busca tras cualquier espacio Unicode (NBSP, U+2000-U+200A,
// U+3000, saltos, etc.) y BOM U+FEFF: "\u00a0=cmd" o "\ufeff=cmd" no
// deben pasar como texto inocente que la hoja luego interprete.
func csvSafeCell(cell string) string {
	trimmed := strings.TrimLeftFunc(cell, func(r rune) bool {
		return unicode.IsSpace(r) || r == '\ufeff' || r == '\u200b' || r == '\u200c' || r == '\u200d'
	})
	if trimmed == "" {
		return cell
	}
	switch trimmed[0] {
	case '=', '+', '@', '|', '%':
		return "'" + cell
	case '-':
		// "-123.45" es monto válido; "-2+3" o "-cmd" es fórmula.
		rest := strings.TrimFunc(trimmed[1:], func(r rune) bool {
			return unicode.IsSpace(r) || r == '\ufeff'
		})
		for _, r := range rest {
			if (r < '0' || r > '9') && r != '.' && r != ',' {
				return "'" + cell
			}
		}
	}
	return cell
}

// moneyCell: solo montos con dos decimales van como número en XLSX. Folios,
// UUID, cuentas y conteos quedan texto para no perder ceros a la izquierda.
var moneyCell = regexp.MustCompile(`^-?\d+\.\d{2}$`)

// xmlSafeString quita los caracteres que XML 1.0 prohíbe (controles C0
// salvo tab/salto/retorno, DEL y U+FFFE/U+FFFF). Un emisor o concepto con
// \x00/\x01/\x0b hacía que Excel rechazara el .xlsx entero como corrupto;
// se filtra el carácter, nunca se altera el resto del texto.
func xmlSafeString(s string) string {
	return strings.Map(func(r rune) rune {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f || r == 0xfffe || r == 0xffff {
			return -1
		}
		return r
	}, s)
}

// RenderXLSX writes a real minimal .xlsx (zip of SpreadsheetML parts).
// Los montos van como celdas numéricas (sumables en Excel), no como texto.
func RenderXLSX(sheet string, rows [][]string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	write := func(name, content string) error {
		f, err := zw.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write([]byte(content))
		return err
	}
	colName := func(n int) string {
		s := ""
		for n >= 0 {
			s = string(rune('A'+n%26)) + s
			n = n/26 - 1
		}
		return s
	}
	sheet = xmlSafeString(sheet)
	sheet = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`[]:*?/\`, r) {
			return '-'
		}
		return r
	}, sheet)
	if len([]rune(sheet)) > 31 {
		sheet = string([]rune(sheet)[:31])
	}
	if sheet == "" {
		sheet = "exportacion"
	}
	var sheetXML strings.Builder
	sheetXML.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	sheetXML.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for r, row := range rows {
		fmt.Fprintf(&sheetXML, `<row r="%d">`, r+1)
		for c, val := range row {
			val = xmlSafeString(val)
			if moneyCell.MatchString(val) {
				fmt.Fprintf(&sheetXML, `<c r="%s%d"><v>%s</v></c>`, colName(c), r+1, val)
			} else {
				fmt.Fprintf(&sheetXML, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, colName(c), r+1, html.EscapeString(val))
			}
		}
		sheetXML.WriteString(`</row>`)
	}
	sheetXML.WriteString(`</sheetData></worksheet>`)
	parts := []struct{ name, content string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="` + html.EscapeString(sheet) + `" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", sheetXML.String()},
	}
	for _, p := range parts {
		if err := write(p.name, p.content); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Cuentas por defecto de la póliza de entrega a contabilidad (no es póliza
// oficial): el contador las confirma contra su catálogo. El abono sale del
// origen real del dinero, no siempre del banco.
const (
	pendingIVAAccount  = "118-02-000" // IVA por acreditar (PPD sin REP)
	retentionAccount   = "213-01-000" // retenciones por enterar
	cashAccount        = "101-01-000" // caja chica
	cardPayableAccount = "211-02-000" // tarjeta por pagar
	employeePayable    = "215-01-000" // por reembolsar / anticipo por comprobar
)

func originAccount(d rec.Document, bankAccount string) (account, label string) {
	switch d.FundingType {
	case "caja_chica":
		return cashAccount, "caja chica"
	case "tarjeta":
		return cardPayableAccount, "tarjeta por pagar"
	case "efectivo_empleado":
		return employeePayable, "efectivo de empleado por reembolsar"
	case "anticipo":
		return employeePayable, "anticipo por comprobar"
	default: // banco o sin origen capturado: cuenta bancaria indicada
		return bankAccount, "banco"
	}
}

// PolizaRows: type poliza-contpaqi|poliza-aspel. Genera un borrador de
// póliza para entrega a contabilidad (paquete limpio), NO póliza oficial
// contable/ERP/DIOT ni presentación fiscal. Solo comprobantes que cuentan
// (nunca cancelado/duplicado/rechazado). Si falta cuenta o la aritmética
// no cuadra, devuelve reporte de faltantes con los excluidos y su motivo
// en vez de una póliza descuadrada. El manifiesto completo va aparte
// (ExportManifest) para no romper el formato de importación.
func (s ExportService) PolizaRows(ctx context.Context, tenantID, batchID, typ, bankAccount, ivaAccount string) (string, [][]string, error) {
	docs, complete, err := s.documentsForExport(ctx, tenantID, batchID)
	if err != nil {
		return "", nil, err
	}
	if bankAccount == "" {
		bankAccount = "102-01-000"
	}
	if ivaAccount == "" {
		ivaAccount = "118-01-000"
	}
	missing := [][]string{{"Faltante", "Comprobante", "Emisor", "UUID", "Total", "Qué falta"}}
	type entry struct {
		account, ref, concept, cost, date string
		cargo, abono                      int64
	}
	var entries []entry
	var included, excluded []rec.Document
	for _, raw := range docs {
		d := serverDoc(raw)
		if !d.CountsInTotal() {
			excluded = append(excluded, d)
			continue
		}
		included = append(included, d)
		if d.AccountingAccount == "" {
			missing = append(missing, []string{"Sin cuenta contable", d.FileName, d.IssuerName, d.UUID, shared.Cents(d.TotalCents).String(), "Captura la cuenta contable en el detalle"})
			continue
		}
		if d.TotalCents <= 0 || d.RetentionISRCents < 0 || d.RetentionIVACents < 0 ||
			d.SubtotalCents-d.DiscountCents+d.TaxCents-d.RetentionISRCents-d.RetentionIVACents != d.TotalCents {
			missing = append(missing, []string{"No cuadra", d.FileName, d.IssuerName, d.UUID, shared.Cents(d.TotalCents).String(), "Subtotal − descuento + IVA + IEPS − retenciones no es el total; corrige contra el original antes de póliza"})
			continue
		}
		// Cargo al gasto: base + IEPS + IVA no acreditable. El IVA
		// acreditable y el por acreditar (PPD sin REP) van a su cuenta.
		expense := d.SubtotalCents - d.DiscountCents + d.IEPSCents + d.NonCreditableIVACents
		concept := strings.TrimSpace(d.IssuerName + " " + d.Folio)
		ref := d.UUID
		if ref == "" {
			ref = d.Folio
		}
		date := docDate(d)
		entries = append(entries, entry{d.AccountingAccount, ref, concept, d.CostCenter, date, expense, 0})
		if d.CreditableIVACents > 0 {
			entries = append(entries, entry{ivaAccount, ref, "IVA acreditable " + concept, d.CostCenter, date, d.CreditableIVACents, 0})
		}
		if d.PendingCreditableIVACents > 0 {
			entries = append(entries, entry{pendingIVAAccount, ref, "IVA por acreditar (PPD sin REP) " + concept, d.CostCenter, date, d.PendingCreditableIVACents, 0})
		}
		originAcct, originLabel := originAccount(d, bankAccount)
		// El Total del CFDI ya viene neto de retenciones: al origen se le
		// abona el Total completo y las retenciones van aparte por enterar.
		// Restarlas otra vez del pago descuadraba la póliza.
		entries = append(entries, entry{originAcct, ref, "Pago (" + originLabel + ") " + concept, d.CostCenter, date, 0, d.TotalCents})
		if d.RetentionISRCents > 0 {
			entries = append(entries, entry{retentionAccount, ref, "Retención ISR por enterar " + concept, d.CostCenter, date, 0, d.RetentionISRCents})
		}
		if d.RetentionIVACents > 0 {
			entries = append(entries, entry{retentionAccount, ref, "Retención IVA por enterar " + concept, d.CostCenter, date, 0, d.RetentionIVACents})
		}
	}
	if len(included) == 0 {
		missing = append(missing, []string{"Sin comprobantes que cuenten", "", "", "", "0.00", "Ningún comprobante del lote suma en totales (revisa cancelados, duplicados, rechazados y revisión en el manifiesto)"})
	}
	if !complete {
		missing = append(missing, []string{"Lectura incompleta", "", "", "", "", "La fuente de documentos no garantiza lectura completa; la póliza podría truncar. Exporta desde el servidor."})
	}
	if len(missing) > 1 {
		for _, d := range excluded {
			missing = append(missing, []string{"Excluido", d.FileName, d.IssuerName, d.UUID, shared.Cents(d.TotalCents).String(), d.ExclusionReason()})
		}
		return "poliza-faltantes", missing, nil
	}
	var totalCargo, totalAbono int64
	for _, e := range entries {
		totalCargo += e.cargo
		totalAbono += e.abono
	}
	if totalCargo != totalAbono {
		return "", nil, shared.Validation(fmt.Sprintf("la póliza no cuadra: cargos %s contra abonos %s; revisa clasificación, IVA/IEPS y retenciones", shared.Cents(totalCargo), shared.Cents(totalAbono)))
	}
	if typ == "poliza-aspel" {
		rows := [][]string{{"Tipo", "Fecha", "Cuenta", "Referencia", "Concepto", "Centro de costo", "Cargo", "Abono"}}
		for _, e := range entries {
			rows = append(rows, []string{"E", e.date, e.account, e.ref, e.concept, e.cost, shared.Cents(e.cargo).String(), shared.Cents(e.abono).String()})
		}
		return "poliza-aspel", rows, nil
	}
	rows := [][]string{{"P", "1", "1", "15", "1", "0", "Póliza de egresos Expense Reconciler", "0", "0", "0"}}
	for _, e := range entries {
		rows = append(rows, []string{"M", e.account, e.ref, e.concept, "0", shared.Cents(e.cargo).String(), shared.Cents(e.abono).String(), "0", "0", e.cost})
	}
	return "poliza-contpaqi", rows, nil
}
