package main

import (
	"testing"
	"time"
)

func TestAllocateUsesIntegerCentsAndPreservesPriority(t *testing.T) {
	l := &Loan{Schedule: []Installment{
		{Number: 1, Principal: 10, Interest: 2, PenaltyAccrued: 1.01},
		{Number: 2, Principal: 20, Interest: 3, PenaltyAccrued: 0},
	}}
	got := allocate(l, 4.02)
	if len(got) != 1 {
		t.Fatalf("got %d allocations, want 1", len(got))
	}
	if got[0].Penalty != 1.01 || got[0].Interest != 2 || got[0].Principal != 1.01 {
		t.Fatalf("allocation priority/amount mismatch: %+v", got[0])
	}
	if l.Schedule[0].PenaltyPaid != 1.01 || l.Schedule[0].PaidInterest != 2 || l.Schedule[0].PaidPrincipal != 1.01 {
		t.Fatalf("schedule paid amounts mismatch: %+v", l.Schedule[0])
	}
}

func TestAllocateCarriesRemainingCentsToNextInstallment(t *testing.T) {
	l := &Loan{Schedule: []Installment{
		{Number: 1, DueDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Principal: 1.00},
		{Number: 2, Principal: 2.00},
	}}
	got := allocate(l, 1.01)
	if len(got) != 2 {
		t.Fatalf("got %d allocations, want 2", len(got))
	}
	if got[0].Principal != 1.00 || got[1].Principal != 0.01 {
		t.Fatalf("expected 1.00 then 0.01 allocation, got %+v", got)
	}
}

func TestAllocateRejectsInvalidMoney(t *testing.T) {
	l := &Loan{Schedule: []Installment{{Number: 1, Principal: 10}}}
	if got := allocate(l, 0.001); len(got) != 0 {
		t.Fatalf("sub-cent allocation should not be applied: %+v", got)
	}
}
