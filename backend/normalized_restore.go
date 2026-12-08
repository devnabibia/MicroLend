package main

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// loadNormalizedState reconstructs the in-memory domain model from normalized
// PostgreSQL tables. It is used only when the legacy snapshot is absent.
func loadNormalizedState(ctx context.Context, st *Store) (bool, error) {
	var count int64
	if err := st.db.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM borrowers) + (SELECT COUNT(*) FROM loans) +
		(SELECT COUNT(*) FROM installments) + (SELECT COUNT(*) FROM repayments) +
		(SELECT COUNT(*) FROM app_users) + (SELECT COUNT(*) FROM audit_logs)`).Scan(&count); err != nil {
		return false, fmt.Errorf("count normalized records: %w", err)
	}
	if count == 0 {
		return false, nil
	}

	borrowers := make(map[string]*Borrower)
	rows, err := st.db.QueryContext(ctx, `SELECT id, full_name, national_id, phone, address,
		monthly_income, created_at FROM borrowers ORDER BY id`)
	if err != nil { return false, fmt.Errorf("load borrowers: %w", err) }
	for rows.Next() {
		b := new(Borrower)
		if err := rows.Scan(&b.ID, &b.FullName, &b.NationalID, &b.Phone, &b.Address, &b.MonthlyIncome, &b.CreatedAt); err != nil {
			rows.Close(); return false, fmt.Errorf("scan borrower: %w", err)
		}
		borrowers[b.ID] = b
		st.bSeq = max(st.bSeq, sequenceFromID(b.ID))
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate borrowers: %w", err) }
	rows.Close()

	loans := make(map[string]*Loan)
	rows, err = st.db.QueryContext(ctx, `SELECT id, borrower_id, principal, annual_interest_rate,
		term_installments, frequency, interest_method, penalty_rate_daily, penalty_cap_percent,
		purpose, status, rejection_reason, created_by, approved_by, disbursed_by, written_off_at,
		write_off_reason, write_off_amount, applied_at, approved_at, disbursed_at, completed_at
		FROM loans ORDER BY id`)
	if err != nil { return false, fmt.Errorf("load loans: %w", err) }
	for rows.Next() {
		l := new(Loan)
		var writtenOff, approved, disbursed, completed sql.NullTime
		if err := rows.Scan(&l.ID, &l.BorrowerID, &l.Principal, &l.AnnualInterestRate,
			&l.TermInstallments, &l.Frequency, &l.InterestMethod, &l.PenaltyRateDaily,
			&l.PenaltyCapPercent, &l.Purpose, &l.Status, &l.RejectionReason, &l.CreatedBy,
			&l.ApprovedBy, &l.DisbursedBy, &writtenOff, &l.WriteOffReason, &l.WriteOffAmount,
			&l.AppliedAt, &approved, &disbursed, &completed); err != nil {
			rows.Close(); return false, fmt.Errorf("scan loan: %w", err)
		}
		if borrowers[l.BorrowerID] == nil {
			rows.Close(); return false, fmt.Errorf("loan %s references missing borrower %s", l.ID, l.BorrowerID)
		}
		if writtenOff.Valid { l.WrittenOffAt = &writtenOff.Time }
		if approved.Valid { l.ApprovedAt = &approved.Time }
		if disbursed.Valid { l.DisbursedAt = &disbursed.Time }
		if completed.Valid { l.CompletedAt = &completed.Time }
		loans[l.ID] = l
		st.lSeq = max(st.lSeq, sequenceFromID(l.ID))
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate loans: %w", err) }
	rows.Close()

	rows, err = st.db.QueryContext(ctx, `SELECT loan_id, installment_number, due_date, principal,
		interest, total, paid_principal, paid_interest, penalty_accrued, penalty_paid, last_accrual
		FROM installments ORDER BY loan_id, installment_number`)
	if err != nil { return false, fmt.Errorf("load installments: %w", err) }
	for rows.Next() {
		var loanID string
		var in Installment
		var last sql.NullTime
		if err := rows.Scan(&loanID, &in.Number, &in.DueDate, &in.Principal, &in.Interest, &in.Total,
			&in.PaidPrincipal, &in.PaidInterest, &in.PenaltyAccrued, &in.PenaltyPaid, &last); err != nil {
			rows.Close(); return false, fmt.Errorf("scan installment: %w", err)
		}
		l := loans[loanID]
		if l == nil { rows.Close(); return false, fmt.Errorf("installment references missing loan %s", loanID) }
		if last.Valid { in.LastAccrual = last.Time }
		l.Schedule = append(l.Schedule, in)
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate installments: %w", err) }
	rows.Close()

	rows, err = st.db.QueryContext(ctx, `SELECT id, loan_id, amount, method, reference, paid_at,
		reversed, reversed_at, reversed_by, reverse_reason FROM repayments ORDER BY id`)
	if err != nil { return false, fmt.Errorf("load repayments: %w", err) }
	type repaymentPosition struct { loanID string; index int }
	repaymentByID := make(map[string]repaymentPosition)
	for rows.Next() {
		var rep Repayment
		var reversedAt sql.NullTime
		if err := rows.Scan(&rep.ID, &rep.LoanID, &rep.Amount, &rep.Method, &rep.Reference, &rep.PaidAt,
			&rep.Reversed, &reversedAt, &rep.ReversedBy, &rep.ReverseReason); err != nil {
			rows.Close(); return false, fmt.Errorf("scan repayment: %w", err)
		}
		if loans[rep.LoanID] == nil { rows.Close(); return false, fmt.Errorf("repayment %s references missing loan %s", rep.ID, rep.LoanID) }
		if reversedAt.Valid { rep.ReversedAt = &reversedAt.Time }
		loans[rep.LoanID].Repayments = append(loans[rep.LoanID].Repayments, rep)
		repaymentByID[rep.ID] = repaymentPosition{loanID: rep.LoanID, index: len(loans[rep.LoanID].Repayments)-1}
		st.rSeq = max(st.rSeq, sequenceFromID(rep.ID))
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate repayments: %w", err) }
	rows.Close()

	rows, err = st.db.QueryContext(ctx, `SELECT repayment_id, installment_number, penalty, interest, principal
		FROM repayment_allocations ORDER BY repayment_id, installment_number`)
	if err != nil { return false, fmt.Errorf("load repayment allocations: %w", err) }
	for rows.Next() {
		var repaymentID string
		var a Allocation
		if err := rows.Scan(&repaymentID, &a.Installment, &a.Penalty, &a.Interest, &a.Principal); err != nil {
			rows.Close(); return false, fmt.Errorf("scan repayment allocation: %w", err)
		}
		pos, ok := repaymentByID[repaymentID]
		if !ok { rows.Close(); return false, fmt.Errorf("allocation references missing repayment %s", repaymentID) }
		rep := &loans[pos.loanID].Repayments[pos.index]
		rep.Allocations = append(rep.Allocations, a)
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate repayment allocations: %w", err) }
	rows.Close()

	rows, err = st.db.QueryContext(ctx, `SELECT id, username, full_name, role, active, password_hash, created_at
		FROM app_users ORDER BY id`)
	if err != nil { return false, fmt.Errorf("load users: %w", err) }
	for rows.Next() {
		u := new(User)
		if err := rows.Scan(&u.ID, &u.Username, &u.FullName, &u.Role, &u.Active, &u.PasswordHash, &u.CreatedAt); err != nil {
			rows.Close(); return false, fmt.Errorf("scan user: %w", err)
		}
		st.users[u.ID] = u
		st.uSeq = max(st.uSeq, sequenceFromID(u.ID))
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate users: %w", err) }
	rows.Close()

	rows, err = st.db.QueryContext(ctx, `SELECT id, occurred_at, username, role, action, target, detail
		FROM audit_logs ORDER BY id`)
	if err != nil { return false, fmt.Errorf("load audit log: %w", err) }
	for rows.Next() {
		var a AuditEntry
		if err := rows.Scan(&a.ID, &a.Time, &a.User, &a.Role, &a.Action, &a.Target, &a.Detail); err != nil {
			rows.Close(); return false, fmt.Errorf("scan audit event: %w", err)
		}
		st.auditLog = append(st.auditLog, a)
		if a.ID > st.aSeq { st.aSeq = a.ID }
	}
	if err := rows.Err(); err != nil { rows.Close(); return false, fmt.Errorf("iterate audit log: %w", err) }
	rows.Close()

	st.borrowers, st.loans = borrowers, loans
	// Recompute derived installment values that are not stored in the schema.
	for _, l := range st.loans { refresh(l, today()) }
	return true, nil
}

func sequenceFromID(id string) int {
	i := strings.LastIndexByte(id, '-')
	if i < 0 || i == len(id)-1 { return 0 }
	n, _ := strconv.Atoi(id[i+1:])
	return n
}

