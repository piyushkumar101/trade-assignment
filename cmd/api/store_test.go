package main

import "testing"

func TestParseQuantity(t *testing.T) {
	cases := map[string]int64{"1": 1000000, "0.125": 125000, "12.000001": 12000001, "0.000001": 1}
	for in, want := range cases {
		got, err := parseQuantity(in)
		if err != nil || got != want {
			t.Errorf("parseQuantity(%q)=(%d,%v), want %d", in, got, err, want)
		}
	}
}
func TestParseQuantityRejectsInvalid(t *testing.T) {
	for _, in := range []string{"", "-1", "1.0000001", "1.", ".5", "1.2.3", "1x"} {
		if _, err := parseQuantity(in); err == nil {
			t.Errorf("parseQuantity(%q) accepted invalid quantity", in)
		}
	}
}
func TestPaiseINR(t *testing.T) {
	if got := paiseINR(12345); got != "123.45" {
		t.Fatalf("got %s", got)
	}
}
