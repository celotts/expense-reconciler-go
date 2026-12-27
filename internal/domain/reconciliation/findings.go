package reconciliation

import (
	"fmt"
	"strings"
	"time"
)

// Finding es un hallazgo de revisión de un comprobante. No se persiste:
// se calcula al leer el documento para explicar, en español sencillo,
// qué pasó y qué hay que hacer.
//
// Severity solo puede ser "error", "advertencia" o "info".
// DocumentPeriod y ProcessingPeriod van en formato "2026-09" (periodo del
// documento y periodo del lote donde se está procesando). DuplicateOf es el
// id del comprobante original cuando este es duplicado;
// DuplicateBatchFolio y DuplicatePeriod quedan vacíos aquí porque esta
// función pura no recibe el documento original: quien tenga ese dato puede
// llenarlos después.
type Finding struct {
	Code                string `json:"code"`
	Severity            string `json:"severity"`
	Message             string `json:"message"`
	Action              string `json:"action"`
	DocumentPeriod      string `json:"document_period,omitempty"`
	ProcessingPeriod    string `json:"processing_period,omitempty"`
	DuplicateOf         string `json:"duplicate_of,omitempty"`
	DuplicateBatchFolio string `json:"duplicate_batch_folio,omitempty"`
	DuplicatePeriod     string `json:"duplicate_period,omitempty"`
}

var monthNamesES = []string{
	"enero", "febrero", "marzo", "abril", "mayo", "junio",
	"julio", "agosto", "septiembre", "octubre", "noviembre", "diciembre",
}

func validPeriod(year, month int) bool {
	return year > 0 && month >= 1 && month <= 12
}

// PeriodCode devuelve el periodo en formato "2026-09".
// Si el año o el mes no son válidos devuelve "".
func PeriodCode(year, month int) string {
	if !validPeriod(year, month) {
		return ""
	}
	return fmt.Sprintf("%04d-%02d", year, month)
}

// PeriodLabel devuelve el periodo en español, por ejemplo "septiembre 2026".
// Si el año o el mes no son válidos devuelve "".
func PeriodLabel(year, month int) string {
	if !validPeriod(year, month) {
		return ""
	}
	return fmt.Sprintf("%s %d", monthNamesES[month-1], year)
}

// DocumentPeriod devuelve el año y el mes de la fecha del comprobante
// (IssuedAt, formato 2006-01-02). ok es false si no hay fecha o no se
// puede leer con ese formato.
func DocumentPeriod(d Document) (year, month int, ok bool) {
	issued, parsed := parseIssuedAt(d)
	if !parsed {
		return 0, 0, false
	}
	return issued.Year(), int(issued.Month()), true
}

func parseIssuedAt(d Document) (time.Time, bool) {
	if d.IssuedAt == nil {
		return time.Time{}, false
	}
	raw := strings.TrimSpace(*d.IssuedAt)
	if raw == "" {
		return time.Time{}, false
	}
	issued, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, false
	}
	return issued, true
}

func periodIndex(year, month int) int {
	return year*12 + month
}

// IsExtemporaneous indica si el periodo del documento es anterior al
// periodo del lote (incluye documentos de un ejercicio anterior).
// Sin lote, sin periodo de lote válido o sin fecha válida devuelve false.
func IsExtemporaneous(d Document, batch *Batch) bool {
	if batch == nil || !validPeriod(batch.PeriodYear, batch.PeriodMonth) {
		return false
	}
	year, month, ok := DocumentPeriod(d)
	if !ok {
		return false
	}
	return periodIndex(year, month) < periodIndex(batch.PeriodYear, batch.PeriodMonth)
}

// EvaluateFindings revisa un comprobante contra el lote donde se procesa y
// devuelve sus hallazgos en un orden fijo. Es una función pura: no lee ni
// escribe nada fuera de sus argumentos. Sin hallazgos devuelve nil.
//
// Decisiones para no duplicar avisos:
//   - Un documento de un año anterior al del lote emite solo
//     EJERCICIO_ANTERIOR (error), no también EXTEMPORANEO.
//   - Una fecha futura emite solo FECHA_FUTURA; no se compara además
//     contra el periodo del lote (por eso PERIODO_POSTERIOR es solo para
//     fechas que no son futuras).
func EvaluateFindings(d Document, batch *Batch, now time.Time) []Finding {
	var out []Finding

	docYear, docMonth, docPeriodOK := DocumentPeriod(d)
	documentPeriod := ""
	if docPeriodOK {
		documentPeriod = PeriodCode(docYear, docMonth)
	}
	processingPeriod := ""
	batchPeriodOK := batch != nil && validPeriod(batch.PeriodYear, batch.PeriodMonth)
	if batchPeriodOK {
		processingPeriod = PeriodCode(batch.PeriodYear, batch.PeriodMonth)
	}

	add := func(f Finding) {
		if f.DocumentPeriod == "" {
			f.DocumentPeriod = documentPeriod
		}
		if f.ProcessingPeriod == "" {
			f.ProcessingPeriod = processingPeriod
		}
		out = append(out, f)
	}

	// Duplicado.
	duplicateOf := ""
	if d.DuplicateOf != nil {
		duplicateOf = strings.TrimSpace(*d.DuplicateOf)
	}
	if strings.EqualFold(strings.TrimSpace(d.Status), "duplicado") || d.DuplicateOf != nil {
		add(Finding{
			Code:        "DUPLICADO",
			Severity:    "error",
			Message:     "Este comprobante ya está capturado: es un duplicado de otro comprobante.",
			Action:      "No lo cuentes dos veces. Revisa el comprobante original y deja este fuera de la conciliación.",
			DuplicateOf: duplicateOf,
		})
	}

	// Fecha del documento.
	future := false
	if d.IssuedAt == nil || strings.TrimSpace(*d.IssuedAt) == "" {
		add(Finding{
			Code:     "SIN_FECHA",
			Severity: "error",
			Message:  "El comprobante no tiene fecha.",
			Action:   "Captura la fecha impresa en el comprobante para poder ubicarlo en su periodo.",
		})
	} else if issued, parsed := parseIssuedAt(d); !parsed {
		add(Finding{
			Code:     "FECHA_INVALIDA",
			Severity: "error",
			Message:  fmt.Sprintf("La fecha capturada (%s) no se puede leer.", strings.TrimSpace(*d.IssuedAt)),
			Action:   "Corrige la fecha con el formato año-mes-día, por ejemplo 2026-09-15, según lo impreso en el comprobante.",
		})
	} else {
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		if issued.After(today) {
			future = true
			add(Finding{
				Code:     "FECHA_FUTURA",
				Severity: "error",
				Message:  fmt.Sprintf("La fecha del comprobante (%s) es posterior a hoy.", issued.Format("2006-01-02")),
				Action:   "Revisa la fecha impresa: si está mal capturada, corrígela; si el comprobante es de una fecha futura, no debe entrar todavía.",
			})
		}
	}

	// Periodo del documento contra periodo del lote.
	if docPeriodOK && batchPeriodOK && !future {
		docLabel := PeriodLabel(docYear, docMonth)
		batchLabel := PeriodLabel(batch.PeriodYear, batch.PeriodMonth)
		switch {
		case docYear < batch.PeriodYear:
			// Solo EJERCICIO_ANTERIOR, sin EXTEMPORANEO, para no duplicar el aviso.
			add(Finding{
				Code:     "EJERCICIO_ANTERIOR",
				Severity: "error",
				Message:  fmt.Sprintf("El comprobante es de %s, de un ejercicio anterior al lote de %s.", docLabel, batchLabel),
				Action:   "No lo metas en este lote sin autorización del contador: un gasto de otro ejercicio puede ya no ser deducible. Muévelo al lote que le corresponde o pide que lo autoricen por escrito.",
			})
		case periodIndex(docYear, docMonth) < periodIndex(batch.PeriodYear, batch.PeriodMonth):
			add(Finding{
				Code:     "EXTEMPORANEO",
				Severity: "advertencia",
				Message:  fmt.Sprintf("El comprobante es de %s y se está procesando en el lote de %s: llegó extemporáneo.", docLabel, batchLabel),
				Action:   "Confirma con el contador si se registra en este lote o en el de " + docLabel + ", y deja anotado el motivo del atraso.",
			})
		case periodIndex(docYear, docMonth) > periodIndex(batch.PeriodYear, batch.PeriodMonth):
			add(Finding{
				Code:     "PERIODO_POSTERIOR",
				Severity: "advertencia",
				Message:  fmt.Sprintf("El comprobante es de %s, un periodo posterior al lote de %s.", docLabel, batchLabel),
				Action:   "Muévelo al lote de " + docLabel + " para que quede en su periodo.",
			})
		}
	}

	// CFDI cancelado / no encontrado ante el SAT. El documento sigue
	// visible con este hallazgo, pero no cuenta en totales, conciliación,
	// exportación contable ni póliza (CountsInTotal).
	switch NormalizeCFDIStatus(d.CFDIStatus, d.UUID) {
	case CFDIStatusCancelado:
		add(Finding{
			Code:     "CFDI_CANCELADO",
			Severity: "error",
			Message:  "El CFDI está cancelado ante el SAT: queda visible, pero fuera de totales, conciliación, exportación contable y póliza.",
			Action:   "Pide al proveedor que lo reexpida vigente; un CFDI cancelado no comprueba el gasto ni acredita IVA. Si ya estaba conciliado, desvincula el movimiento.",
		})
	case CFDIStatusNoEncontrado:
		add(Finding{
			Code:     "CFDI_NO_ENCONTRADO",
			Severity: "error",
			Message:  "El SAT no encontró este CFDI con los datos capturados.",
			Action:   "Revisa UUID, RFC emisor/receptor y total contra el XML original; sin CFDI localizado no se acredita IVA.",
		})
	}

	// Desglose IVA/IEPS: si viene separado, debe sumar el total de
	// impuestos. El IEPS nunca es IVA acreditable.
	if (d.IVACents > 0 || d.IEPSCents > 0) && d.IVACents+d.IEPSCents != d.TaxCents {
		add(Finding{
			Code:     "IMPUESTOS_NO_CUADRAN",
			Severity: "error",
			Message:  "El IVA y el IEPS desglosados no suman el total de impuestos del comprobante.",
			Action:   "Revisa el desglose contra el comprobante original: IVA e IEPS van separados y solo el IVA puede acreditarse.",
		})
	}

	// Monto.
	switch {
	case d.TotalCents < 0:
		add(Finding{
			Code:     "MONTO_INVALIDO",
			Severity: "error",
			Message:  "El total del comprobante es negativo.",
			Action:   "Revisa la captura contra el total impreso y corrige el monto.",
		})
	case d.TotalCents == 0:
		add(Finding{
			Code:     "MONTO_CERO",
			Severity: "error",
			Message:  "El total del comprobante es cero.",
			Action:   "Revisa la captura contra el total impreso y captura el monto correcto.",
		})
	}

	// Moneda.
	currency := strings.ToUpper(strings.TrimSpace(d.Currency))
	if currency != "" && currency != "MXN" {
		add(Finding{
			Code:     "MONEDA_DISTINTA",
			Severity: "advertencia",
			Message:  fmt.Sprintf("El comprobante está en %s, no en pesos (MXN).", currency),
			Action:   "Captura el tipo de cambio del día de la operación y confirma el equivalente en pesos con el contador.",
		})
	}

	// Origen del dinero / fondos: el motivo lo decidió el backend al
	// guardar; aquí solo se estructura para el modal.
	if strings.Contains(d.ReviewReason, "Sin fondos suficientes") || strings.Contains(d.ReviewReason, "origen del dinero") || strings.Contains(d.ReviewReason, "El origen «") {
		add(Finding{
			Code:     "SIN_FONDOS_FUENTE",
			Severity: "error",
			Message:  d.ReviewReason,
			Action:   "No se aprueba en silencio: repone la caja, autoriza el excedente, paga la tarjeta o cambia el origen del dinero y vuelve a guardar.",
		})
	}

	// PPD sin complemento de pago: el IVA queda por acreditar, no
	// acreditado ni como gasto definitivo.
	if d.MissingComplement || d.IsPPDWithoutREP() {
		action := "Pide al proveedor el complemento de pago (REP) cuando se pague; sin él, el IVA queda por acreditar y no se acredita todavía."
		if d.PendingCreditableIVACents > 0 {
			action = fmt.Sprintf("Pide al proveedor el complemento de pago (REP) cuando se pague; el IVA por acreditar es de $%d.%02d y no se acredita hasta tener el REP.", d.PendingCreditableIVACents/100, d.PendingCreditableIVACents%100)
		}
		add(Finding{
			Code:     "PPD_SIN_COMPLEMENTO",
			Severity: "advertencia",
			Message:  "La factura es PPD (pago en parcialidades o diferido) y falta su complemento de pago.",
			Action:   action,
		})
	}

	return out
}
