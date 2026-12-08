package main

import (
	"context"
	"database/sql"
	"fmt"
)

// persistLoanTx writes the borrower, loan, schedule, repayments and allocations
// in one PostgreSQL transaction. It is intentionally scoped to a single loan.
func persistLoanTx(ctx context.Context, db *sql.DB, b *Borrower, l *Loan) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin loan transaction: %w", err) }
	defer tx.Rollback()
	if err := persistLoanRowsTx(ctx, tx, b, l); err != nil { return err }
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit loan transaction: %w", err) }
	return nil
}

// persistLoanAndSnapshotTx commits normalized repayment records and the legacy
// snapshot together. This prevents a successful API response from leaving the
// snapshot (the current read source) behind the normalized repayment tables.
func persistLoanAndSnapshotTx(ctx context.Context, db *sql.DB, b *Borrower, l *Loan, payload []byte) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin repayment transaction: %w", err) }
	defer tx.Rollback()
	if err := persistLoanRowsTx(ctx, tx, b, l); err != nil { return err }
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO microlend_state (id, payload, updated_at)
		VALUES (1, $1::jsonb, NOW())
		ON CONFLICT (id) DO UPDATE SET payload = EXCLUDED.payload, updated_at = NOW()
	`, string(payload)); err != nil {
		return fmt.Errorf("persist application snapshot: %w", err)
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit repayment transaction: %w", err) }
	return nil
}

func persistLoanRowsTx(ctx context.Context, tx *sql.Tx, b *Borrower, l *Loan) error {
	var err error
	_, err = tx.ExecContext(ctx, "INSERT INTO borrowers (id, full_name, national_id, phone, address, monthly_income, created_at) VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (id) DO UPDATE SET full_name=EXCLUDED.full_name, national_id=EXCLUDED.national_id, phone=EXCLUDED.phone, address=EXCLUDED.address, monthly_income=EXCLUDED.monthly_income",
		b.ID, b.FullName, b.NationalID, b.Phone, b.Address, b.MonthlyIncome, b.CreatedAt)
	if err != nil { return fmt.Errorf("persist borrower: %w", err) }

	_, err = tx.ExecContext(ctx, "INSERT INTO loans (id, borrower_id, principal, annual_interest_rate, term_installments, frequency, interest_method, penalty_rate_daily, penalty_cap_percent, purpose, status, rejection_reason, created_by, approved_by, disbursed_by, written_off_at, write_off_reason, write_off_amount, applied_at, approved_at, disbursed_at, completed_at) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22) ON CONFLICT (id) DO UPDATE SET borrower_id=EXCLUDED.borrower_id, principal=EXCLUDED.principal, annual_interest_rate=EXCLUDED.annual_interest_rate, term_installments=EXCLUDED.term_installments, frequency=EXCLUDED.frequency, interest_method=EXCLUDED.interest_method, penalty_rate_daily=EXCLUDED.penalty_rate_daily, penalty_cap_percent=EXCLUDED.penalty_cap_percent, purpose=EXCLUDED.purpose, status=EXCLUDED.status, rejection_reason=EXCLUDED.rejection_reason, created_by=EXCLUDED.created_by, approved_by=EXCLUDED.approved_by, disbursed_by=EXCLUDED.disbursed_by, written_off_at=EXCLUDED.written_off_at, write_off_reason=EXCLUDED.write_off_reason, write_off_amount=EXCLUDED.write_off_amount, applied_at=EXCLUDED.applied_at, approved_at=EXCLUDED.approved_at, disbursed_at=EXCLUDED.disbursed_at, completed_at=EXCLUDED.completed_at",
		l.ID, l.BorrowerID, l.Principal, l.AnnualInterestRate, l.TermInstallments, l.Frequency, l.InterestMethod, l.PenaltyRateDaily, l.PenaltyCapPercent, l.Purpose, string(l.Status), l.RejectionReason, l.CreatedBy, l.ApprovedBy, l.DisbursedBy, l.WrittenOffAt, l.WriteOffReason, l.WriteOffAmount, l.AppliedAt, l.ApprovedAt, l.DisbursedAt, l.CompletedAt)
	if err != nil { return fmt.Errorf("persist loan: %w", err) }

	// Replace child collections inside the same transaction. Upserts alone leave
	// deleted installments or repayment allocations behind after schedule rebuilds
	// and repayment reversals. Repayment allocations cascade with their repayments.
	if _, err = tx.ExecContext(ctx, "DELETE FROM repayments WHERE loan_id = $1", l.ID); err != nil {
		return fmt.Errorf("replace loan repayments: %w", err)
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM installments WHERE loan_id = $1", l.ID); err != nil {
		return fmt.Errorf("replace loan installments: %w", err)
	}

	for _, in := range l.Schedule {
		var lastAccrual any
		if !in.LastAccrual.IsZero() { lastAccrual = in.LastAccrual }
		_, err = tx.ExecContext(ctx, "INSERT INTO installments (loan_id, installment_number, due_date, principal, interest, total, paid_principal, paid_interest, penalty_accrued, penalty_paid, last_accrual) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT (loan_id, installment_number) DO UPDATE SET due_date=EXCLUDED.due_date, principal=EXCLUDED.principal, interest=EXCLUDED.interest, total=EXCLUDED.total, paid_principal=EXCLUDED.paid_principal, paid_interest=EXCLUDED.paid_interest, penalty_accrued=EXCLUDED.penalty_accrued, penalty_paid=EXCLUDED.penalty_paid, last_accrual=EXCLUDED.last_accrual",
			l.ID, in.Number, in.DueDate, in.Principal, in.Interest, in.Total, in.PaidPrincipal, in.PaidInterest, in.PenaltyAccrued, in.PenaltyPaid, lastAccrual)
		if err != nil { return fmt.Errorf("persist installment %d: %w", in.Number, err) }
	}

	for _, rep := range l.Repayments {
		_, err = tx.ExecContext(ctx, "INSERT INTO repayments (id, loan_id, amount, method, reference, paid_at, reversed, reversed_at, reversed_by, reverse_reason) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT (id) DO UPDATE SET amount=EXCLUDED.amount, method=EXCLUDED.method, reference=EXCLUDED.reference, paid_at=EXCLUDED.paid_at, reversed=EXCLUDED.reversed, reversed_at=EXCLUDED.reversed_at, reversed_by=EXCLUDED.reversed_by, reverse_reason=EXCLUDED.reverse_reason",
			rep.ID, rep.LoanID, rep.Amount, rep.Method, rep.Reference, rep.PaidAt, rep.Reversed, rep.ReversedAt, rep.ReversedBy, rep.ReverseReason)
		if err != nil { return fmt.Errorf("persist repayment %s: %w", rep.ID, err) }
		for _, a := range rep.Allocations {
			_, err = tx.ExecContext(ctx, "INSERT INTO repayment_allocations (repayment_id, loan_id, installment_number, penalty, interest, principal) VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (repayment_id, installment_number) DO UPDATE SET penalty=EXCLUDED.penalty, interest=EXCLUDED.interest, principal=EXCLUDED.principal",
				rep.ID, l.ID, a.Installment, a.Penalty, a.Interest, a.Principal)
			if err != nil { return fmt.Errorf("persist allocation for repayment %s: %w", rep.ID, err) }
		}
	}
	return nil
}

// cloneLoanForRollback captures mutable slices and pointers before a repayment.
func cloneLoanForRollback(l *Loan) Loan {
	cp := *l
	cp.Schedule = append([]Installment(nil), l.Schedule...)
	cp.Repayments = append([]Repayment(nil), l.Repayments...)
	for i := range cp.Repayments {
		cp.Repayments[i].Allocations = append([]Allocation(nil), l.Repayments[i].Allocations...)
		if l.Repayments[i].ReversedAt != nil {
			t := *l.Repayments[i].ReversedAt
			cp.Repayments[i].ReversedAt = &t
		}
	}
	if l.CompletedAt != nil { t := *l.CompletedAt; cp.CompletedAt = &t }
	if l.WrittenOffAt != nil { t := *l.WrittenOffAt; cp.WrittenOffAt = &t }
	if l.ApprovedAt != nil { t := *l.ApprovedAt; cp.ApprovedAt = &t }
	if l.DisbursedAt != nil { t := *l.DisbursedAt; cp.DisbursedAt = &t }
	return cp
}



// persistBorrowerAndSnapshotTx commits a borrower row and the current application
// snapshot together, so borrower creation cannot partially succeed.
func persistBorrowerAndSnapshotTx(ctx context.Context, db *sql.DB, b *Borrower, payload []byte) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin borrower transaction: %w", err) }
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO borrowers (id, full_name, national_id, phone, address, monthly_income, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (id) DO UPDATE SET full_name=EXCLUDED.full_name, national_id=EXCLUDED.national_id, phone=EXCLUDED.phone, address=EXCLUDED.address, monthly_income=EXCLUDED.monthly_income`,
		b.ID, b.FullName, b.NationalID, b.Phone, b.Address, b.MonthlyIncome, b.CreatedAt); err != nil {
		return fmt.Errorf("persist borrower: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO microlend_state (id, payload, updated_at)
		VALUES (1, $1::jsonb, NOW())
		ON CONFLICT (id) DO UPDATE SET payload=EXCLUDED.payload, updated_at=NOW()`, string(payload)); err != nil {
		return fmt.Errorf("persist application snapshot: %w", err)
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit borrower transaction: %w", err) }
	return nil
}


// persistUserAndSnapshotTx atomically stores an optional user mutation, its audit
// event, and the current snapshot. A nil user is used for audit-only events.
func persistUserAndSnapshotTx(ctx context.Context, db *sql.DB, user *User, audit *AuditEntry, payload []byte) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin user transaction: %w", err) }
	defer tx.Rollback()
	if user != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO app_users (id, username, full_name, role, active, password_hash, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (id) DO UPDATE SET username=EXCLUDED.username, full_name=EXCLUDED.full_name,
			role=EXCLUDED.role, active=EXCLUDED.active, password_hash=EXCLUDED.password_hash`,
			user.ID, user.Username, user.FullName, string(user.Role), user.Active, user.PasswordHash, user.CreatedAt); err != nil {
			return fmt.Errorf("persist user: %w", err)
		}
	}
	if audit != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO audit_logs (id, occurred_at, username, role, action, target, detail)
			VALUES ($1,$2,$3,$4,$5,$6,$7) ON CONFLICT (id) DO NOTHING`,
			audit.ID, audit.Time, audit.User, string(audit.Role), audit.Action, audit.Target, audit.Detail); err != nil {
			return fmt.Errorf("persist audit event: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO microlend_state (id, payload, updated_at)
		VALUES (1, $1::jsonb, NOW())
		ON CONFLICT (id) DO UPDATE SET payload=EXCLUDED.payload, updated_at=NOW()`, string(payload)); err != nil {
		return fmt.Errorf("persist application snapshot: %w", err)
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit user transaction: %w", err) }
	return nil
}
