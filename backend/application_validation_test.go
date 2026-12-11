package main

import (
	"math"
	"testing"
	"time"
)

func TestValidateLoanApplicationTerms(t *testing.T) {
	valid := []struct {
		name string
		principal, annualRate, penaltyRate, penaltyCap float64
		term int
		frequency, method string
	}{
		{"valid defaults", 1000, 12, 0.1, 50, 12, "monthly", "reducing"},
		{"zero interest", 1000, 0, 0, 0, 1, "weekly", "flat"},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateLoanApplicationTerms(tc.principal, tc.annualRate, tc.penaltyRate, tc.penaltyCap, tc.term, tc.frequency, tc.method); err != nil {
				t.Fatalf("valid terms rejected: %v", err)
			}
		})
	}

	invalid := []struct {
		name string
		principal, annualRate, penaltyRate, penaltyCap float64
		term int
		frequency, method string
	}{
		{"NaN principal", math.NaN(), 12, 0.1, 50, 12, "monthly", "reducing"},
		{"infinite principal", math.Inf(1), 12, 0.1, 50, 12, "monthly", "reducing"},
		{"sub-cent principal", 10.001, 12, 0.1, 50, 12, "monthly", "reducing"},
		{"NaN annual rate", 1000, math.NaN(), 0.1, 50, 12, "monthly", "reducing"},
		{"infinite annual rate", 1000, math.Inf(1), 0.1, 50, 12, "monthly", "reducing"},
		{"NaN penalty rate", 1000, 12, math.NaN(), 50, 12, "monthly", "reducing"},
		{"infinite penalty cap", 1000, 12, 0.1, math.Inf(1), 12, "monthly", "reducing"},
		{"invalid term", 1000, 12, 0.1, 50, 121, "monthly", "reducing"},
		{"invalid frequency", 1000, 12, 0.1, 50, 12, "quarterly", "reducing"},
		{"invalid method", 1000, 12, 0.1, 50, 12, "monthly", "compound"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateLoanApplicationTerms(tc.principal, tc.annualRate, tc.penaltyRate, tc.penaltyCap, tc.term, tc.frequency, tc.method); err == nil {
				t.Fatal("invalid loan terms were accepted")
			}
		})
	}
}

func TestRebuildRejectsLoanWithoutDisbursementDate(t *testing.T) {
	loan := &Loan{ID: "L-guard", Schedule: []Installment{{Number: 1, Principal: 100}}}
	if err := rebuild(loan); err == nil {
		t.Fatal("rebuild accepted a loan without a disbursement date")
	}
	if loan.Schedule[0].Principal != 100 {
		t.Fatal("failed rebuild mutated the loan schedule")
	}
}

func TestRebuildRejectsNilLoan(t *testing.T) {
	if err := rebuild(nil); err == nil {
		t.Fatal("rebuild accepted a nil loan")
	}
}

func TestRebuildStillReplaysDisbursedLoan(t *testing.T) {
	disbursed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	loan := &Loan{
		ID: "L-replay", Status: StatusActive, Principal: 100,
		DisbursedAt: &disbursed,
		Schedule: []Installment{{Number: 1, DueDate: disbursed.AddDate(0, 1, 0), Principal: 100, Total: 100}},
	}
	if err := rebuild(loan); err != nil {
		t.Fatalf("valid rebuild failed: %v", err)
	}
}
