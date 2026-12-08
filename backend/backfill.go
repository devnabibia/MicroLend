package main

import (
	"context"
	"database/sql"
	"fmt"
)

// backfillNormalized copies the loaded snapshot into normalized tables. Every
// write is an upsert, so the command is safe to retry after an interrupted run.
// The legacy microlend_state row remains untouched as a rollback source.
func backfillNormalized(ctx context.Context, db *sql.DB, st *Store) error {
	st.mu.RLock()
	defer st.mu.RUnlock()

	for _, b := range st.borrowers {
		if err := persistBorrower(ctx, db, b); err != nil {
			return err
		}
	}
	for _, l := range st.loans {
		b := st.borrowers[l.BorrowerID]
		if b == nil {
			return fmt.Errorf("loan %s references missing borrower %s", l.ID, l.BorrowerID)
		}
		if err := persistLoanTx(ctx, db, b, l); err != nil {
			return fmt.Errorf("backfill loan %s: %w", l.ID, err)
		}
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil { return fmt.Errorf("begin user/audit backfill: %w", err) }
	defer tx.Rollback()
	for _, u := range st.users {
		_, err = tx.ExecContext(ctx, `INSERT INTO app_users (id, username, full_name, role, active, password_hash, created_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (id) DO UPDATE SET username=EXCLUDED.username, full_name=EXCLUDED.full_name,
			role=EXCLUDED.role, active=EXCLUDED.active, password_hash=EXCLUDED.password_hash`,
			u.ID, u.Username, u.FullName, string(u.Role), u.Active, u.PasswordHash, u.CreatedAt)
		if err != nil { return fmt.Errorf("backfill user %s: %w", u.ID, err) }
	}
	for _, a := range st.auditLog {
		_, err = tx.ExecContext(ctx, `INSERT INTO audit_logs (id, occurred_at, username, role, action, target, detail)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (id) DO UPDATE SET occurred_at=EXCLUDED.occurred_at, username=EXCLUDED.username,
			role=EXCLUDED.role, action=EXCLUDED.action, target=EXCLUDED.target, detail=EXCLUDED.detail`,
			a.ID, a.Time, a.User, string(a.Role), a.Action, a.Target, a.Detail)
		if err != nil { return fmt.Errorf("backfill audit event %d: %w", a.ID, err) }
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit user/audit backfill: %w", err) }
	return nil
}

func persistBorrower(ctx context.Context, db *sql.DB, b *Borrower) error {
	_, err := db.ExecContext(ctx, `INSERT INTO borrowers (id, full_name, national_id, phone, address, monthly_income, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)
		ON CONFLICT (id) DO UPDATE SET full_name=EXCLUDED.full_name, national_id=EXCLUDED.national_id,
		phone=EXCLUDED.phone, address=EXCLUDED.address, monthly_income=EXCLUDED.monthly_income`,
		b.ID, b.FullName, b.NationalID, b.Phone, b.Address, b.MonthlyIncome, b.CreatedAt)
	if err != nil { return fmt.Errorf("persist borrower %s: %w", b.ID, err) }
	return nil
}
