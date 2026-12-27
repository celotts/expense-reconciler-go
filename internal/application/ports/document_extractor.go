package ports

import "context"

// Extracted holds fields an extractor could actually read. Empty/zero means
// "not read" — extractors must never invent values.
//
// IVACents/IEPSCents son el desglose leído (no el total de impuestos):
// TaxCents puede incluir IVA+IEPS y nunca debe acreditarse completo como
// IVA. Document/repo/migración 000018 ya persisten IVACents/IEPSCents,
// CFDIType, RelatedUUIDs, Provenance y RawSnapshot: la ingesta los copia
// tal cual y el servidor recalcula acreditable/por acreditar/no.
type Extracted struct {
	Kind              string
	IssuerRFC         string
	IssuerName        string
	ReceiverRFC       string
	Folio             string
	UUID              string
	IssuedAt          string // YYYY-MM-DD or ""
	SubtotalCents     int64
	TaxCents          int64
	DiscountCents     int64
	TotalCents        int64
	Currency          string
	Description       string
	PaymentForm       string
	PaymentMethod     string
	CFDIUse           string
	RetentionISRCents int64
	RetentionIVACents int64
	IVACents          int64
	IEPSCents         int64
	IssuerRegimen     string
	// CFDI: TipoDeComprobante (I|E|P|N|T), relacionados y evidencia
	// estructural. SealPresent solo dice que Sello/Certificado y sellos
	// del timbre vienen con formato plausible; NO es verificación
	// criptográfica de cadena original ni consulta SAT.
	CFDIType     string
	RelationType string
	RelatedUUIDs []string
	SealPresent  bool
	// SealStatus/SealMessage: verificación criptográfica del sello del
	// emisor (cadena original + certificado), no solo presencia.
	SealStatus      string
	SealMessage     string
	StructureIssues []string
	// Procedencia de la lectura y foto de los valores crudos tal como
	// los devolvió la fuente (IA/PDF/XML), antes de cualquier ajuste
	// de <=1 centavo. AdjustedCents es el ajuste total aplicado.
	Provenance    string
	RawSnapshot   string
	AdjustedCents int64
	Pending       bool // true when a human must capture/confirm the data
	Reason        string
}

type DocumentExtractor interface {
	Extract(ctx context.Context, fileName, mime string, data []byte) (*Extracted, error)
}
