package main

import (
	"testing"
	"time"
)

func TestTrackAggregatesMoneyInExactCents(t *testing.T) {
	due := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	loan := &Loan{
		ID: "L-1", Status: StatusActive, Principal: 10.01,
		Schedule: []Installment{
			{Number: 1, DueDate: due, Principal: 5.01, Interest: 0.11, PaidPrincipal: 1.01, PaidInterest: 0.01, PenaltyAccrued: 0.05, PenaltyPaid: 0.02, Status: "overdue", DaysOverdue: 2},
			{Number: 2, DueDate: due.AddDate(0, 1, 0), Principal: 5.00, Interest: 0.09, Status: "pending"},
		},
		Repayments: []Repayment{
			{Amount: 1.02, PaidAt: due.AddDate(0, 0, 1)},
			{Amount: 9.99, Reversed: true, PaidAt: due.AddDate(0, 0, 2)},
		},
	}
	got := track(loan, due.AddDate(0, 0, 3))
	if got.TotalScheduled != 10.21 {
		t.Fatalf("total scheduled = %.2f, want 10.21", got.TotalScheduled)
	}
	if got.PrincipalOutstanding != 9.00 {
		t.Fatalf("principal outstanding = %.2f, want 9.00", got.PrincipalOutstanding)
	}
	if got.InterestOutstanding != 0.19 {
		t.Fatalf("interest outstanding = %.2f, want 0.19", got.InterestOutstanding)
	}
	if got.PenaltyOutstanding != 0.03 {
		t.Fatalf("penalty outstanding = %.2f, want 0.03", got.PenaltyOutstanding)
	}
	if got.TotalOutstanding != 9.22 {
		t.Fatalf("total outstanding = %.2f, want 9.22", got.TotalOutstanding)
	}
	if got.ArrearsAmount != 4.10 {
		t.Fatalf("arrears = %.2f, want 4.10", got.ArrearsAmount)
	}
	if got.TotalPaid != 1.02 {
		t.Fatalf("total paid = %.2f, want 1.02 (reversed payment excluded)", got.TotalPaid)
	}
	if got.OverdueInstallments != 1 || got.MaxDaysOverdue != 3 {
		t.Fatalf("overdue metrics = %d / %d, want 1 / 3", got.OverdueInstallments, got.MaxDaysOverdue)
	}
}
