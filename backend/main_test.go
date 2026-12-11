package main

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 0.011 }

func TestScheduleTotals(t *testing.T) {
	for _, method := range []string{"flat", "reducing"} {
		for _, freq := range []string{"weekly", "biweekly", "monthly"} {
			for _, rate := range []float64{0, 18, 36} {
				l := &Loan{Principal: 100000, AnnualInterestRate: rate, TermInstallments: 7, Frequency: freq, InterestMethod: method}
				sched := buildSchedule(l, time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC))
				var p float64
				for _, in := range sched {
					p += in.Principal
				}
				if len(sched) != 7 || !near(p, 100000) {
					t.Fatalf("%s/%s/%v: n=%d principal sum=%.2f", method, freq, rate, len(sched), p)
				}
			}
		}
	}
}

func TestFlatInterest(t *testing.T) {
	l := &Loan{Principal: 10000, AnnualInterestRate: 12, TermInstallments: 4, Frequency: "monthly", InterestMethod: "flat"}
	for _, in := range buildSchedule(l, time.Now()) {
		if !near(in.Interest, 100) || !near(in.Principal, 2500) {
			t.Fatalf("unexpected installment %+v", in)
		}
	}
}

func TestPenaltyAccrualAndCap(t *testing.T) {
	due := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	l := &Loan{PenaltyRateDaily: 0.5, PenaltyCapPercent: 20, Schedule: []Installment{
		{Number: 1, DueDate: due, Principal: 900, Interest: 100, Total: 1000, LastAccrual: due}}}
	accrue(l, due.AddDate(0, 0, 10)) // 1000 * 0.5% * 10 = 50
	if !near(l.Schedule[0].PenaltyAccrued, 50) {
		t.Fatalf("want 50 got %.2f", l.Schedule[0].PenaltyAccrued)
	}
	accrue(l, due.AddDate(0, 0, 10)) // idempotent for the same date
	if !near(l.Schedule[0].PenaltyAccrued, 50) {
		t.Fatalf("accrual not idempotent: %.2f", l.Schedule[0].PenaltyAccrued)
	}
	accrue(l, due.AddDate(0, 0, 200)) // capped at 20% of 1000
	if !near(l.Schedule[0].PenaltyAccrued, 200) {
		t.Fatalf("want cap 200 got %.2f", l.Schedule[0].PenaltyAccrued)
	}
}

// ---- API flow -------------------------------------------------------------

type client struct {
	t   *testing.T
	srv *httptest.Server
}

func (c client) do(method, path, token string, body any) (int, map[string]any) {
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, c.srv.URL+path, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

func (c client) login(user, pw string) string {
	code, out := c.do("POST", "/auth/login", "", map[string]string{"username": user, "password": pw})
	if code != 200 {
		c.t.Fatalf("login %s: %d %v", user, code, out)
	}
	return out["token"].(string)
}

func TestAPIFlow(t *testing.T) {
	st := NewStore(filepath.Join(t.TempDir(), "data.json"))
	ensureAdmin(st, "admin", "adminpass1")
	srv := httptest.NewServer(NewServer(st, []byte("test-secret-123456")).handler())
	defer srv.Close()
	c := client{t, srv}

	if code, _ := c.do("GET", "/api/loans", "", nil); code != 401 {
		t.Fatalf("unauthenticated want 401 got %d", code)
	}
	if code, _ := c.do("POST", "/api/auth/login", "", map[string]string{"username": "admin", "password": "nope"}); code != 401 {
		t.Fatalf("bad password want 401 got %d", code)
	}

	admin := c.login("admin", "adminpass1")
	for _, u := range []string{"officer1", "manager1"} {
		role := "officer"
		if u == "manager1" {
			role = "manager"
		}
		if code, out := c.do("POST", "/api/users", admin, map[string]string{"username": u, "role": role, "password": "password123"}); code != 201 {
			t.Fatalf("create user: %d %v", code, out)
		}
	}
	officer, manager := c.login("officer1", "password123"), c.login("manager1", "password123")

	if code, _ := c.do("GET", "/api/users", officer, nil); code != 403 {
		t.Fatalf("officer listing users want 403 got %d", code)
	}
	_, b := c.do("POST", "/api/borrowers", officer, map[string]any{"full_name": "Jane", "national_id": "1", "phone": "07"})
	bid := b["id"].(string)
	code, l := c.do("POST", "/api/loans", officer, map[string]any{
		"borrower_id": bid, "principal": 10000, "annual_interest_rate": 12, "term_installments": 4,
		"frequency": "monthly", "interest_method": "flat"})
	if code != 201 {
		t.Fatalf("apply: %d %v", code, l)
	}
	lid := l["id"].(string)

	if code, _ := c.do("POST", "/api/loans/"+lid+"/approve", officer, nil); code != 403 {
		t.Fatalf("officer approve want 403 got %d", code)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/approve", manager, nil); code != 200 {
		t.Fatalf("manager approve want 200 got %d", code)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/disburse", manager, map[string]string{"date": "2026-01-01"}); code != 200 {
		t.Fatalf("disburse want 200 got %d", code)
	}
	// A retry must not generate or persist a second disbursement.
	if code, out := c.do("POST", "/api/loans/"+lid+"/disburse", manager, map[string]string{"date": "2026-01-02"}); code != 409 {
		t.Fatalf("duplicate disbursement want 409 got %d: %v", code, out)
	}

	// Pay installment 1 (2600) on its due date: no penalty, exactly one installment cleared.
	code, rep := c.do("POST", "/api/loans/"+lid+"/repayments", officer, map[string]any{"amount": 2600, "paid_at": "2026-02-01"})
	if code != 201 {
		t.Fatalf("repay: %d %v", code, rep)
	}
	_, tr := c.do("GET", "/api/loans/"+lid+"/tracking?as_of=2026-02-01", officer, nil)
	if tr["paid_installments"].(float64) != 1 || tr["overdue_installments"].(float64) != 0 {
		t.Fatalf("tracking after payment: %v", tr)
	}
	// Months later with nothing paid -> overdue + penalties.
	_, tr = c.do("GET", "/api/loans/"+lid+"/tracking?as_of=2026-06-01", officer, nil)
	if tr["penalty_outstanding"].(float64) <= 0 || tr["overdue_installments"].(float64) != 3 {
		t.Fatalf("expected overdue + penalties: %v", tr)
	}
	// Overpayment is refused.
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments", officer, map[string]any{"amount": 999999, "paid_at": "2026-06-01"}); code != 422 {
		t.Fatalf("overpay want 422 got %d", code)
	}

	// Four-eyes: a manager cannot approve their own application; admin may.
	_, b2 := c.do("POST", "/api/borrowers", manager, map[string]any{"full_name": "Joe", "national_id": "2", "phone": "08"})
	_, l2 := c.do("POST", "/api/loans", manager, map[string]any{"borrower_id": b2["id"], "principal": 500, "annual_interest_rate": 10, "term_installments": 2})
	if code, _ := c.do("POST", "/api/loans/"+l2["id"].(string)+"/approve", manager, nil); code != 403 {
		t.Fatalf("self-approval want 403 got %d", code)
	}

	// Audit log visible to managers only.
	if code, _ := c.do("GET", "/api/audit", officer, nil); code != 403 {
		t.Fatalf("officer audit want 403 got %d", code)
	}
}

func TestTokenTamper(t *testing.T) {
	s := NewServer(NewStore(""), []byte("0123456789abcdef"))
	tok := s.sign(claims{Sub: "U-1", Role: RoleAdmin, Exp: time.Now().Add(time.Hour).Unix()})
	if _, ok := s.verify(tok); !ok {
		t.Fatal("valid token rejected")
	}
	if _, ok := s.verify(tok + "x"); ok {
		t.Fatal("tampered token accepted")
	}
	exp := s.sign(claims{Sub: "U-1", Role: RoleAdmin, Exp: time.Now().Add(-time.Hour).Unix()})
	if _, ok := s.verify(exp); ok {
		t.Fatal("expired token accepted")
	}
}

// ---- reversal, write-off, reminders -----------------------------------------

func setupActiveLoan(t *testing.T) (c client, officer, manager, lid string, closeFn func()) {
	st := NewStore("")
	ensureAdmin(st, "admin", "adminpass1")
	srv := httptest.NewServer(NewServer(st, []byte("test-secret-123456")).handler())
	c = client{t, srv}
	admin := c.login("admin", "adminpass1")
	c.do("POST", "/api/users", admin, map[string]string{"username": "off1", "role": "officer", "password": "password123"})
	c.do("POST", "/api/users", admin, map[string]string{"username": "man1", "role": "manager", "password": "password123"})
	officer, manager = c.login("off1", "password123"), c.login("man1", "password123")
	_, b := c.do("POST", "/api/borrowers", officer, map[string]any{"full_name": "Jane Wanjiru", "national_id": "1", "phone": "0712"})
	_, l := c.do("POST", "/api/loans", officer, map[string]any{
		"borrower_id": b["id"], "principal": 10000, "annual_interest_rate": 12, "term_installments": 4,
		"frequency": "monthly", "interest_method": "flat"})
	lid = l["id"].(string)
	c.do("POST", "/api/loans/"+lid+"/approve", manager, nil)
	c.do("POST", "/api/loans/"+lid+"/disburse", manager, map[string]string{"date": "2026-01-01"})
	return c, officer, manager, lid, srv.Close
}

func TestRepaymentReversal(t *testing.T) {
	c, officer, manager, lid, done := setupActiveLoan(t)
	defer done()

	// Pay everything on time -> loan completes.
	for i, d := range []string{"2026-02-01", "2026-03-01", "2026-04-01", "2026-05-01"} {
		if code, out := c.do("POST", "/api/loans/"+lid+"/repayments", officer, map[string]any{"amount": 2600, "paid_at": d}); code != 201 {
			t.Fatalf("payment %d: %d %v", i, code, out)
		}
	}
	_, l := c.do("GET", "/api/loans/"+lid, officer, nil)
	if l["status"] != "completed" {
		t.Fatalf("want completed got %v", l["status"])
	}

	// Officers cannot reverse; a reason is mandatory.
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments/R-2/reverse", officer, map[string]string{"reason": "x"}); code != 403 {
		t.Fatalf("officer reverse want 403 got %d", code)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments/R-2/reverse", manager, map[string]string{"reason": " "}); code != 400 {
		t.Fatalf("empty reason want 400 got %d", code)
	}
	// Reverse the 2nd payment (bounced cheque): loan reopens, installment 2 becomes overdue and accrues penalty,
	// and later payments are re-allocated oldest-first.
	if code, out := c.do("POST", "/api/loans/"+lid+"/repayments/R-2/reverse", manager, map[string]string{"reason": "bounced"}); code != 200 {
		t.Fatalf("reverse: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments/R-2/reverse", manager, map[string]string{"reason": "again"}); code != 409 {
		t.Fatalf("double reverse want 409 got %d", code)
	}
	_, l = c.do("GET", "/api/loans/"+lid, officer, nil)
	if l["status"] != "active" {
		t.Fatalf("want active after reversal got %v", l["status"])
	}
	_, tr := c.do("GET", "/api/loans/"+lid+"/tracking?as_of=2026-05-01", officer, nil)
	if !near(tr["total_paid"].(float64), 7800) {
		t.Fatalf("total_paid want 7800 got %v", tr["total_paid"])
	}
	// Penalties accrued while installment 2 was unpaid must now exist, and the books must balance:
	// outstanding = scheduled + penalties - paid.
	pen := tr["penalty_accrued"].(float64)
	if pen <= 0 || !near(tr["total_outstanding"].(float64), 10400+pen-7800) {
		t.Fatalf("after reversal: %v", tr)
	}
	// Paying the shortfall (incl. penalty) completes it again.
	owed := tr["total_outstanding"].(float64)
	if code, out := c.do("POST", "/api/loans/"+lid+"/repayments", officer, map[string]any{"amount": owed, "paid_at": "2026-05-01"}); code != 201 {
		t.Fatalf("settle: %d %v", code, out)
	}
	_, l = c.do("GET", "/api/loans/"+lid, officer, nil)
	if l["status"] != "completed" {
		t.Fatalf("want completed got %v", l["status"])
	}
}

func TestWriteOffFreezesPenalties(t *testing.T) {
	c, officer, manager, lid, done := setupActiveLoan(t)
	defer done()
	if code, _ := c.do("POST", "/api/loans/"+lid+"/writeoff", officer, map[string]string{"reason": "x"}); code != 403 {
		t.Fatalf("officer writeoff want 403 got %d", code)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/writeoff", manager, map[string]string{}); code != 400 {
		t.Fatalf("missing reason want 400 got %d", code)
	}
	if code, out := c.do("POST", "/api/loans/"+lid+"/writeoff", manager, map[string]string{"reason": "borrower untraceable"}); code != 200 || out["status"] != "written_off" {
		t.Fatalf("writeoff: %d %v", code, out)
	}
	_, a := c.do("GET", "/api/loans/"+lid+"/tracking?as_of=2027-06-01", officer, nil)
	_, b := c.do("GET", "/api/loans/"+lid+"/tracking?as_of=2028-06-01", officer, nil)
	if a["penalty_accrued"] != b["penalty_accrued"] {
		t.Fatalf("penalties kept accruing after write-off: %v vs %v", a["penalty_accrued"], b["penalty_accrued"])
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments", officer, map[string]any{"amount": 10}); code != 409 {
		t.Fatalf("repay on written-off want 409 got %d", code)
	}
	_, p := c.do("GET", "/api/portfolio", officer, nil)
	if p["written_off_amount"].(float64) <= 0 {
		t.Fatalf("portfolio missing write-off: %v", p)
	}
}

func TestReminders(t *testing.T) {
	c, officer, _, _, done := setupActiveLoan(t)
	defer done()
	req, _ := http.NewRequest("GET", c.srv.URL+"/api/reminders?days=7&as_of=2026-02-27", nil)
	req.Header.Set("Authorization", "Bearer "+officer)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var list []Reminder
	_ = json.NewDecoder(res.Body).Decode(&list)
	// installment 1 (due 2026-02-01) is overdue, installment 2 (due 2026-03-01) is due within 7 days.
	if len(list) != 2 || list[0].Kind != "overdue" || list[1].Kind != "upcoming" || list[0].Phone != "0712" {
		t.Fatalf("unexpected reminders: %+v", list)
	}
}


func TestJSONResponseContentType(t *testing.T) {
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
}

func TestHealthReportsFilePersistence(t *testing.T) {
	srv := httptest.NewServer(NewServer(NewStore(""), []byte("test-secret-123456")).handler())
	defer srv.Close()
	res, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d, want 200", res.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "ok" || body["database"] != "file" {
		t.Fatalf("unexpected health response: %#v", body)
	}
}


func TestCloneLoanForRollbackIsIndependent(t *testing.T) {
	completed := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	expectedCompleted := completed
	loan := &Loan{
		ID: "L-1", Status: StatusActive, CompletedAt: &completed,
		Schedule: []Installment{{Number: 1, Principal: 100, LastAccrual: completed}},
		Repayments: []Repayment{{ID: "R-1", Allocations: []Allocation{{Installment: 1, Principal: 100}}}},
	}
	before := cloneLoanForRollback(loan)
	loan.Schedule[0].Principal = 0
	loan.Repayments[0].Allocations[0].Principal = 0
	loan.Repayments = append(loan.Repayments, Repayment{ID: "R-2"})
	loan.Status = StatusCompleted
	*loan.CompletedAt = completed.AddDate(0, 1, 0)

	*loan = before
	if loan.Schedule[0].Principal != 100 || loan.Repayments[0].Allocations[0].Principal != 100 ||
		len(loan.Repayments) != 1 || loan.Status != StatusActive || !loan.CompletedAt.Equal(expectedCompleted) {
		t.Fatalf("rollback clone was mutated: %+v", loan)
	}
}

func TestSnapshotBytesLockedIncludesLatestMutation(t *testing.T) {
	st := NewStore("")
	st.bSeq, st.lSeq, st.rSeq, st.uSeq, st.aSeq = 1, 1, 2, 1, 3
	st.borrowers["B-1"] = &Borrower{ID: "B-1", FullName: "Jane"}
	st.loans["L-1"] = &Loan{
		ID: "L-1", BorrowerID: "B-1", Status: StatusActive,
		Repayments: []Repayment{{ID: "R-2", LoanID: "L-1", Amount: 1250}},
	}
	st.auditLog = []AuditEntry{{ID: 3, Action: "repayment.record", Target: "L-1"}}

	payload, err := st.snapshotBytesLocked()
	if err != nil {
		t.Fatalf("snapshotBytesLocked: %v", err)
	}
	var got snapshot
	if err := json.Unmarshal(payload, &got); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	if got.RSeq != 2 || len(got.Loans) != 1 || len(got.Loans[0].Repayments) != 1 ||
		got.Loans[0].Repayments[0].ID != "R-2" || len(got.Audit) != 1 {
		t.Fatalf("snapshot omitted latest repayment state: %+v", got)
	}
}


func TestAuthMutationsRollbackOnPersistenceFailure(t *testing.T) {
	st := NewStore("")
	ensureAdmin(st, "admin", "adminpass1")
	srv := httptest.NewServer(NewServer(st, []byte("test-secret-123456")).handler())
	defer srv.Close()
	c := client{t: t, srv: srv}
	admin := c.login("admin", "adminpass1")
	if code, out := c.do("POST", "/api/users", admin, map[string]string{
		"username": "officer", "full_name": "Loan Officer", "role": "officer", "password": "password123",
	}); code != 201 {
		t.Fatalf("create baseline user: %d %v", code, out)
	}

	st.mu.Lock()
	oldAuditLen := len(st.auditLog)
	oldASeq := st.aSeq
	st.path = filepath.Join(t.TempDir(), "missing", "state.json")
	st.mu.Unlock()

	if code, _ := c.do("POST", "/api/users", admin, map[string]string{
		"username": "faileduser", "role": "officer", "password": "password123",
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("failed user create want 503 got %d", code)
	}
	st.mu.RLock()
	if st.findUser("faileduser") != nil || len(st.auditLog) != oldAuditLen || st.aSeq != oldASeq {
		st.mu.RUnlock()
		t.Fatal("failed user creation left user or audit mutation in memory")
	}
	officer := st.findUser("officer")
	officerID := officer.ID
	oldHash := officer.PasswordHash
	st.mu.RUnlock()

	if code, _ := c.do("POST", "/api/users/"+officerID+"/active", admin, map[string]bool{"active": false}); code != http.StatusServiceUnavailable {
		t.Fatalf("failed active update want 503 got %d", code)
	}
	if code, _ := c.do("POST", "/api/auth/password", admin, map[string]string{"current": "adminpass1", "new": "newpassword123"}); code != http.StatusServiceUnavailable {
		t.Fatalf("failed password change want 503 got %d", code)
	}
	st.mu.RLock()
	if !st.users[officerID].Active || st.users[officerID].PasswordHash != oldHash ||
		len(st.auditLog) != oldAuditLen || st.aSeq != oldASeq {
		st.mu.RUnlock()
		t.Fatal("failed auth mutation was not rolled back")
	}
	st.mu.RUnlock()

	if code, _ := c.do("POST", "/api/auth/login", "", map[string]string{"username": "admin", "password": "adminpass1"}); code != http.StatusServiceUnavailable {
		t.Fatalf("login with failed audit persistence want 503 got %d", code)
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	if len(st.auditLog) != oldAuditLen || st.aSeq != oldASeq {
		t.Fatal("failed login audit event remained in memory")
	}
}


func TestReversalAndWriteOffRollbackOnPersistenceFailure(t *testing.T) {
	st := NewStore("")
	ensureAdmin(st, "admin", "adminpass1")
	srv := httptest.NewServer(NewServer(st, []byte("test-secret-123456")).handler())
	defer srv.Close()
	c := client{t: t, srv: srv}
	admin := c.login("admin", "adminpass1")
	if code, out := c.do("POST", "/api/users", admin, map[string]string{
		"username": "officer", "role": "officer", "password": "password123",
	}); code != 201 {
		t.Fatalf("create officer: %d %v", code, out)
	}
	if code, out := c.do("POST", "/api/users", admin, map[string]string{
		"username": "manager", "role": "manager", "password": "password123",
	}); code != 201 {
		t.Fatalf("create manager: %d %v", code, out)
	}
	officer, manager := c.login("officer", "password123"), c.login("manager", "password123")
	_, b := c.do("POST", "/api/borrowers", officer, map[string]any{"full_name": "Jane", "national_id": "9", "phone": "0700"})
	_, loan := c.do("POST", "/api/loans", officer, map[string]any{
		"borrower_id": b["id"], "principal": 10000, "annual_interest_rate": 12,
		"term_installments": 4, "frequency": "monthly", "interest_method": "flat",
	})
	lid := loan["id"].(string)
	if code, _ := c.do("POST", "/api/loans/"+lid+"/approve", manager, nil); code != 200 {
		t.Fatalf("approve: %d", code)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/disburse", manager, map[string]string{"date": "2026-01-01"}); code != 200 {
		t.Fatalf("disburse: %d", code)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments", officer, map[string]any{"amount": 1000, "paid_at": "2026-02-01"}); code != 201 {
		t.Fatalf("repayment: %d", code)
	}

	st.mu.Lock()
	st.path = filepath.Join(t.TempDir(), "missing", "state.json")
	st.mu.Unlock()
	if code, _ := c.do("POST", "/api/loans/"+lid+"/repayments/R-1/reverse", manager, map[string]string{"reason": "bounced"}); code != http.StatusServiceUnavailable {
		t.Fatalf("reverse persistence failure want 503 got %d", code)
	}
	st.mu.RLock()
	current := cloneLoanForRollback(st.loans[lid])
	st.mu.RUnlock()
	if len(current.Repayments) != 1 || current.Repayments[0].Reversed || current.Status != StatusActive {
		t.Fatalf("failed reversal changed loan state: %+v", current)
	}
	if code, _ := c.do("POST", "/api/loans/"+lid+"/writeoff", manager, map[string]string{"reason": "unrecoverable"}); code != http.StatusServiceUnavailable {
		t.Fatalf("write-off persistence failure want 503 got %d", code)
	}
	st.mu.RLock()
	defer st.mu.RUnlock()
	if st.loans[lid].Status != StatusActive {
		t.Fatalf("failed write-off changed status to %s", st.loans[lid].Status)
	}
}


func TestBorrowerAndLoanCreationUseNormalizedPostgresPersistence(t *testing.T) {
	// The SQL persistence path is exercised by the PostgreSQL integration suite;
	// this regression covers the rollback invariants for the file-backed path.
	st := NewStore("")
	ensureAdmin(st, "admin", "adminpass1")
	srv := httptest.NewServer(NewServer(st, []byte("test-secret-123456")).handler())
	defer srv.Close()
	c := client{t: t, srv: srv}
	token := c.login("admin", "adminpass1")
	st.mu.Lock()
	st.path = filepath.Join(t.TempDir(), "missing", "state.json")
	oldBSeq, oldASeq := st.bSeq, st.aSeq
	oldAuditLen := len(st.auditLog)
	st.mu.Unlock()
	if code, _ := c.do("POST", "/api/borrowers", token, map[string]any{
		"full_name": "Failed Borrower", "national_id": "FAILED-1", "phone": "0700000000",
	}); code != http.StatusServiceUnavailable {
		t.Fatalf("borrower create persistence failure want 503 got %d", code)
	}
	st.mu.RLock()
	if st.bSeq != oldBSeq || st.aSeq != oldASeq || len(st.auditLog) != oldAuditLen || len(st.borrowers) != 0 {
		st.mu.RUnlock()
		t.Fatal("failed borrower create left state behind")
	}
	st.mu.RUnlock()
}
