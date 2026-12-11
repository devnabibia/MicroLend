// Microfinance Loan Management API
//
// Features: borrower registration, loan applications & approval workflow,
// repayment schedules (flat or reducing balance), repayments, penalty
// calculations and loan tracking / portfolio reporting.
//
// Requirements: Go 1.22+ (uses method-aware ServeMux patterns). No dependencies.
// Run:  go run main.go            (listens on :8080, override with PORT)
//
// Endpoints
//   POST /borrowers                      register borrower
//   GET  /borrowers                      list borrowers
//   GET  /borrowers/{id}                 get borrower
//   GET  /borrowers/{id}/loans           loans of a borrower
//
//   POST /loans                          apply for a loan
//   GET  /loans?status=active            list loans (optional status filter)
//   GET  /loans/{id}                     get loan
//   POST /loans/{id}/approve             approve application
//   POST /loans/{id}/reject              reject application   {"reason": "..."}
//   POST /loans/{id}/disburse            disburse + generate schedule
//
//   GET  /loans/{id}/schedule            repayment schedule (penalties up to ?as_of=YYYY-MM-DD)
//   POST /loans/{id}/repayments          record repayment
//   GET  /loans/{id}/repayments          list repayments
//   GET  /loans/{id}/penalties           penalty breakdown per installment
//   GET  /loans/{id}/tracking            balances, arrears, next due, progress
//
//   GET  /overdue                        all loans with overdue installments
//   GET  /portfolio                      portfolio summary
//   GET  /health
//
// Example:
//   curl -X POST localhost:8080/borrowers -d '{"full_name":"Jane Wanjiru","national_id":"12345678","phone":"0712345678","address":"Eldoret","monthly_income":30000}'
//   curl -X POST localhost:8080/loans -d '{"borrower_id":"B-1","principal":50000,"annual_interest_rate":24,"term_installments":6,"frequency":"monthly","interest_method":"reducing"}'
//   curl -X POST localhost:8080/loans/L-1/approve
//   curl -X POST localhost:8080/loans/L-1/disburse
//   curl -X POST localhost:8080/loans/L-1/repayments -d '{"amount":9000}'

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"embed"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"cloud.google.com/go/firestore"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

//go:embed migrations/001_normalized_schema.sql
var migrationFS embed.FS

// ---------------------------------------------------------------------------
// Models
// ---------------------------------------------------------------------------

type Borrower struct {
	ID            string    `json:"id"`
	FullName      string    `json:"full_name"`
	NationalID    string    `json:"national_id"`
	Phone         string    `json:"phone"`
	Address       string    `json:"address,omitempty"`
	MonthlyIncome float64   `json:"monthly_income,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type LoanStatus string

const (
	StatusPending    LoanStatus = "pending"
	StatusApproved   LoanStatus = "approved"
	StatusRejected   LoanStatus = "rejected"
	StatusActive     LoanStatus = "active"
	StatusCompleted  LoanStatus = "completed"
	StatusWrittenOff LoanStatus = "written_off"
)

type Installment struct {
	Number         int       `json:"number"`
	DueDate        time.Time `json:"due_date"`
	Principal      float64   `json:"principal"`
	Interest       float64   `json:"interest"`
	Total          float64   `json:"total"`
	PaidPrincipal  float64   `json:"paid_principal"`
	PaidInterest   float64   `json:"paid_interest"`
	PenaltyAccrued float64   `json:"penalty_accrued"`
	PenaltyPaid    float64   `json:"penalty_paid"`
	Outstanding    float64   `json:"outstanding"` // principal+interest+penalty still owed
	DaysOverdue    int       `json:"days_overdue"`
	Status         string    `json:"status"` // pending | partial | paid | overdue
	LastAccrual    time.Time `json:"last_accrual"`
}

type Loan struct {
	ID                 string        `json:"id"`
	BorrowerID         string        `json:"borrower_id"`
	Principal          float64       `json:"principal"`
	AnnualInterestRate float64       `json:"annual_interest_rate"` // percent
	TermInstallments   int           `json:"term_installments"`
	Frequency          string        `json:"frequency"`           // weekly | biweekly | monthly
	InterestMethod     string        `json:"interest_method"`     // flat | reducing
	PenaltyRateDaily   float64       `json:"penalty_rate_daily"`  // percent of overdue amount per day
	PenaltyCapPercent  float64       `json:"penalty_cap_percent"` // max penalty per installment, % of installment
	Purpose            string        `json:"purpose,omitempty"`
	Status             LoanStatus    `json:"status"`
	RejectionReason    string        `json:"rejection_reason,omitempty"`
	CreatedBy          string        `json:"created_by,omitempty"`
	ApprovedBy         string        `json:"approved_by,omitempty"`
	DisbursedBy        string        `json:"disbursed_by,omitempty"`
	WrittenOffAt       *time.Time    `json:"written_off_at,omitempty"`
	WriteOffReason     string        `json:"write_off_reason,omitempty"`
	WriteOffAmount     float64       `json:"write_off_amount,omitempty"`
	AppliedAt          time.Time     `json:"applied_at"`
	ApprovedAt         *time.Time    `json:"approved_at,omitempty"`
	DisbursedAt        *time.Time    `json:"disbursed_at,omitempty"`
	CompletedAt        *time.Time    `json:"completed_at,omitempty"`
	Schedule           []Installment `json:"-"`
	Repayments         []Repayment   `json:"-"`
}

type Allocation struct {
	Installment int     `json:"installment"`
	Penalty     float64 `json:"penalty"`
	Interest    float64 `json:"interest"`
	Principal   float64 `json:"principal"`
}

type Repayment struct {
	ID          string       `json:"id"`
	LoanID      string       `json:"loan_id"`
	Amount      float64      `json:"amount"`
	Method      string       `json:"method,omitempty"` // cash | mpesa | bank ...
	Reference   string       `json:"reference,omitempty"`
	PaidAt      time.Time    `json:"paid_at"`
	Allocations []Allocation `json:"allocations"`

	Reversed      bool       `json:"reversed,omitempty"`
	ReversedAt    *time.Time `json:"reversed_at,omitempty"`
	ReversedBy    string     `json:"reversed_by,omitempty"`
	ReverseReason string     `json:"reverse_reason,omitempty"`
}

// ---------------------------------------------------------------------------
// Store (in-memory; swap for a database in production)
// ---------------------------------------------------------------------------

type Store struct {
	mu        sync.RWMutex
	borrowers map[string]*Borrower
	loans     map[string]*Loan
	bSeq      int
	lSeq      int
	rSeq      int
	path      string
	db        *sql.DB
	firestore  *firestore.Client
	users     map[string]*User
	uSeq      int
	auditLog  []AuditEntry
	aSeq      int
}

func NewStore(path string) *Store {
	return &Store{borrowers: map[string]*Borrower{}, loans: map[string]*Loan{}, users: map[string]*User{}, path: path}
}

// ---------------------------------------------------------------------------
// Persistence (JSON snapshot file, written atomically after every mutation)
// ---------------------------------------------------------------------------

type loanRecord struct {
	Loan       Loan          `json:"loan"`
	Schedule   []Installment `json:"schedule"`
	Repayments []Repayment   `json:"repayments"`
}

type snapshot struct {
	Borrowers []*Borrower  `json:"borrowers"`
	Loans     []loanRecord `json:"loans"`
	BSeq      int          `json:"b_seq"`
	LSeq      int          `json:"l_seq"`
	RSeq      int          `json:"r_seq"`
	Users     []userRecord `json:"users"`
	USeq      int          `json:"u_seq"`
	Audit     []AuditEntry `json:"audit"`
	ASeq      int          `json:"a_seq"`
}

// snapshotBytesLocked serializes the complete in-memory state. The caller must
// hold at least the read lock for the duration of this call.
func (st *Store) snapshotBytesLocked() ([]byte, error) {
	snap := snapshot{BSeq: st.bSeq, LSeq: st.lSeq, RSeq: st.rSeq, USeq: st.uSeq, ASeq: st.aSeq, Audit: st.auditLog}
	for _, u := range st.users {
		snap.Users = append(snap.Users, userRecord{User: *u, PasswordHash: u.PasswordHash})
	}
	for _, b := range st.borrowers {
		snap.Borrowers = append(snap.Borrowers, b)
	}
	for _, l := range st.loans {
		snap.Loans = append(snap.Loans, loanRecord{Loan: *l, Schedule: l.Schedule, Repayments: l.Repayments})
	}
	return json.Marshal(snap)
}

// save must be called with the write lock held.
func (st *Store) save() error {
	data, err := st.snapshotBytesLocked()
	if err != nil {
		return fmt.Errorf("serialize application state: %w", err)
	}
	if st.firestore != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, err := st.firestore.Collection("microlend").Doc("state").Set(ctx, map[string]any{
			"payload": string(data), "updated_at": firestore.ServerTimestamp,
		})
		if err != nil { return fmt.Errorf("persist Firestore state: %w", err) }
		return nil
	}
	if st.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := st.db.ExecContext(ctx, `
			INSERT INTO microlend_state (id, payload, updated_at)
			VALUES (1, $1::jsonb, NOW())
			ON CONFLICT (id) DO UPDATE SET payload = EXCLUDED.payload, updated_at = NOW()
		`, string(data))
		if err != nil {
			return fmt.Errorf("persist PostgreSQL state: %w", err)
		}
		return nil
	}
	if st.path == "" {
		return nil
	}
	tmp := st.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write state snapshot: %w", err)
	}
	if err := os.Rename(tmp, st.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("replace state snapshot: %w", err)
	}
	return nil
}

func (st *Store) load() error {
	var data []byte
	var err error
	if st.firestore != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		doc, getErr := st.firestore.Collection("microlend").Doc("state").Get(ctx)
		if status.Code(getErr) == codes.NotFound { return nil }
		if getErr != nil { return fmt.Errorf("read Firestore state: %w", getErr) }
		payload, ok := doc.Data()["payload"].(string)
		if !ok { return fmt.Errorf("Firestore state document has no valid payload") }
		data = []byte(payload)
	} else if st.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err = st.db.QueryRowContext(ctx, "SELECT payload FROM microlend_state WHERE id = 1").Scan(&data)
		if errors.Is(err, sql.ErrNoRows) {
			// Restore from normalized records when the legacy snapshot is absent.
			// Fail closed if the relational data is incomplete or inconsistent.
			_, restoreErr := loadNormalizedState(ctx, st)
			if restoreErr != nil {
				return fmt.Errorf("restore normalized PostgreSQL state: %w", restoreErr)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("read PostgreSQL state: %w", err)
		}
	} else {
		if st.path == "" {
			return nil
		}
		data, err = os.ReadFile(st.path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	st.bSeq, st.lSeq, st.rSeq = snap.BSeq, snap.LSeq, snap.RSeq
	st.uSeq, st.aSeq, st.auditLog = snap.USeq, snap.ASeq, snap.Audit
	for _, ur := range snap.Users {
		u := ur.User
		u.PasswordHash = ur.PasswordHash
		st.users[u.ID] = &u
	}
	for _, b := range snap.Borrowers {
		st.borrowers[b.ID] = b
	}
	for i := range snap.Loans {
		rec := snap.Loans[i]
		l := rec.Loan
		l.Schedule, l.Repayments = rec.Schedule, rec.Repayments
		if err := validateLoanMoney(&l); err != nil {
			return fmt.Errorf("invalid monetary data for loan %s: %w", l.ID, err)
		}
		st.loans[l.ID] = &l
	}
	return nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// toMinorUnits converts a monetary amount to integer cents using the
// application's explicit half-away-from-zero rounding rule. It rejects values
// that cannot be represented safely in int64 cents.
func toMinorUnits(v float64) (int64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, errors.New("money amount must be finite")
	}
	scaled := v * 100
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) || scaled >= float64(math.MaxInt64) || scaled < float64(math.MinInt64) {
		return 0, errors.New("money amount is outside the supported range")
	}
	// A tiny sign-aware epsilon compensates for binary representation of
	// decimal half-cent inputs such as 1.005 without changing cent values.
	return int64(math.Round(scaled + math.Copysign(1e-9, scaled))), nil
}

func maxInt64(a, b int64) int64 {
	if a > b { return a }
	return b
}

func fromMinorUnits(cents int64) float64 {
	return float64(cents) / 100
}

func validateNonNegativeMoney(field string, value float64) error {
	if value < 0 {
		return fmt.Errorf("%s must not be negative", field)
	}
	if _, err := toMinorUnits(value); err != nil {
		return fmt.Errorf("%s is not a valid monetary amount: %w", field, err)
	}
	if hasSubCentPrecision(value) {
		return fmt.Errorf("%s contains fractions of a cent", field)
	}
	return nil
}

// validateLoanMoney prevents corrupt legacy snapshots from being loaded and
// later silently treated as zero by cent-based reports or repayment logic.
func validateLoanMoney(l *Loan) error {
	if err := validateNonNegativeMoney("principal", l.Principal); err != nil { return err }
	if err := validateNonNegativeMoney("write_off_amount", l.WriteOffAmount); err != nil { return err }
	for i, in := range l.Schedule {
		prefix := fmt.Sprintf("schedule[%d]", i)
		for field, value := range map[string]float64{
			"principal": in.Principal, "interest": in.Interest, "total": in.Total,
			"paid_principal": in.PaidPrincipal, "paid_interest": in.PaidInterest,
			"penalty_accrued": in.PenaltyAccrued, "penalty_paid": in.PenaltyPaid,
			"outstanding": in.Outstanding,
		} {
			if err := validateNonNegativeMoney(prefix+"."+field, value); err != nil { return err }
		}
	}
	for i, rp := range l.Repayments {
		prefix := fmt.Sprintf("repayments[%d]", i)
		if err := validateNonNegativeMoney(prefix+".amount", rp.Amount); err != nil { return err }
		for j, allocation := range rp.Allocations {
			ap := fmt.Sprintf("%s.allocations[%d]", prefix, j)
			for field, value := range map[string]float64{
				"penalty": allocation.Penalty, "interest": allocation.Interest, "principal": allocation.Principal,
			} {
				if err := validateNonNegativeMoney(ap+"."+field, value); err != nil { return err }
			}
		}
	}
	return nil
}

// round2 is retained at the JSON/storage boundary while financial operations
// migrate incrementally to integer minor units.
func round2(v float64) float64 {
	cents, err := toMinorUnits(v)
	if err != nil {
		return v
	}
	return fromMinorUnits(cents)
}

func hasSubCentPrecision(v float64) bool {
	rounded := round2(v)
	return math.Abs(v-rounded) > 1e-8
}

func dateOnly(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func today() time.Time { return dateOnly(time.Now()) }

func parseDate(s string) (time.Time, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, errors.New("date must be in YYYY-MM-DD format")
	}
	return t, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid JSON body: %v", err)
	}
	// Reject a second JSON value or trailing garbage. Accepting only one
	// complete document keeps request parsing deterministic and auditable.
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("invalid JSON body: multiple JSON values are not allowed")
		}
		return fmt.Errorf("invalid JSON body: %v", err)
	}
	return nil
}

func asOfParam(r *http.Request) (time.Time, error) {
	if s := r.URL.Query().Get("as_of"); s != "" {
		return parseDate(s)
	}
	return today(), nil
}

// ---------------------------------------------------------------------------
// Schedule generation
// ---------------------------------------------------------------------------

func periodsPerYear(freq string) float64 {
	switch freq {
	case "weekly":
		return 52
	case "biweekly":
		return 26
	default:
		return 12
	}
}

func dueDate(start time.Time, freq string, n int) time.Time {
	switch freq {
	case "weekly":
		return start.AddDate(0, 0, 7*n)
	case "biweekly":
		return start.AddDate(0, 0, 14*n)
	default:
		return start.AddDate(0, n, 0)
	}
}

func buildSchedule(l *Loan, start time.Time) []Installment {
	n := l.TermInstallments
	rp := l.AnnualInterestRate / 100 / periodsPerYear(l.Frequency)
	sched := make([]Installment, 0, n)
	principalCents, err := toMinorUnits(l.Principal)
	if err != nil || n <= 0 {
		return sched
	}
	balance := principalCents

	var emiCents int64
	if l.InterestMethod == "reducing" && rp > 0 {
		emi := fromMinorUnits(principalCents) * rp / (1 - math.Pow(1+rp, -float64(n)))
		if converted, conversionErr := toMinorUnits(emi); conversionErr == nil {
			emiCents = converted
		}
	}
	basePrincipal := principalCents / int64(n)

	for i := 1; i <= n; i++ {
		var principal, interest int64
		switch {
		case l.InterestMethod == "flat":
			principal = basePrincipal
			if rp > 0 {
				interest, _ = toMinorUnits(fromMinorUnits(principalCents) * rp)
			}
		case rp == 0:
			principal = basePrincipal
		default:
			interest, _ = toMinorUnits(fromMinorUnits(balance) * rp)
			principal = emiCents - interest
			if principal < 0 {
				principal = 0
			}
		}
		if i == n {
			principal = balance // absorb every division/EMI rounding remainder
		}
		balance -= principal
		if balance < 0 {
			balance = 0
		}
		total := principal + interest
		sched = append(sched, Installment{
			Number: i, DueDate: dueDate(start, l.Frequency, i),
			Principal: fromMinorUnits(principal), Interest: fromMinorUnits(interest),
			Total: fromMinorUnits(total),
		})
	}
	return sched
}

// ---------------------------------------------------------------------------
// Penalty calculation
// ---------------------------------------------------------------------------

// accrue adds penalties to every overdue installment up to asOf (inclusive).
// Penalty = unpaid (principal+interest) * daily rate * overdue days, capped at
// PenaltyCapPercent of the installment total. Monetary arithmetic is performed
// in integer cents; the percentage calculation is rounded once per accrual.
func accrue(l *Loan, asOf time.Time) {
	toCents := func(v float64) int64 {
		n, err := toMinorUnits(v)
		if err != nil { return 0 }
		return n
	}
	for i := range l.Schedule {
		in := &l.Schedule[i]
		owed := toCents(in.Principal) + toCents(in.Interest) - toCents(in.PaidPrincipal) - toCents(in.PaidInterest)
		if owed <= 0 { continue }
		start := in.DueDate
		if in.LastAccrual.After(start) { start = in.LastAccrual }
		days := int(asOf.Sub(start).Hours() / 24)
		if days <= 0 { continue }
		pen, err := toMinorUnits(fromMinorUnits(owed) * l.PenaltyRateDaily / 100 * float64(days))
		if err != nil || pen < 0 { pen = 0 }
		maxPen, err := toMinorUnits(fromMinorUnits(toCents(in.Total)) * l.PenaltyCapPercent / 100)
		if err != nil || maxPen < 0 { maxPen = 0 }
		accrued := toCents(in.PenaltyAccrued)
		if accrued+pen > maxPen { pen = maxPen-accrued }
		if pen < 0 { pen = 0 }
		in.PenaltyAccrued = fromMinorUnits(accrued + pen)
		in.LastAccrual = start.AddDate(0, 0, days)
	}
}

// refresh fills derived monetary fields and status using integer-cent comparisons.
func refresh(l *Loan, asOf time.Time) {
	toCents := func(v float64) int64 {
		n, err := toMinorUnits(v)
		if err != nil { return 0 }
		return n
	}
	for i := range l.Schedule {
		in := &l.Schedule[i]
		piOwed := toCents(in.Principal) + toCents(in.Interest) - toCents(in.PaidPrincipal) - toCents(in.PaidInterest)
		penOwed := toCents(in.PenaltyAccrued) - toCents(in.PenaltyPaid)
		if piOwed < 0 { piOwed = 0 }
		if penOwed < 0 { penOwed = 0 }
		in.Outstanding = fromMinorUnits(piOwed + penOwed)
		in.DaysOverdue = 0
		switch {
		case piOwed == 0 && penOwed == 0:
			in.Status = "paid"
		case piOwed > 0 && asOf.After(in.DueDate):
			in.Status = "overdue"
			in.DaysOverdue = int(asOf.Sub(in.DueDate).Hours() / 24)
		case toCents(in.PaidPrincipal)+toCents(in.PaidInterest) > 0:
			in.Status = "partial"
		default:
			in.Status = "pending"
		}
	}
}

// view returns a copy of the loan with penalties accrued to asOf, safe to read.
func view(l *Loan, asOf time.Time) *Loan {
	c := *l
	c.Schedule = append([]Installment(nil), l.Schedule...)
	if l.WrittenOffAt != nil && asOf.After(*l.WrittenOffAt) {
		asOf = *l.WrittenOffAt
	}
	accrue(&c, asOf)
	refresh(&c, asOf)
	return &c
}

// ---------------------------------------------------------------------------
// Tracking
// ---------------------------------------------------------------------------

type Tracking struct {
	LoanID               string       `json:"loan_id"`
	Status               LoanStatus   `json:"status"`
	AsOf                 string       `json:"as_of"`
	Principal            float64      `json:"principal"`
	TotalScheduled       float64      `json:"total_scheduled"` // principal + interest
	TotalPaid            float64      `json:"total_paid"`
	PrincipalOutstanding float64      `json:"principal_outstanding"`
	InterestOutstanding  float64      `json:"interest_outstanding"`
	PenaltyAccrued       float64      `json:"penalty_accrued"`
	PenaltyPaid          float64      `json:"penalty_paid"`
	PenaltyOutstanding   float64      `json:"penalty_outstanding"`
	TotalOutstanding     float64      `json:"total_outstanding"`
	ArrearsAmount        float64      `json:"arrears_amount"` // overdue principal+interest
	OverdueInstallments  int          `json:"overdue_installments"`
	MaxDaysOverdue       int          `json:"max_days_overdue"`
	PaidInstallments     int          `json:"paid_installments"`
	ProgressPercent      float64      `json:"progress_percent"`
	NextDue              *Installment `json:"next_due,omitempty"`
	LastPaymentAt        *time.Time   `json:"last_payment_at,omitempty"`
}

func track(l *Loan, asOf time.Time) Tracking {
	v := view(l, asOf)
	t := Tracking{LoanID: v.ID, Status: v.Status, AsOf: asOf.Format("2006-01-02"), Principal: v.Principal}
	toCents := func(value float64) int64 {
		cents, err := toMinorUnits(value)
		if err != nil { return 0 }
		return cents
	}
	var scheduledPI, paidPI int64
	var principalOutstanding, interestOutstanding int64
	var penaltyAccrued, penaltyPaid, arrears, totalPaid int64
	for i := range v.Schedule {
		in := v.Schedule[i]
		principal, interest := toCents(in.Principal), toCents(in.Interest)
		paidPrincipal, paidInterest := toCents(in.PaidPrincipal), toCents(in.PaidInterest)
		scheduledPI += principal + interest
		paidPI += paidPrincipal + paidInterest
		principalOutstanding += principal - paidPrincipal
		interestOutstanding += interest - paidInterest
		penaltyAccrued += toCents(in.PenaltyAccrued)
		penaltyPaid += toCents(in.PenaltyPaid)
		if in.Status == "paid" { t.PaidInstallments++ }
		if in.Status == "overdue" {
			t.OverdueInstallments++
			arrears += principal + interest - paidPrincipal - paidInterest
			if in.DaysOverdue > t.MaxDaysOverdue { t.MaxDaysOverdue = in.DaysOverdue }
		}
		if t.NextDue == nil && in.Status != "paid" {
			c := in
			t.NextDue = &c
		}
	}
	for _, repayment := range v.Repayments {
		if repayment.Reversed { continue }
		totalPaid += toCents(repayment.Amount)
		p := repayment.PaidAt
		t.LastPaymentAt = &p
	}
	if principalOutstanding < 0 { principalOutstanding = 0 }
	if interestOutstanding < 0 { interestOutstanding = 0 }
	penaltyOutstanding := penaltyAccrued - penaltyPaid
	if penaltyOutstanding < 0 { penaltyOutstanding = 0 }
	t.TotalScheduled = fromMinorUnits(scheduledPI)
	t.PrincipalOutstanding = fromMinorUnits(principalOutstanding)
	t.InterestOutstanding = fromMinorUnits(interestOutstanding)
	t.PenaltyAccrued = fromMinorUnits(penaltyAccrued)
	t.PenaltyPaid = fromMinorUnits(penaltyPaid)
	t.PenaltyOutstanding = fromMinorUnits(penaltyOutstanding)
	t.TotalOutstanding = fromMinorUnits(principalOutstanding + interestOutstanding + penaltyOutstanding)
	t.ArrearsAmount = fromMinorUnits(arrears)
	t.TotalPaid = fromMinorUnits(totalPaid)
	if scheduledPI > 0 {
		t.ProgressPercent = round2(float64(paidPI) / float64(scheduledPI) * 100)
	}
	return t
}

// ---------------------------------------------------------------------------
// Server
// ---------------------------------------------------------------------------

type Server struct {
	st      *Store
	secret  []byte
	limiter *throttle
}

func NewServer(st *Store, secret []byte) *Server {
	return &Server{st: st, secret: secret, limiter: newThrottle()}
}

func sortUsers(u []*User) {
	sort.Slice(u, func(i, j int) bool { return u[i].CreatedAt.Before(u[j].CreatedAt) })
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if s.st.firestore != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			_, err := s.st.firestore.Collection("microlend").Doc("state").Get(ctx)
			if err != nil && status.Code(err) != codes.NotFound {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status":"unavailable","database":"disconnected"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"status":"ok","database":"firestore"})
			return
		}
		if s.st.db != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if err := s.st.db.PingContext(ctx); err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "database": "disconnected"})
				return
			}
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "connected"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "file"})
	})

	mux.HandleFunc("POST /auth/login", s.login)
	mux.HandleFunc("GET /auth/me", s.need(RoleOfficer, s.me))
	mux.HandleFunc("POST /auth/password", s.need(RoleOfficer, s.changePassword))
	mux.HandleFunc("GET /users", s.need(RoleAdmin, s.listUsers))
	mux.HandleFunc("POST /users", s.need(RoleAdmin, s.createUser))
	mux.HandleFunc("POST /users/{id}/active", s.need(RoleAdmin, s.setActive))
	mux.HandleFunc("GET /audit", s.need(RoleManager, s.auditLog))

	mux.HandleFunc("POST /borrowers", s.need(RoleOfficer, s.createBorrower))
	mux.HandleFunc("GET /borrowers", s.need(RoleOfficer, s.listBorrowers))
	mux.HandleFunc("GET /borrowers/{id}", s.need(RoleOfficer, s.getBorrower))
	mux.HandleFunc("GET /borrowers/{id}/loans", s.need(RoleOfficer, s.borrowerLoans))

	mux.HandleFunc("POST /loans", s.need(RoleOfficer, s.applyLoan))
	mux.HandleFunc("GET /loans", s.need(RoleOfficer, s.listLoans))
	mux.HandleFunc("GET /loans/{id}", s.need(RoleOfficer, s.getLoan))
	mux.HandleFunc("POST /loans/{id}/approve", s.need(RoleManager, s.approveLoan))
	mux.HandleFunc("POST /loans/{id}/reject", s.need(RoleManager, s.rejectLoan))
	mux.HandleFunc("POST /loans/{id}/disburse", s.need(RoleManager, s.disburseLoan))

	mux.HandleFunc("GET /loans/{id}/schedule", s.need(RoleOfficer, s.getSchedule))
	mux.HandleFunc("POST /loans/{id}/repayments", s.need(RoleOfficer, s.addRepayment))
	mux.HandleFunc("GET /loans/{id}/repayments", s.need(RoleOfficer, s.listRepayments))
	mux.HandleFunc("POST /loans/{id}/repayments/{rid}/reverse", s.need(RoleManager, s.reverseRepayment))
	mux.HandleFunc("POST /loans/{id}/writeoff", s.need(RoleManager, s.writeOff))
	mux.HandleFunc("GET /reminders", s.need(RoleOfficer, s.reminders))
	mux.HandleFunc("GET /loans/{id}/penalties", s.need(RoleOfficer, s.getPenalties))
	mux.HandleFunc("GET /loans/{id}/tracking", s.need(RoleOfficer, s.getTracking))

	mux.HandleFunc("GET /overdue", s.need(RoleOfficer, s.overdue))
	mux.HandleFunc("GET /portfolio", s.need(RoleOfficer, s.portfolio))
	return mux
}

// handler mounts the API under /api and, when STATIC_DIR is set, serves the built
// React app (with SPA fallback) from /. Without STATIC_DIR the API is also served at /
// so the Vite dev proxy (which strips /api) keeps working.
func (s *Server) handler() http.Handler {
	api := s.routes()
	top := http.NewServeMux()
	top.Handle("/api/", http.StripPrefix("/api", api))
	if dir := os.Getenv("STATIC_DIR"); dir != "" {
		top.Handle("/", spa(dir))
	} else {
		top.Handle("/", api)
	}
	return cors(logging(top))
}

func spa(dir string) http.Handler {
	fs := http.FileServer(http.Dir(dir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := filepath.Join(dir, filepath.Clean("/"+r.URL.Path))
		if fi, err := os.Stat(p); err != nil || fi.IsDir() {
			r.URL.Path = "/"
		}
		fs.ServeHTTP(w, r)
	})
}

// cors permits only explicitly configured browser origins. An empty
// CORS_ORIGIN keeps the default same-origin deployment model.
func cors(next http.Handler) http.Handler {
	allowed := make(map[string]struct{})
	for _, value := range strings.Split(os.Getenv("CORS_ORIGIN"), ",") {
		if origin := strings.TrimSpace(value); origin != "" {
			allowed[origin] = struct{}{}
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		_, permitted := allowed[origin]
		if origin != "" {
			w.Header().Add("Vary", "Origin")
		}
		if origin != "" && !permitted {
			if r.Method == http.MethodOptions {
				http.Error(w, "origin not allowed", http.StatusForbidden)
				return
			}
			// Requests without the CORS response header cannot be read by
			// browser JavaScript from an untrusted origin.
			next.ServeHTTP(w, r)
			return
		}
		if origin != "" && permitted {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Max-Age", "600")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func logging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s (%s)", r.Method, r.URL.Path, time.Since(start))
	})
}

// ----- Borrowers -----------------------------------------------------------

func (s *Server) createBorrower(w http.ResponseWriter, r *http.Request) {
	var in struct {
		FullName      string  `json:"full_name"`
		NationalID    string  `json:"national_id"`
		Phone         string  `json:"phone"`
		Address       string  `json:"address"`
		MonthlyIncome float64 `json:"monthly_income"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.FullName, in.NationalID, in.Phone = strings.TrimSpace(in.FullName), strings.TrimSpace(in.NationalID), strings.TrimSpace(in.Phone)
	if in.FullName == "" || in.NationalID == "" || in.Phone == "" {
		writeErr(w, 400, "full_name, national_id and phone are required")
		return
	}
	if in.MonthlyIncome < 0 {
		writeErr(w, 400, "monthly_income cannot be negative")
		return
	}

	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	for _, b := range s.st.borrowers {
		if b.NationalID == in.NationalID {
			writeErr(w, 409, "a borrower with this national_id already exists")
			return
		}
	}
	oldBSeq, oldASeq := s.st.bSeq, s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	s.st.bSeq++
	b := &Borrower{
		ID: fmt.Sprintf("B-%d", s.st.bSeq), FullName: in.FullName, NationalID: in.NationalID,
		Phone: in.Phone, Address: in.Address, MonthlyIncome: in.MonthlyIncome, CreatedAt: time.Now().UTC(),
	}
	s.st.borrowers[b.ID] = b
	s.audit(r, "borrower.create", b.ID, b.FullName)
	var saveErr error
	if s.st.db != nil {
		var payload []byte
		payload, saveErr = s.st.snapshotBytesLocked()
		if saveErr == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			saveErr = persistBorrowerAndSnapshotTx(ctx, s.st.db, b, payload)
			cancel()
		}
	} else {
		saveErr = s.st.save()
	}
	if saveErr != nil {
		delete(s.st.borrowers, b.ID)
		s.st.bSeq, s.st.aSeq, s.st.auditLog = oldBSeq, oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "borrower was not saved")
		return
	}
	writeJSON(w, 201, b)
}

func (s *Server) listBorrowers(w http.ResponseWriter, r *http.Request) {
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	out := make([]*Borrower, 0, len(s.st.borrowers))
	for _, b := range s.st.borrowers {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	writeJSON(w, 200, out)
}

func (s *Server) getBorrower(w http.ResponseWriter, r *http.Request) {
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	b, ok := s.st.borrowers[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "borrower not found")
		return
	}
	writeJSON(w, 200, b)
}

func (s *Server) borrowerLoans(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	if _, ok := s.st.borrowers[id]; !ok {
		writeErr(w, 404, "borrower not found")
		return
	}
	out := []*Loan{}
	for _, l := range s.st.loans {
		if l.BorrowerID == id {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AppliedAt.Before(out[j].AppliedAt) })
	writeJSON(w, 200, out)
}

// ----- Loans ---------------------------------------------------------------

// validateLoanApplicationTerms rejects non-finite and unsupported values before an
// application can enter the approval queue. Monetary principal is stored in cents.
func validateLoanApplicationTerms(principal, annualRate, penaltyRate, penaltyCap float64, term int, frequency, method string) error {
	if _, err := toMinorUnits(principal); err != nil || principal <= 0 || hasSubCentPrecision(principal) {
		return errors.New("principal must be a positive amount with cent precision")
	}
	if math.IsNaN(annualRate) || math.IsInf(annualRate, 0) || annualRate < 0 || annualRate > 200 {
		return errors.New("annual_interest_rate must be between 0 and 200")
	}
	if term < 1 || term > 120 {
		return errors.New("term_installments must be between 1 and 120")
	}
	if frequency != "weekly" && frequency != "biweekly" && frequency != "monthly" {
		return errors.New("frequency must be weekly, biweekly or monthly")
	}
	if method != "flat" && method != "reducing" {
		return errors.New("interest_method must be flat or reducing")
	}
	if math.IsNaN(penaltyRate) || math.IsInf(penaltyRate, 0) || penaltyRate < 0 || penaltyRate > 5 {
		return errors.New("penalty_rate_daily must be between 0 and 5 (percent)")
	}
	if math.IsNaN(penaltyCap) || math.IsInf(penaltyCap, 0) || penaltyCap < 0 || penaltyCap > 500 {
		return errors.New("penalty_cap_percent must be between 0 and 500")
	}
	return nil
}

func (s *Server) applyLoan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		BorrowerID         string   `json:"borrower_id"`
		Principal          float64  `json:"principal"`
		AnnualInterestRate float64  `json:"annual_interest_rate"`
		TermInstallments   int      `json:"term_installments"`
		Frequency          string   `json:"frequency"`
		InterestMethod     string   `json:"interest_method"`
		PenaltyRateDaily   *float64 `json:"penalty_rate_daily"`
		PenaltyCapPercent  *float64 `json:"penalty_cap_percent"`
		Purpose            string   `json:"purpose"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if in.Frequency == "" {
		in.Frequency = "monthly"
	}
	if in.InterestMethod == "" {
		in.InterestMethod = "reducing"
	}
	penRate, penCap := 0.1, 50.0
	if in.PenaltyRateDaily != nil {
		penRate = *in.PenaltyRateDaily
	}
	if in.PenaltyCapPercent != nil {
		penCap = *in.PenaltyCapPercent
	}

	if err := validateLoanApplicationTerms(in.Principal, in.AnnualInterestRate, penRate, penCap, in.TermInstallments, in.Frequency, in.InterestMethod); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}

	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if _, ok := s.st.borrowers[in.BorrowerID]; !ok {
		writeErr(w, 404, "borrower not found")
		return
	}
	for _, l := range s.st.loans {
		if l.BorrowerID == in.BorrowerID &&
			(l.Status == StatusPending || l.Status == StatusApproved || l.Status == StatusActive) {
			writeErr(w, 409, fmt.Sprintf("borrower already has an open loan (%s, %s)", l.ID, l.Status))
			return
		}
	}
	oldLSeq, oldASeq := s.st.lSeq, s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	s.st.lSeq++
	l := &Loan{
		ID: fmt.Sprintf("L-%d", s.st.lSeq), BorrowerID: in.BorrowerID, Principal: round2(in.Principal),
		AnnualInterestRate: in.AnnualInterestRate, TermInstallments: in.TermInstallments,
		Frequency: in.Frequency, InterestMethod: in.InterestMethod,
		PenaltyRateDaily: penRate, PenaltyCapPercent: penCap, Purpose: in.Purpose,
		Status: StatusPending, AppliedAt: time.Now().UTC(), CreatedBy: userFrom(r).Username,
	}
	s.st.loans[l.ID] = l
	s.audit(r, "loan.apply", l.ID, fmt.Sprintf("borrower %s, principal %.2f", l.BorrowerID, l.Principal))
	var saveErr error
	if s.st.db != nil {
		var payload []byte
		payload, saveErr = s.st.snapshotBytesLocked()
		if saveErr == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			saveErr = persistLoanAndSnapshotTx(ctx, s.st.db, s.st.borrowers[l.BorrowerID], l, payload)
			cancel()
		}
	} else {
		saveErr = s.st.save()
	}
	if saveErr != nil {
		delete(s.st.loans, l.ID)
		s.st.lSeq, s.st.aSeq, s.st.auditLog = oldLSeq, oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "loan application was not saved")
		return
	}
	writeJSON(w, 201, l)
}

func (s *Server) listLoans(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	out := []*Loan{}
	for _, l := range s.st.loans {
		if status == "" || string(l.Status) == status {
			out = append(out, l)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AppliedAt.Before(out[j].AppliedAt) })
	writeJSON(w, 200, out)
}

func (s *Server) getLoan(w http.ResponseWriter, r *http.Request) {
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) approveLoan(w http.ResponseWriter, r *http.Request) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	if l.Status != StatusPending {
		writeErr(w, 409, "only pending loans can be approved (current status: "+string(l.Status)+")")
		return
	}
	if u := userFrom(r); l.CreatedBy == u.Username && u.Role != RoleAdmin {
		writeErr(w, 403, "four-eyes rule: you cannot approve a loan you created")
		return
	}
	oldLoan := cloneLoanForRollback(l)
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	now := time.Now().UTC()
	l.Status, l.ApprovedAt, l.ApprovedBy = StatusApproved, &now, userFrom(r).Username
	s.audit(r, "loan.approve", l.ID, "")
	if err := s.saveLoanMutationLocked(l); err != nil {
		*l = oldLoan
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "loan approval was not saved")
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) rejectLoan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	if l.Status != StatusPending {
		writeErr(w, 409, "only pending loans can be rejected (current status: "+string(l.Status)+")")
		return
	}
	oldLoan := cloneLoanForRollback(l)
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	l.Status, l.RejectionReason = StatusRejected, in.Reason
	s.audit(r, "loan.reject", l.ID, in.Reason)
	if err := s.saveLoanMutationLocked(l); err != nil {
		*l = oldLoan
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "loan rejection was not saved")
		return
	}
	writeJSON(w, 200, l)
}

func (s *Server) disburseLoan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Date string `json:"date"` // optional YYYY-MM-DD disbursement date
	}
	if r.ContentLength != 0 {
		if err := decode(r, &in); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
	}
	start := today()
	if in.Date != "" {
		d, err := parseDate(in.Date)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		start = d
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	if l.Status != StatusApproved {
		writeErr(w, 409, "only approved loans can be disbursed (current status: "+string(l.Status)+")")
		return
	}
	// An approved loan must carry its approval evidence and must not already
	// contain disbursement metadata or a generated schedule. Fail closed if
	// stored state is inconsistent rather than generating a second schedule.
	if l.ApprovedAt == nil || strings.TrimSpace(l.ApprovedBy) == "" {
		writeErr(w, 409, "loan approval evidence is incomplete; disbursement is unavailable")
		return
	}
	if l.DisbursedAt != nil || len(l.Schedule) != 0 {
		writeErr(w, 409, "loan already has disbursement data; manual reconciliation is required")
		return
	}
	oldLoan := cloneLoanForRollback(l)
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	l.Schedule = buildSchedule(l, start)
	for i := range l.Schedule {
		l.Schedule[i].LastAccrual = l.Schedule[i].DueDate
	}
	t := start
	l.Status, l.DisbursedAt, l.DisbursedBy = StatusActive, &t, userFrom(r).Username
	s.audit(r, "loan.disburse", l.ID, fmt.Sprintf("%.2f on %s", l.Principal, start.Format("2006-01-02")))
	if err := s.saveLoanMutationLocked(l); err != nil {
		*l = oldLoan
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "loan disbursement was not saved")
		return
	}
	writeJSON(w, 200, map[string]any{"loan": l, "schedule": view(l, today()).Schedule})
}

// ----- Schedule, repayments, penalties, tracking -------------------------------

func (s *Server) loanView(w http.ResponseWriter, r *http.Request) (*Loan, time.Time, bool) {
	asOf, err := asOfParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return nil, asOf, false
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return nil, asOf, false
	}
	return view(l, asOf), asOf, true
}

func (s *Server) getSchedule(w http.ResponseWriter, r *http.Request) {
	v, _, ok := s.loanView(w, r)
	if !ok {
		return
	}
	if len(v.Schedule) == 0 {
		writeErr(w, 409, "schedule is generated when the loan is disbursed")
		return
	}
	var totalInterest, totalPayable int64
	for _, in := range v.Schedule {
		interest, _ := toMinorUnits(in.Interest)
		payable, _ := toMinorUnits(in.Total)
		totalInterest += interest
		totalPayable += payable
	}
	writeJSON(w, 200, map[string]any{
		"loan_id": v.ID, "total_interest": fromMinorUnits(totalInterest),
		"total_payable": fromMinorUnits(totalPayable), "installments": v.Schedule,
	})
}

func (s *Server) addRepayment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Amount    float64 `json:"amount"`
		Method    string  `json:"method"`
		Reference string  `json:"reference"`
		PaidAt    string  `json:"paid_at"` // optional YYYY-MM-DD
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if in.Amount <= 0 {
		writeErr(w, 400, "amount must be greater than 0")
		return
	}
	if hasSubCentPrecision(in.Amount) {
		writeErr(w, 400, "amount must not contain fractions of a cent")
		return
	}
	// Normalize the accepted request once so all downstream allocation and
	// persistence paths receive the same cent-precision value.
	in.Amount = round2(in.Amount)
	paidAt := today()
	if in.PaidAt != "" {
		d, err := parseDate(in.PaidAt)
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		paidAt = d
	}

	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	if l.Status != StatusActive {
		writeErr(w, 409, "repayments can only be made on active loans (current status: "+string(l.Status)+")")
		return
	}
	if l.DisbursedAt == nil {
		writeErr(w, 409, "loan has no disbursement date; repayment recording is unavailable")
		return
	}
	if paidAt.Before(*l.DisbursedAt) {
		writeErr(w, 400, "paid_at cannot be before the disbursement date")
		return
	}
	if last := lastActiveRepayment(l); last != nil && paidAt.Before(dateOnly(last.PaidAt)) {
		writeErr(w, 400, "paid_at cannot be before the previous repayment date")
		return
	}

	oldLoan := cloneLoanForRollback(l)
	oldRepaymentSeq, oldAuditSeq := s.st.rSeq, s.st.aSeq
	oldAuditLog := append([]AuditEntry(nil), s.st.auditLog...)
	accrue(l, paidAt)
	refresh(l, paidAt)
	var totalOwedCents int64
	for _, inst := range l.Schedule {
		owedCents, err := toMinorUnits(inst.Outstanding)
		if err != nil {
			*l = oldLoan
			s.st.rSeq, s.st.aSeq = oldRepaymentSeq, oldAuditSeq
			s.st.auditLog = oldAuditLog
			writeErr(w, 500, "loan outstanding balance is invalid")
			return
		}
		totalOwedCents += owedCents
	}
	amountCents, _ := toMinorUnits(in.Amount)
	if amountCents > totalOwedCents {
		totalOwed := fromMinorUnits(totalOwedCents)
		*l = oldLoan
		s.st.rSeq, s.st.aSeq = oldRepaymentSeq, oldAuditSeq
		s.st.auditLog = oldAuditLog
		writeErr(w, 422, fmt.Sprintf("amount exceeds total outstanding balance of %.2f", totalOwed))
		return
	}

	allocs := allocate(l, in.Amount)

	s.st.rSeq++
	rep := Repayment{
		ID: fmt.Sprintf("R-%d", s.st.rSeq), LoanID: l.ID, Amount: round2(in.Amount),
		Method: in.Method, Reference: in.Reference, PaidAt: paidAt, Allocations: allocs,
	}
	l.Repayments = append(l.Repayments, rep)
	s.audit(r, "repayment.record", l.ID, fmt.Sprintf("%s %.2f", rep.ID, rep.Amount))

	refresh(l, paidAt)
	complete := true
	for _, inst := range l.Schedule {
		if inst.Status != "paid" {
			complete = false
			break
		}
	}
	if complete {
		now := time.Now().UTC()
		l.Status, l.CompletedAt = StatusCompleted, &now
	}
	if s.st.db != nil {
		borrower := s.st.borrowers[l.BorrowerID]
		if borrower == nil {
			*l = oldLoan
			s.st.rSeq, s.st.aSeq = oldRepaymentSeq, oldAuditSeq
			s.st.auditLog = oldAuditLog
			writeErr(w, http.StatusInternalServerError, "loan borrower record is missing")
			return
		}
		payload, err := s.st.snapshotBytesLocked()
		if err != nil {
			*l = oldLoan
			s.st.rSeq, s.st.aSeq = oldRepaymentSeq, oldAuditSeq
			s.st.auditLog = oldAuditLog
			writeErr(w, http.StatusInternalServerError, "repayment could not be serialized")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
		err = persistLoanAndSnapshotTx(ctx, s.st.db, borrower, l, payload)
		cancel()
		if err != nil {
			*l = oldLoan
			s.st.rSeq, s.st.aSeq = oldRepaymentSeq, oldAuditSeq
			s.st.auditLog = oldAuditLog
			writeErr(w, http.StatusServiceUnavailable, "repayment was not saved; no changes were committed")
			return
		}
	} else if err := s.st.save(); err != nil {
		*l = oldLoan
		s.st.rSeq, s.st.aSeq = oldRepaymentSeq, oldAuditSeq
		s.st.auditLog = oldAuditLog
		writeErr(w, http.StatusServiceUnavailable, "repayment was not saved; no changes were committed")
		return
	}
	writeJSON(w, 201, map[string]any{"repayment": rep, "loan_status": l.Status})
}

func (s *Server) listRepayments(w http.ResponseWriter, r *http.Request) {
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	reps := l.Repayments
	if reps == nil {
		reps = []Repayment{}
	}
	writeJSON(w, 200, reps)
}

func (s *Server) getPenalties(w http.ResponseWriter, r *http.Request) {
	v, asOf, ok := s.loanView(w, r)
	if !ok {
		return
	}
	type row struct {
		Installment    int     `json:"installment"`
		DueDate        string  `json:"due_date"`
		DaysOverdue    int     `json:"days_overdue"`
		OverdueAmount  float64 `json:"overdue_amount"`
		PenaltyAccrued float64 `json:"penalty_accrued"`
		PenaltyPaid    float64 `json:"penalty_paid"`
		PenaltyDue     float64 `json:"penalty_due"`
		CapReached     bool    `json:"cap_reached"`
	}
	rows := []row{}
	var accruedTotal, paidTotal int64
	toCents := func(value float64) int64 {
		cents, err := toMinorUnits(value)
		if err != nil { return 0 }
		return cents
	}
	for _, in := range v.Schedule {
		if in.PenaltyAccrued == 0 && in.DaysOverdue == 0 {
			continue
		}
		rows = append(rows, row{
			Installment: in.Number, DueDate: in.DueDate.Format("2006-01-02"), DaysOverdue: in.DaysOverdue,
			OverdueAmount: fromMinorUnits(maxInt64(0, toCents(in.Principal)+toCents(in.Interest)-toCents(in.PaidPrincipal)-toCents(in.PaidInterest))),
			PenaltyAccrued: in.PenaltyAccrued, PenaltyPaid: in.PenaltyPaid,
			PenaltyDue: fromMinorUnits(maxInt64(0, toCents(in.PenaltyAccrued)-toCents(in.PenaltyPaid))),
			CapReached: toCents(in.PenaltyAccrued) >= toCents(fromMinorUnits(toCents(in.Total))*v.PenaltyCapPercent/100),
		})
		accruedTotal += toCents(in.PenaltyAccrued)
		paidTotal += toCents(in.PenaltyPaid)
	}
	writeJSON(w, 200, map[string]any{
		"loan_id": v.ID, "as_of": asOf.Format("2006-01-02"),
		"penalty_rate_daily_percent": v.PenaltyRateDaily, "penalty_cap_percent": v.PenaltyCapPercent,
		"total_accrued": fromMinorUnits(accruedTotal), "total_paid": fromMinorUnits(paidTotal),
		"total_due": fromMinorUnits(maxInt64(0, accruedTotal-paidTotal)), "installments": rows,
	})
}

func (s *Server) getTracking(w http.ResponseWriter, r *http.Request) {
	asOf, err := asOfParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	writeJSON(w, 200, track(l, asOf))
}

// ----- Portfolio -------------------------------------------------------------

func (s *Server) overdue(w http.ResponseWriter, r *http.Request) {
	asOf, err := asOfParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	out := []Tracking{}
	for _, l := range s.st.loans {
		if l.Status != StatusActive {
			continue
		}
		if t := track(l, asOf); t.OverdueInstallments > 0 {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MaxDaysOverdue > out[j].MaxDaysOverdue })
	writeJSON(w, 200, out)
}

func (s *Server) portfolio(w http.ResponseWriter, r *http.Request) {
	asOf, err := asOfParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()

	toCents := func(value float64) int64 {
		cents, err := toMinorUnits(value)
		if err != nil { return 0 }
		return cents
	}
	counts := map[LoanStatus]int{}
	var writtenOff, disbursed, principalOut, interestOut, penOut, arrears, collected, par int64
	var atRisk int
	for _, l := range s.st.loans {
		counts[l.Status]++
		if l.Status == StatusWrittenOff {
			writtenOff += toCents(l.WriteOffAmount)
		}
		if l.Status != StatusActive && l.Status != StatusCompleted { continue }
		disbursed += toCents(l.Principal)
		t := track(l, asOf)
		collected += toCents(t.TotalPaid)
		if l.Status == StatusActive {
			principalOut += toCents(t.PrincipalOutstanding)
			interestOut += toCents(t.InterestOutstanding)
			penOut += toCents(t.PenaltyOutstanding)
			arrears += toCents(t.ArrearsAmount)
			if t.OverdueInstallments > 0 {
				atRisk++
				par += toCents(t.PrincipalOutstanding)
			}
		}
	}
	parPct := 0.0
	if principalOut > 0 {
		parPct = round2(float64(par) / float64(principalOut) * 100)
	}
	writeJSON(w, 200, map[string]any{
		"as_of": asOf.Format("2006-01-02"), "borrowers": len(s.st.borrowers),
		"loans_by_status": counts, "total_disbursed": fromMinorUnits(disbursed),
		"total_collected": fromMinorUnits(collected), "principal_outstanding": fromMinorUnits(principalOut),
		"interest_outstanding": fromMinorUnits(interestOut), "penalty_outstanding": fromMinorUnits(penOut),
		"arrears_amount": fromMinorUnits(arrears), "written_off_amount": fromMinorUnits(writtenOff), "loans_overdue": atRisk,
		"portfolio_at_risk_percent": parPct,
	})
}

// ---------------------------------------------------------------------------


func applyMigrations(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`); err != nil {
		return fmt.Errorf("create migration ledger: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil { return err }
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(2026120801)"); err != nil {
		return fmt.Errorf("lock migrations: %w", err)
	}
	var applied bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = 1)").Scan(&applied); err != nil {
		return err
	}
	if !applied {
		sqlBytes, err := migrationFS.ReadFile("migrations/001_normalized_schema.sql")
		if err != nil { return fmt.Errorf("read migration 1: %w", err) }
		if _, err := tx.ExecContext(ctx, string(sqlBytes)); err != nil {
			return fmt.Errorf("apply migration 1: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES (1)"); err != nil {
			return fmt.Errorf("record migration 1: %w", err)
		}
	}
	if err := tx.Commit(); err != nil { return fmt.Errorf("commit migrations: %w", err) }
	return nil
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	dataFile := os.Getenv("DATA_FILE")
	if dataFile == "" {
		dataFile = "data.json"
	}
	st := NewStore(dataFile)
	if serviceAccount := strings.TrimSpace(os.Getenv("FIREBASE_SERVICE_ACCOUNT_JSON")); serviceAccount != "" {
		projectID := strings.TrimSpace(os.Getenv("FIREBASE_PROJECT_ID"))
		if projectID == "" { log.Fatal("FIREBASE_PROJECT_ID is required when Firebase credentials are configured") }
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		client, err := firestore.NewClient(ctx, projectID, option.WithCredentialsJSON([]byte(serviceAccount)))
		if err != nil { cancel(); log.Fatalf("configure Firebase Firestore: %v", err) }
		if _, err := client.Collection("microlend").Doc("state").Get(ctx); err != nil && status.Code(err) != codes.NotFound {
			cancel(); log.Fatalf("connect to Firebase Firestore: %v", err)
		}
		cancel()
		st.firestore = client
		log.Printf("Firebase Firestore persistence enabled")
	} else if databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL")); databaseURL != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		db, err := sql.Open("pgx", databaseURL)
		if err != nil {
			cancel()
			log.Fatalf("configure PostgreSQL: %v", err)
		}
		if err := db.PingContext(ctx); err != nil {
			cancel()
			log.Fatalf("connect to PostgreSQL: %v", err)
		}
		if err := applyMigrations(ctx, db); err != nil {
			cancel()
			log.Fatalf("initialize PostgreSQL schema: %v", err)
		}
		cancel()
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		st.db = db
		log.Printf("PostgreSQL persistence enabled")
	} else {
		if strings.EqualFold(os.Getenv("APP_ENV"), "production") {
			log.Fatal("production requires persistent storage: configure DATABASE_URL or Firebase credentials; local JSON storage is not safe for production")
		}
		log.Printf("WARNING: no database configured; using local JSON persistence for development only")
	}
	if err := st.load(); err != nil {
		log.Fatalf("loading application state: %v", err)
	}
	if len(os.Args) > 1 && os.Args[1] == "--backfill-normalized" {
		if st.db == nil {
			log.Fatal("--backfill-normalized requires DATABASE_URL; no data was changed")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := backfillNormalized(ctx, st.db, st)
		cancel()
		if err != nil {
			log.Fatalf("normalized data backfill failed (safe to rerun): %v", err)
		}
		log.Printf("normalized data backfill complete: %d borrowers, %d loans, %d users, %d audit events; legacy snapshot retained",
			len(st.borrowers), len(st.loans), len(st.users), len(st.auditLog))
		return
	}
	user, pass := os.Getenv("ADMIN_USERNAME"), os.Getenv("ADMIN_PASSWORD")
	if user == "" {
		user = "admin"
	}
	if pass == "" {
		if strings.EqualFold(os.Getenv("APP_ENV"), "production") {
			log.Fatal("ADMIN_PASSWORD must be set when APP_ENV=production")
		}
		pass = "admin12345"
		log.Printf("WARNING: using the development admin password; set ADMIN_PASSWORD before exposing this service")
	}
	if ensureAdmin(st, user, pass) {
		log.Printf("created initial admin account %q - change this password immediately (set ADMIN_PASSWORD to choose one)", user)
	}
	srv := NewServer(st, loadSecret())
	httpServer := &http.Server{
		Addr:              ":" + port,
		Handler:           srv.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	log.Printf("Microfinance Loan API listening on :%s", port)
	log.Fatal(httpServer.ListenAndServe())
}
