package shared_test

import (
	"testing"

	"expense-reconciler-go/internal/domain/shared"
)

func TestParseDecimal(t *testing.T) {
	cases := map[string]shared.Cents{"1,234.56": 123456, "$10": 1000, "(5.5)": -550, "-0.01": -1, "10.005": 1001, "0": 0}
	for in, want := range cases {
		got, err := shared.ParseDecimal(in)
		if err != nil || got != want {
			t.Errorf("%q = %v,%v want %v", in, got, err, want)
		}
	}
	if _, err := shared.ParseDecimal("abc"); err == nil {
		t.Fatal("expected error")
	}
	if shared.Cents(-12345).String() != "-123.45" {
		t.Fatal("string")
	}
}
