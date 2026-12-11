package main

import (
	"math"
	"testing"
)

func TestMinorUnitConversion(t *testing.T) {
	tests := []struct {
		name string
		in float64
		want int64
	}{
		{name: "whole shilling", in: 125, want: 12500},
		{name: "fractional shilling", in: 12.34, want: 1234},
		{name: "half cent rounds up", in: 1.005, want: 101},
		{name: "negative half cent rounds away from zero", in: -1.005, want: -101},
		{name: "zero", in: 0, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := toMinorUnits(tt.in)
			if err != nil {
				t.Fatalf("toMinorUnits(%v): %v", tt.in, err)
			}
			if got != tt.want {
				t.Fatalf("toMinorUnits(%v) = %d, want %d", tt.in, got, tt.want)
			}
			if back := fromMinorUnits(got); math.Abs(back-float64(tt.want)/100) > 1e-9 {
				t.Fatalf("round trip = %.8f", back)
			}
		})
	}
}

func TestMinorUnitConversionRejectsNonFiniteAndOverflow(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e300, -1e300} {
		if _, err := toMinorUnits(value); err == nil {
			t.Errorf("toMinorUnits(%v) unexpectedly succeeded", value)
		}
	}
}

func TestSubCentPrecision(t *testing.T) {
	for _, value := range []float64{1.001, 0.005, 12.345} {
		if !hasSubCentPrecision(value) {
			t.Errorf("%v should be rejected as sub-cent precision", value)
		}
	}
	for _, value := range []float64{0, 1, 1.01, 12.34, 1000.99} {
		if hasSubCentPrecision(value) {
			t.Errorf("%v should be accepted at cent precision", value)
		}
	}
}

func TestValidateLoanMoneyRejectsCorruptPersistedAmounts(t *testing.T) {
	tests := []struct {
		name string
		loan Loan
	}{
		{name: "negative principal", loan: Loan{Principal: -1}},
		{name: "infinite writeoff", loan: Loan{WriteOffAmount: math.Inf(1)}},
		{name: "invalid schedule amount", loan: Loan{Schedule: []Installment{{Number: 1, PenaltyAccrued: math.NaN()}}}},
		{name: "negative repayment", loan: Loan{Repayments: []Repayment{{Amount: -0.01}}}},
		{name: "overflowing allocation", loan: Loan{Repayments: []Repayment{{Amount: 1, Allocations: []Allocation{{Principal: 1e300}}}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateLoanMoney(&tt.loan); err == nil {
				t.Fatal("expected invalid persisted monetary data to be rejected")
			}
		})
	}
}

func TestValidateLoanMoneyAcceptsCentPrecisionValues(t *testing.T) {
	loan := Loan{
		Principal: 100.01,
		Schedule: []Installment{{Principal: 100.01, Total: 105.55, Interest: 5.54, Outstanding: 105.55}},
		Repayments: []Repayment{{Amount: 5.55, Allocations: []Allocation{{Principal: 0.01, Interest: 5.54}}}},
	}
	if err := validateLoanMoney(&loan); err != nil {
		t.Fatalf("valid cent amounts rejected: %v", err)
	}
}

func TestValidateLoanMoneyRejectsSubCentPersistedValues(t *testing.T) {
	loan := Loan{Principal: 10.001}
	if err := validateLoanMoney(&loan); err == nil {
		t.Fatal("expected sub-cent principal to be rejected")
	}
	loan = Loan{Principal: 10, Schedule: []Installment{{Principal: 10, Interest: 0.001}}}
	if err := validateLoanMoney(&loan); err == nil {
		t.Fatal("expected sub-cent schedule interest to be rejected")
	}
}
