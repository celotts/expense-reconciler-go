package reconciliation_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"expense-reconciler-go/internal/domain/reconciliation"
)

func findingsStrPtr(s string) *string { return &s }

// Documento completo y válido: MXN, CFDI vigente, PUE, total positivo.
func findingsTestDoc(issuedAt string) reconciliation.Document {
	return reconciliation.Document{
		ID:            "doc-1",
		Status:        "validado",
		IssuedAt:      findingsStrPtr(issuedAt),
		TotalCents:    11600,
		Currency:      "MXN",
		PaymentMethod: "PUE",
		CFDIStatus:    "vigente",
	}
}

func findingsTestBatch() *reconciliation.Batch {
	return &reconciliation.Batch{ID: "batch-1", Folio: "LOTE-2026-12", PeriodYear: 2026, PeriodMonth: 12}
}

func findingCodes(findings []reconciliation.Finding) []string {
	codes := []string{}
	for _, f := range findings {
		codes = append(codes, f.Code)
	}
	return codes
}

func TestEvaluateFindings(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	originalID := "doc-original"

	tests := []struct {
		name   string
		issued string
		mutate func(d *reconciliation.Document)
		now    time.Time
		want   []string
	}{
		{
			name:   "mismo mes sin hallazgos",
			issued: "2026-12-10",
			want:   []string{},
		},
		{
			name:   "septiembre en lote de diciembre es extemporaneo",
			issued: "2026-09-15",
			want:   []string{"EXTEMPORANEO"},
		},
		{
			name:   "enero siguiente en lote de diciembre es periodo posterior",
			issued: "2027-01-05",
			now:    time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC),
			want:   []string{"PERIODO_POSTERIOR"},
		},
		{
			name:   "ejercicio anterior solo emite ese error",
			issued: "2025-12-10",
			want:   []string{"EJERCICIO_ANTERIOR"},
		},
		{
			name:   "fecha futura",
			issued: "2026-12-20",
			want:   []string{"FECHA_FUTURA"},
		},
		{
			name:   "sin fecha",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.IssuedAt = nil },
			want:   []string{"SIN_FECHA"},
		},
		{
			name:   "fecha invalida",
			issued: "17/12/2026",
			want:   []string{"FECHA_INVALIDA"},
		},
		{
			name:   "duplicado",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) {
				d.Status = "duplicado"
				d.DuplicateOf = &originalID
			},
			want: []string{"DUPLICADO"},
		},
		{
			name:   "cfdi cancelado",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.CFDIStatus = "cancelado" },
			want:   []string{"CFDI_CANCELADO"},
		},
		{
			name:   "monto cero",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.TotalCents = 0 },
			want:   []string{"MONTO_CERO"},
		},
		{
			name:   "monto negativo",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.TotalCents = -100 },
			want:   []string{"MONTO_INVALIDO"},
		},
		{
			name:   "moneda USD",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.Currency = "USD" },
			want:   []string{"MONEDA_DISTINTA"},
		},
		{
			name:   "PPD sin complemento",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.PaymentMethod = "PPD" },
			want:   []string{"PPD_SIN_COMPLEMENTO"},
		},
		{
			name:   "PPD con complemento sin hallazgos",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) {
				d.PaymentMethod = "PPD"
				d.HasPaymentComplement = true
			},
			want: []string{},
		},
		{
			name:   "falta complemento marcado",
			issued: "2026-12-10",
			mutate: func(d *reconciliation.Document) { d.MissingComplement = true },
			want:   []string{"PPD_SIN_COMPLEMENTO"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc := findingsTestDoc(tt.issued)
			if tt.mutate != nil {
				tt.mutate(&doc)
			}
			at := now
			if !tt.now.IsZero() {
				at = tt.now
			}
			findings := reconciliation.EvaluateFindings(doc, findingsTestBatch(), at)
			if got := findingCodes(findings); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("codigos = %v, quiero %v (hallazgos: %+v)", got, tt.want, findings)
			}
			for _, f := range findings {
				if f.Severity != "error" && f.Severity != "advertencia" && f.Severity != "info" {
					t.Errorf("%s: severidad invalida %q", f.Code, f.Severity)
				}
				if f.Message == "" || f.Action == "" {
					t.Errorf("%s: mensaje o accion vacios: %+v", f.Code, f)
				}
			}
		})
	}
}

func TestEvaluateFindingsExtemporaneoDetalle(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	findings := reconciliation.EvaluateFindings(findingsTestDoc("2026-09-15"), findingsTestBatch(), now)
	if len(findings) != 1 {
		t.Fatalf("hallazgos = %+v, quiero 1", findings)
	}
	f := findings[0]
	if f.Code != "EXTEMPORANEO" || f.Severity != "advertencia" {
		t.Fatalf("hallazgo = %+v", f)
	}
	if f.DocumentPeriod != "2026-09" || f.ProcessingPeriod != "2026-12" {
		t.Fatalf("periodos = %q / %q, quiero 2026-09 / 2026-12", f.DocumentPeriod, f.ProcessingPeriod)
	}
	if !strings.Contains(f.Message, "septiembre 2026") || !strings.Contains(f.Message, "diciembre 2026") {
		t.Fatalf("mensaje sin meses en espanol: %q", f.Message)
	}
}

func TestEvaluateFindingsDuplicadoDetalle(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	doc := findingsTestDoc("2026-12-10")
	doc.DuplicateOf = findingsStrPtr("doc-original")
	findings := reconciliation.EvaluateFindings(doc, findingsTestBatch(), now)
	if len(findings) != 1 || findings[0].Code != "DUPLICADO" || findings[0].Severity != "error" {
		t.Fatalf("hallazgos = %+v", findings)
	}
	if findings[0].DuplicateOf != "doc-original" {
		t.Fatalf("duplicate_of = %q, quiero doc-original", findings[0].DuplicateOf)
	}
}

func TestPeriodHelpers(t *testing.T) {
	if got := reconciliation.PeriodCode(2026, 9); got != "2026-09" {
		t.Fatalf("PeriodCode(2026, 9) = %q, quiero 2026-09", got)
	}
	if got := reconciliation.PeriodLabel(2026, 9); got != "septiembre 2026" {
		t.Fatalf("PeriodLabel(2026, 9) = %q, quiero septiembre 2026", got)
	}
	if reconciliation.PeriodCode(2026, 13) != "" || reconciliation.PeriodLabel(2026, 0) != "" || reconciliation.PeriodCode(0, 9) != "" {
		t.Fatal("periodo invalido debe devolver cadena vacia")
	}

	year, month, ok := reconciliation.DocumentPeriod(findingsTestDoc("2026-09-15"))
	if !ok || year != 2026 || month != 9 {
		t.Fatalf("DocumentPeriod = %d, %d, %v; quiero 2026, 9, true", year, month, ok)
	}
	if _, _, ok := reconciliation.DocumentPeriod(reconciliation.Document{}); ok {
		t.Fatal("sin fecha DocumentPeriod debe dar ok=false")
	}
}

func TestIsExtemporaneous(t *testing.T) {
	batch := findingsTestBatch()
	if !reconciliation.IsExtemporaneous(findingsTestDoc("2026-09-15"), batch) {
		t.Fatal("septiembre en lote de diciembre debe ser extemporaneo")
	}
	if !reconciliation.IsExtemporaneous(findingsTestDoc("2025-12-10"), batch) {
		t.Fatal("ejercicio anterior debe ser extemporaneo")
	}
	if reconciliation.IsExtemporaneous(findingsTestDoc("2026-12-10"), batch) {
		t.Fatal("mismo mes no es extemporaneo")
	}
	if reconciliation.IsExtemporaneous(findingsTestDoc("2027-01-05"), batch) {
		t.Fatal("periodo posterior no es extemporaneo")
	}
	if reconciliation.IsExtemporaneous(reconciliation.Document{}, batch) {
		t.Fatal("sin fecha no es extemporaneo")
	}
	if reconciliation.IsExtemporaneous(findingsTestDoc("2026-09-15"), nil) {
		t.Fatal("sin lote no es extemporaneo")
	}
}
