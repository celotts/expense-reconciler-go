package ports

import "context"

// Extracted holds fields an extractor could actually read. Empty/zero means
// "not read" — extractors must never invent values.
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
	Pending           bool // true when a human must capture the data
	Reason            string
}

type DocumentExtractor interface {
	Extract(ctx context.Context, fileName, mime string, data []byte) (*Extracted, error)
}
