package shared

import (
	"fmt"
	"strings"
)

// Cents is money in integer cents. No float64 is used for money anywhere.
type Cents int64

func (c Cents) Abs() Cents {
	if c < 0 {
		return -c
	}
	return c
}
func (c Cents) String() string {
	sign := ""
	v := int64(c)
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// ParseDecimal parses "1,234.56", "$1,234.56", "(123.45)", "-123.4", "123".
func ParseDecimal(s string) (Cents, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\u00a0", " "))
	s = strings.TrimPrefix(s, "$")
	s = strings.TrimSpace(s)
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg, s = true, strings.TrimSpace(s[1:len(s)-1])
	}
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, " ", "")
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("monto vacío")
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("monto inválido %q", s)
	}
	var whole int64
	for _, ch := range parts[0] {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("monto inválido %q", s)
		}
		whole = whole*10 + int64(ch-'0')
	}
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	for _, ch := range frac {
		if ch < '0' || ch > '9' {
			return 0, fmt.Errorf("monto inválido %q", s)
		}
	}
	// round half up beyond 2 decimals using digit inspection
	var cents int64
	if len(frac) >= 1 {
		cents += int64(frac[0]-'0') * 10
	}
	if len(frac) >= 2 {
		cents += int64(frac[1] - '0')
	}
	if len(frac) >= 3 && frac[2] >= '5' {
		cents++
		if cents == 100 {
			whole++
			cents = 0
		}
	}
	total := whole*100 + cents
	if neg {
		total = -total
	}
	return Cents(total), nil
}
