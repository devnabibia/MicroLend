package main

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// TestPostgresNormalizedPersistence runs only when CI (or a developer) supplies
// DATABASE_URL. The workflow provisions a disposable PostgreSQL service.
func TestPostgresNormalizedPersistence(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("connect PostgreSQL: %v", err)
	}
	if err := applyMigrations(ctx, db); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	// Startup may execute migrations repeatedly; the ledger must keep one row.
	if err := applyMigrations(ctx, db); err != nil {
		t.Fatalf("reapply migrations: %v", err)
	}
	var migrationCount int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version = 1").Scan(&migrationCount); err != nil {
		t.Fatalf("read migration ledger: %v", err)
	}
	if migrationCount != 1 {
		t.Fatalf("migration version 1 recorded %d times, want 1", migrationCount)
	}

	// The CI database is dedicated to this job; clear only MicroLend tables.
	if _, err := db.ExecContext(ctx, `TRUNCATE repayment_allocations, repayments, installments, loans, borrowers, app_users, audit_logs, microlend_state CASCADE`); err != nil {
		t.Fatalf("reset integration tables: %v", err)
	}

	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	b := &Borrower{ID: "B-IT-1", FullName: "Integration Borrower", NationalID: "IT-1001", Phone: "0700000000", CreatedAt: now}
	l := &Loan{
		ID: "L-IT-1", BorrowerID: b.ID, Principal: 1000, AnnualInterestRate: 12,
		TermInstallments: 2, Frequency: "monthly", InterestMethod: "flat",
		Status: StatusActive, AppliedAt: now, DisbursedAt: &now,
		Schedule: []Installment{
			{Number: 1, DueDate: now.AddDate(0, 1, 0), Principal: 500, Interest: 10, Total: 510, LastAccrual: now},
			{Number: 2, DueDate: now.AddDate(0, 2, 0), Principal: 500, Interest: 10, Total: 510, LastAccrual: now},
		},
		Repayments: []Repayment{{
			ID: "R-IT-1", LoanID: "L-IT-1", Amount: 100, PaidAt: now,
			Allocations: []Allocation{{Installment: 1, Principal: 100}},
		}},
	}
	payload := []byte(`{"integration_test":true}`)
	if err := persistLoanAndSnapshotTx(ctx, db, b, l, payload); err != nil {
		t.Fatalf("persist loan and snapshot: %v", err)
	}
	assertCount := func(table string, want int) {
		t.Helper()
		var got int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != want {
			t.Fatalf("%s count = %d, want %d", table, got, want)
		}
	}
	assertCount("borrowers", 1)
	assertCount("loans", 1)
	assertCount("installments", 2)
	assertCount("repayments", 1)
	assertCount("repayment_allocations", 1)

	// A subsequent update with shorter child collections must not leave stale
	// installments or repayments/allocations in the normalized representation.
	l.Schedule = l.Schedule[:1]
	l.Repayments = nil
	if err := persistLoanAndSnapshotTx(ctx, db, b, l, payload); err != nil {
		t.Fatalf("replace normalized loan children: %v", err)
	}
	assertCount("installments", 1)
	assertCount("repayments", 0)
	assertCount("repayment_allocations", 0)

	var stored string
	if err := db.QueryRowContext(ctx, "SELECT payload::text FROM microlend_state WHERE id = 1").Scan(&stored); err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if stored == "" {
		t.Fatal("snapshot was not persisted")
	}

	// Staff and audit writes must share the same transaction as the snapshot.
	user := &User{ID: "U-IT-1", Username: "integration-admin", FullName: "Integration Admin", Role: RoleAdmin, Active: true, CreatedAt: now, PasswordHash: "test-hash"}
	audit := &AuditEntry{ID: 1, Time: now, User: user.Username, Role: RoleAdmin, Action: "integration.test", Target: l.ID, Detail: "atomic persistence"}
	if err := persistUserAndSnapshotTx(ctx, db, user, audit, []byte(`{"integration_test":true,"staff":true}`)); err != nil {
		t.Fatalf("persist user, audit and snapshot: %v", err)
	}
	assertCount("app_users", 1)
	assertCount("audit_logs", 1)

	// Missing legacy snapshot plus normalized rows must fail closed, not boot
	// an empty store that could overwrite or hide the recoverable database data.
	if _, err := db.ExecContext(ctx, "DELETE FROM microlend_state WHERE id = 1"); err != nil {
		t.Fatalf("remove snapshot for safety test: %v", err)
	}
	store := NewStore("")
	store.db = db
	if err := store.load(); err != nil {
		t.Fatalf("restore normalized state without legacy snapshot: %v", err)
	}
	if len(store.borrowers) != 1 || len(store.loans) != 1 || len(store.users) != 1 || len(store.auditLog) != 1 {
		t.Fatalf("restored counts borrowers=%d loans=%d users=%d audit=%d; want 1 each",
			len(store.borrowers), len(store.loans), len(store.users), len(store.auditLog))
	}
	restoredLoan := store.loans["L-IT-1"]
	if restoredLoan == nil || len(restoredLoan.Schedule) != 1 || len(restoredLoan.Repayments) != 0 {
		t.Fatalf("restored loan children are incorrect: %#v", restoredLoan)
	}
}
