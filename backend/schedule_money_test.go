package main

import (
	"testing"
	"time"
)

func TestBuildScheduleKeepsPrincipalInExactCents(t *testing.T) {
	for _, method := range []string{"flat", "reducing"} {
		t.Run(method, func(t *testing.T) {
			loan := &Loan{
				Principal: 100.01, AnnualInterestRate: 12, TermInstallments: 3,
				Frequency: "monthly", InterestMethod: method,
			}
			schedule := buildSchedule(loan, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
			if len(schedule) != 3 {
				t.Fatalf("got %d installments, want 3", len(schedule))
			}
			var principalCents int64
			for _, installment := range schedule {
				cents, err := toMinorUnits(installment.Principal)
				if err != nil { t.Fatal(err) }
				principalCents += cents
				total, _ := toMinorUnits(installment.Total)
				parts := cents
				interest, _ := toMinorUnits(installment.Interest)
				if total != parts+interest {
					t.Fatalf("installment %d total does not equal principal + interest", installment.Number)
				}
			}
			if principalCents != 10001 {
				t.Fatalf("principal schedule = %d cents, want 10001", principalCents)
			}
		})
	}
}

func TestAccrueUsesCentPrecisionAndRespectsCap(t *testing.T) {
	due := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	loan := &Loan{
		PenaltyRateDaily: 1, PenaltyCapPercent: 10,
		Schedule: []Installment{{
			Number: 1, DueDate: due, LastAccrual: due,
			Principal: 100, Total: 100,
		}},
	}
	accrue(loan, due.AddDate(0, 0, 3))
	if got := loan.Schedule[0].PenaltyAccrued; got != 3 {
		t.Fatalf("penalty = %.2f, want 3.00", got)
	}
	accrue(loan, due.AddDate(0, 0, 20))
	if got := loan.Schedule[0].PenaltyAccrued; got != 10 {
		t.Fatalf("capped penalty = %.2f, want 10.00", got)
	}
}

func TestRefreshTreatsZeroCentsAsPaid(t *testing.T) {
	due := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	loan := &Loan{Schedule: []Installment{{
		Number: 1, DueDate: due, Principal: 10, PaidPrincipal: 10,
		Interest: 2, PaidInterest: 2, PenaltyAccrued: 1, PenaltyPaid: 1,
	}}}
	refresh(loan, due.AddDate(0, 0, 5))
	if got := loan.Schedule[0].Outstanding; got != 0 {
		t.Fatalf("outstanding = %.2f, want 0", got)
	}
	if got := loan.Schedule[0].Status; got != "paid" {
		t.Fatalf("status = %q, want paid", got)
	}
}
