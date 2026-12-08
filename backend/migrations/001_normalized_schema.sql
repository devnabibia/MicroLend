-- MicroLend normalized relational schema.
-- Monetary values use NUMERIC(18,2), never binary floating-point.

CREATE TABLE IF NOT EXISTS microlend_state (
    id SMALLINT PRIMARY KEY CHECK (id = 1),
    payload JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS borrowers (
    id TEXT PRIMARY KEY,
    full_name TEXT NOT NULL,
    national_id TEXT NOT NULL UNIQUE,
    phone TEXT NOT NULL,
    address TEXT NOT NULL DEFAULT '',
    monthly_income NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (monthly_income >= 0),
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS loans (
    id TEXT PRIMARY KEY,
    borrower_id TEXT NOT NULL REFERENCES borrowers(id),
    principal NUMERIC(18,2) NOT NULL CHECK (principal > 0),
    annual_interest_rate NUMERIC(9,4) NOT NULL CHECK (annual_interest_rate >= 0),
    term_installments INTEGER NOT NULL CHECK (term_installments BETWEEN 1 AND 120),
    frequency TEXT NOT NULL CHECK (frequency IN ('weekly','biweekly','monthly')),
    interest_method TEXT NOT NULL CHECK (interest_method IN ('flat','reducing')),
    penalty_rate_daily NUMERIC(9,4) NOT NULL DEFAULT 0 CHECK (penalty_rate_daily >= 0),
    penalty_cap_percent NUMERIC(9,4) NOT NULL DEFAULT 0 CHECK (penalty_cap_percent >= 0),
    purpose TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('pending','approved','rejected','active','completed','written_off')),
    rejection_reason TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    approved_by TEXT NOT NULL DEFAULT '',
    disbursed_by TEXT NOT NULL DEFAULT '',
    written_off_at TIMESTAMPTZ,
    write_off_reason TEXT NOT NULL DEFAULT '',
    write_off_amount NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (write_off_amount >= 0),
    applied_at TIMESTAMPTZ NOT NULL,
    approved_at TIMESTAMPTZ,
    disbursed_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS loans_borrower_status_idx ON loans (borrower_id, status);
CREATE INDEX IF NOT EXISTS loans_status_applied_idx ON loans (status, applied_at);

CREATE TABLE IF NOT EXISTS installments (
    loan_id TEXT NOT NULL REFERENCES loans(id) ON DELETE CASCADE,
    installment_number INTEGER NOT NULL CHECK (installment_number > 0),
    due_date DATE NOT NULL,
    principal NUMERIC(18,2) NOT NULL CHECK (principal >= 0),
    interest NUMERIC(18,2) NOT NULL CHECK (interest >= 0),
    total NUMERIC(18,2) NOT NULL CHECK (total >= 0),
    paid_principal NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (paid_principal >= 0),
    paid_interest NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (paid_interest >= 0),
    penalty_accrued NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (penalty_accrued >= 0),
    penalty_paid NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (penalty_paid >= 0),
    last_accrual DATE,
    PRIMARY KEY (loan_id, installment_number)
);
CREATE INDEX IF NOT EXISTS installments_due_date_idx ON installments (due_date);

CREATE TABLE IF NOT EXISTS repayments (
    id TEXT PRIMARY KEY,
    loan_id TEXT NOT NULL REFERENCES loans(id),
    amount NUMERIC(18,2) NOT NULL CHECK (amount > 0),
    method TEXT NOT NULL DEFAULT '',
    reference TEXT NOT NULL DEFAULT '',
    paid_at DATE NOT NULL,
    reversed BOOLEAN NOT NULL DEFAULT FALSE,
    reversed_at TIMESTAMPTZ,
    reversed_by TEXT NOT NULL DEFAULT '',
    reverse_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS repayments_loan_paid_at_idx ON repayments (loan_id, paid_at);

CREATE TABLE IF NOT EXISTS repayment_allocations (
    repayment_id TEXT NOT NULL REFERENCES repayments(id) ON DELETE CASCADE,
    loan_id TEXT NOT NULL,
    installment_number INTEGER NOT NULL,
    penalty NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (penalty >= 0),
    interest NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (interest >= 0),
    principal NUMERIC(18,2) NOT NULL DEFAULT 0 CHECK (principal >= 0),
    PRIMARY KEY (repayment_id, installment_number),
    FOREIGN KEY (loan_id, installment_number)
        REFERENCES installments(loan_id, installment_number)
);

CREATE TABLE IF NOT EXISTS app_users (
    id TEXT PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    full_name TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL CHECK (role IN ('officer','manager','admin')),
    active BOOLEAN NOT NULL DEFAULT TRUE,
    password_hash TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
    id BIGINT PRIMARY KEY,
    occurred_at TIMESTAMPTZ NOT NULL,
    username TEXT NOT NULL,
    role TEXT NOT NULL,
    action TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    detail TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS audit_logs_occurred_at_idx ON audit_logs (occurred_at DESC);
