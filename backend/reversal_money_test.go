package main

import (
	"testing"
	"time"
)

func TestRebuildReplaysOnlyNonReversedRepaymentsInCents(t *testing.T) {
	disbursed := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	due := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	paidAt1 := time.Date(2026, 1, 10, 0, 0, 0, 0, time.UTC)
	paidAt2 := time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC)
	originalAllocation := []Allocation{{Installment: 1, Principal: 30}}
	l := &Loan{
		Principal: 100,
		Status: StatusActive,
		DisbursedAt: &disbursed,
		Schedule: []Installment{{
			Number: 1, DueDate: due, Principal: 100, Total: 100,
			Outstanding: 50, PaidPrincipal: 50, LastAccrual: due,
		}},
		Repayments: []Repayment{
			{ID: "R-1", Amount: 30, PaidAt: paidAt1, Allocations: originalAllocation, Reversed: true},
			{ID: "R-2", Amount: 20, PaidAt: paidAt2, Allocations: []Allocation{{Installment: 1, Principal: 20}}},
		},
	}

	rebuild(l)

	if l.Schedule[0].PaidPrincipal != 20 {
		t.Fatalf("paid principal = %.2f, want 20.00", l.Schedule[0].PaidPrincipal)
	}
	if l.Schedule[0].Outstanding != 80 {
		t.Fatalf("outstanding = %.2f, want 80.00", l.Schedule[0].Outstanding)
	}
	if len(l.Repayments[0].Allocations) != 1 || l.Repayments[0].Allocations[0].Principal != 30 {
		t.Fatalf("reversed repayment allocations should remain as audit history: %+v", l.Repayments[0].Allocations)
	}
	if len(l.Repayments[1].Allocations) != 1 || l.Repayments[1].Allocations[0].Principal != 20 {
		t.Fatalf("active repayment should be replayed accurately: %+v", l.Repayments[1].Allocations)
	}
}
