package shared

import "strings"

// CleanText deja un campo de texto importado/extraído (IA, XML, PDF, CSV)
// seguro para guardar, mostrar y auditar: quita controles C0/C1 (incluido
// CRLF, que forjaría líneas de log/auditoría), DEL, BOM y controles
// bidireccionales (suplantación visual del emisor/folio), colapsa espacios
// y acota a maxRunes. El documento original en custodia no se toca: esto
// solo limpia el dato extraído, nunca el archivo.
func CleanText(s string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 500
	}
	var b strings.Builder
	runes := 0
	lastSpace := true // recorta también el espacio inicial
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == '\ufeff' ||
			(r >= '\u202a' && r <= '\u202e') || (r >= '\u2066' && r <= '\u2069') {
			r = ' '
		}
		if r == ' ' || r == '\u00a0' {
			if lastSpace {
				continue
			}
			lastSpace = true
		} else {
			lastSpace = false
		}
		if runes >= maxRunes {
			break
		}
		b.WriteRune(r)
		runes++
	}
	return strings.TrimSpace(b.String())
}

// SanitizeForLog: una sola línea física por evento. CRLF y demás controles
// de un nombre de archivo, motivo o error no deben forjar la siguiente
// línea del log (log injection) ni inflarlo sin tope.
func SanitizeForLog(s string) string {
	return CleanText(s, 1000)
}
