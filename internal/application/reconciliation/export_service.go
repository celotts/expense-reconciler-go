package reconciliation

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"html"
	"strings"

	rec "expense-reconciler-go/internal/domain/reconciliation"
	"expense-reconciler-go/internal/domain/shared"
)

type ExportService struct{ Repo rec.Repository }

// Rows builds a table for type=reconciliation|pending|differences.
func (s ExportService) Rows(ctx context.Context, tenantID, batchID, typ string) (string, [][]string, error) {
	switch typ {
	case "", "reconciliation":
		matches, err := s.Repo.ListMatches(ctx, tenantID, batchID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Lote", "Comprobante", "Emisor", "Folio", "UUID", "Fecha comprobante", "Total comprobante", "Movimiento banco", "Fecha banco", "Monto banco", "Tipo", "Puntaje", "Explicación", "Cuenta contable", "Centro de costo", "Categoría", "Deducible", "IVA acreditable", "IVA no acreditable", "Retención ISR", "Retención IVA", "Método pago", "Estado CFDI", "Falta complemento", "Responsable", "Aprobación"}}
		batches := map[string]string{}
		for _, m := range matches {
			doc, _ := s.Repo.GetDocument(ctx, tenantID, m.DocumentID)
			txn, _ := s.Repo.GetTransaction(ctx, tenantID, m.BankTransactionID)
			folio, ok := batches[m.BatchID]
			if !ok {
				if b, err := s.Repo.GetBatch(ctx, tenantID, m.BatchID); err == nil {
					folio = b.Folio
				}
				batches[m.BatchID] = folio
			}
			row := []string{folio, m.DocumentID, "", "", "", "", shared.Cents(m.DocumentTotalCents).String(), m.BankDescription, "", "", m.Kind, fmt.Sprint(m.Score), m.Explanation, "", "", "", "", "", "", "", "", "", "", "", "", ""}
			if doc != nil {
				row[2], row[3], row[4] = doc.IssuerName, doc.Folio, doc.UUID
				if doc.IssuedAt != nil {
					row[5] = *doc.IssuedAt
				}
				ded := "no"
				if doc.Deductible != nil && *doc.Deductible {
					ded = "sí"
				}
				falta := "no"
				if doc.MissingComplement {
					falta = "sí"
				}
				row[13], row[14], row[15], row[16] = doc.AccountingAccount, doc.CostCenter, doc.Category, ded
				row[17], row[18] = shared.Cents(doc.CreditableIVACents).String(), shared.Cents(doc.NonCreditableIVACents).String()
				row[19], row[20] = shared.Cents(doc.RetentionISRCents).String(), shared.Cents(doc.RetentionIVACents).String()
				row[21], row[22], row[23], row[24], row[25] = doc.PaymentMethod, doc.CFDIStatus, falta, doc.ResponsibleName, doc.ApprovalStatus
			}
			if txn != nil {
				row[8] = txn.TxnDate
				row[9] = shared.Cents(txn.AmountCents).String()
			}
			rows = append(rows, row)
		}
		return "conciliacion", rows, nil
	case "pending":
		docs, err := s.Repo.ListDocuments(ctx, tenantID, batchID, "", "")
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Tipo", "Fecha", "Descripción", "Emisor/Referencia", "Estado", "Monto"}}
		for _, d := range docs {
			if d.Status == "conciliado" || d.Status == "duplicado" || d.ApprovalStatus == "rechazado" {
				continue
			}
			fecha := ""
			if d.IssuedAt != nil {
				fecha = *d.IssuedAt
			}
			rows = append(rows, []string{"Comprobante", fecha, d.Description, d.IssuerName, d.Status, shared.Cents(d.TotalCents).String()})
		}
		txns, err := s.Repo.ListTransactions(ctx, tenantID, batchID, "sin_conciliar")
		if err != nil {
			return "", nil, err
		}
		for _, t := range txns {
			rows = append(rows, []string{"Movimiento banco", t.TxnDate, t.Description, t.Reference, t.Status, shared.Cents(t.AmountCents).String()})
		}
		return "pendientes", rows, nil
	case "differences":
		batches, err := s.Repo.ListBatches(ctx, tenantID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Lote", "Fuente", "Periodo", "Estado", "Esperado", "Comprobantes", "Banco", "Conciliado", "Diferencia"}}
		for _, b := range batches {
			if batchID != "" && b.ID != batchID {
				continue
			}
			rows = append(rows, []string{b.Folio, b.FundingSourceName, fmt.Sprintf("%04d-%02d", b.PeriodYear, b.PeriodMonth), b.Status,
				shared.Cents(b.ExpectedTotalCents).String(), shared.Cents(b.DocumentsTotalCents).String(),
				shared.Cents(b.BankTotalCents).String(), shared.Cents(b.MatchedTotalCents).String(),
				shared.Cents(b.DifferenceCents).String()})
		}
		return "diferencias", rows, nil
	case "accounting":
		docs, err := s.Repo.ListDocuments(ctx, tenantID, batchID, "", "")
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Fecha", "Emisor", "RFC emisor", "RFC receptor", "Folio", "UUID", "Subtotal", "IVA", "Descuento", "Retención ISR", "Retención IVA", "Total", "Cuenta contable", "Centro de costo", "Categoría", "Deducible", "Motivo deducible", "IVA acreditable", "IVA no acreditable", "Forma pago", "Método pago", "Uso CFDI", "Estado CFDI", "Falta complemento", "Responsable", "Aprobación", "Aprobador", "Estado"}}
		for _, d := range docs {
			if d.Status == "duplicado" {
				continue
			}
			fecha := ""
			if d.IssuedAt != nil {
				fecha = *d.IssuedAt
			}
			ded, falta := "no", "no"
			if d.Deductible != nil && *d.Deductible {
				ded = "sí"
			}
			if d.MissingComplement {
				falta = "sí"
			}
			rows = append(rows, []string{fecha, d.IssuerName, d.IssuerRFC, d.ReceiverRFC, d.Folio, d.UUID,
				shared.Cents(d.SubtotalCents).String(), shared.Cents(d.TaxCents).String(), shared.Cents(d.DiscountCents).String(),
				shared.Cents(d.RetentionISRCents).String(), shared.Cents(d.RetentionIVACents).String(), shared.Cents(d.TotalCents).String(),
				d.AccountingAccount, d.CostCenter, d.Category, ded, d.DeductibleReason,
				shared.Cents(d.CreditableIVACents).String(), shared.Cents(d.NonCreditableIVACents).String(),
				d.PaymentForm, d.PaymentMethod, d.CFDIUse, d.CFDIStatus, falta, d.ResponsibleName, d.ApprovalStatus, d.ApproverName, d.Status})
		}
		return "clasificacion-contable", rows, nil
	case "periodo", "cierre":
		periods, err := s.Repo.ListAccountingPeriods(ctx, tenantID)
		if err != nil {
			return "", nil, err
		}
		rows := [][]string{{"Periodo", "Estado periodo", "Cuenta", "Fuente", "Moneda", "Saldo inicial", "Movimientos normales", "Ajustes extemporáneos/reversos", "Saldo final", "Nota"}}
		for _, p := range periods {
			balances, err := s.Repo.ListPeriodBalances(ctx, tenantID, p.ID)
			if err != nil {
				return "", nil, err
			}
			for _, b := range balances {
				rows = append(rows, []string{rec.PeriodLabel(p.PeriodYear, p.PeriodMonth), p.Status, b.AccountLabel, b.FundingName, b.Currency,
					shared.Cents(b.OpeningCents).String(), shared.Cents(b.MovementsCents).String(),
					shared.Cents(b.AdjustmentsCents).String(), shared.Cents(b.ComputedClosing()).String(), b.Note})
			}
		}
		adjs, err := s.Repo.ListPeriodAdjustments(ctx, tenantID, 0, 0)
		if err == nil {
			for _, a := range adjs {
				rows = append(rows, []string{rec.PeriodLabel(a.TargetYear, a.TargetMonth), a.Status, "Reverso " + a.Kind,
					"Origen " + rec.PeriodLabel(a.OriginYear, a.OriginMonth), "MXN", "", "",
					shared.Cents(a.SignedEffectCents()).String(), "", a.Reason + " | " + a.Effect})
			}
		}
		return "cierre-periodo", rows, nil
	default:
		return "", nil, shared.Validation("el tipo de exportación debe ser reconciliation, pending, differences, accounting o periodo")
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
// que empieza con = + - @ (y no es un número) se marca como texto.
func csvSafeCell(cell string) string {
	trimmed := strings.TrimLeft(cell, " \t\r")
	if trimmed == "" {
		return cell
	}
	switch trimmed[0] {
	case '=', '+', '@', '|', '%':
		return "'" + cell
	case '-':
		// "-123.45" es monto válido; "-2+3" o "-cmd" es fórmula.
		rest := strings.TrimSpace(trimmed[1:])
		for _, r := range rest {
			if (r < '0' || r > '9') && r != '.' && r != ',' {
				return "'" + cell
			}
		}
	}
	return cell
}

// RenderXLSX writes a real minimal .xlsx (zip of SpreadsheetML parts).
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
	var sheetXML strings.Builder
	sheetXML.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n")
	sheetXML.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for r, row := range rows {
		fmt.Fprintf(&sheetXML, `<row r="%d">`, r+1)
		for c, val := range row {
			fmt.Fprintf(&sheetXML, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, colName(c), r+1, html.EscapeString(val))
		}
		sheetXML.WriteString(`</row>`)
	}
	sheetXML.WriteString(`</sheetData></worksheet>`)
	parts := []struct{ name, content string }{
		{"[Content_Types].xml", `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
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

var _ = rec.Batch{}

// PolizaRows: type poliza-contpaqi|poliza-aspel. Si falta cuenta, devuelve reporte de faltantes.
func (s ExportService) PolizaRows(ctx context.Context, tenantID, batchID, typ, bankAccount, ivaAccount string) (string, [][]string, error) {
	docs, err := s.Repo.ListDocuments(ctx, tenantID, batchID, "", "")
	if err != nil {
		return "", nil, err
	}
	if bankAccount == "" {
		bankAccount = "102-01-000"
	}
	if ivaAccount == "" {
		ivaAccount = "118-01-000"
	}
	var missing [][]string
	missing = append(missing, []string{"Faltante", "Comprobante", "Emisor", "UUID", "Total", "Qué falta"})
	type entry struct {
		account, ref, concept, cost string
		cargo, abono                int64
	}
	var entries []entry
	var totalCargo, totalAbono int64
	for _, d := range docs {
		if !countsInTotal(d) { // póliza solo con comprobantes que cuentan
			continue
		}
		if d.AccountingAccount == "" {
			missing = append(missing, []string{"Sin cuenta contable", d.FileName, d.IssuerName, d.UUID, shared.Cents(d.TotalCents).String(), "Captura la cuenta contable en el detalle"})
			continue
		}
		expense := d.SubtotalCents - d.DiscountCents + d.NonCreditableIVACents
		concept := d.IssuerName + " " + d.Folio
		ref := d.UUID
		if ref == "" {
			ref = d.Folio
		}
		entries = append(entries, entry{d.AccountingAccount, ref, concept, d.CostCenter, expense, 0})
		if d.CreditableIVACents > 0 {
			entries = append(entries, entry{ivaAccount, ref, "IVA acreditable " + concept, d.CostCenter, d.CreditableIVACents, 0})
		}
		ret := d.RetentionISRCents + d.RetentionIVACents
		entries = append(entries, entry{bankAccount, ref, "Pago " + concept, d.CostCenter, 0, d.TotalCents - ret})
		if ret > 0 {
			entries = append(entries, entry{"213-01-000", ref, "Retenciones por enterar " + concept, d.CostCenter, 0, ret})
		}
	}
	if len(missing) > 1 {
		return "poliza-faltantes", missing, nil
	}
	for _, e := range entries {
		totalCargo += e.cargo
		totalAbono += e.abono
	}
	if totalCargo != totalAbono {
		return "", nil, shared.Validation(fmt.Sprintf("la póliza no cuadra: cargos %s contra abonos %s; revisa clasificación e IVA", shared.Cents(totalCargo), shared.Cents(totalAbono)))
	}
	if typ == "poliza-aspel" {
		rows := [][]string{{"Tipo", "Fecha", "Cuenta", "Referencia", "Concepto", "Centro de costo", "Cargo", "Abono"}}
		for _, e := range entries {
			rows = append(rows, []string{"E", "", e.account, e.ref, e.concept, e.cost, shared.Cents(e.cargo).String(), shared.Cents(e.abono).String()})
		}
		return "poliza-aspel", rows, nil
	}
	rows := [][]string{{"P", "1", "1", "15", "1", "0", "Póliza de egresos Expense Reconciler", "0", "0", "0"}}
	for _, e := range entries {
		rows = append(rows, []string{"M", e.account, e.ref, e.concept, "0", shared.Cents(e.cargo).String(), shared.Cents(e.abono).String(), "0", "0", e.cost})
	}
	return "poliza-contpaqi", rows, nil
}
