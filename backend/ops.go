package main

import (
	"errors"
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// allocate applies a payment to the schedule, oldest installment first:
// penalty -> interest -> principal. Penalties must already be accrued to the payment date.
func allocate(l *Loan, amount float64) []Allocation {
	// Allocation is a monetary operation: convert every value to integer cents
	// before comparing, subtracting, or distributing it.
	remaining, err := toMinorUnits(amount)
	if err != nil || remaining <= 0 {
		return nil
	}
	cents := func(v float64) int64 {
		n, conversionErr := toMinorUnits(v)
		if conversionErr != nil {
			return 0
		}
		return n
	}
	asMoney := func(v int64) float64 { return fromMinorUnits(v) }

	var allocs []Allocation
	for i := range l.Schedule {
		if remaining <= 0 {
			break
		}
		inst := &l.Schedule[i]
		a := Allocation{Installment: inst.Number}
		pay := func(owed int64) int64 {
			if owed < 0 {
				owed = 0
			}
			x := remaining
			if x > owed {
				x = owed
			}
			remaining -= x
			return x
		}
		a.Penalty = asMoney(pay(cents(inst.PenaltyAccrued) - cents(inst.PenaltyPaid)))
		a.Interest = asMoney(pay(cents(inst.Interest) - cents(inst.PaidInterest)))
		a.Principal = asMoney(pay(cents(inst.Principal) - cents(inst.PaidPrincipal)))
		inst.PenaltyPaid = asMoney(cents(inst.PenaltyPaid) + cents(a.Penalty))
		inst.PaidInterest = asMoney(cents(inst.PaidInterest) + cents(a.Interest))
		inst.PaidPrincipal = asMoney(cents(inst.PaidPrincipal) + cents(a.Principal))
		if cents(a.Penalty)+cents(a.Interest)+cents(a.Principal) > 0 {
			allocs = append(allocs, a)
		}
	}
	return allocs
}

func lastActiveRepayment(l *Loan) *Repayment {
	for i := len(l.Repayments) - 1; i >= 0; i-- {
		if !l.Repayments[i].Reversed {
			return &l.Repayments[i]
		}
	}
	return nil
}

// rebuild resets the schedule and replays every non-reversed repayment in order, so
// penalties and allocations are exactly what they would have been without the reversed payment.
func rebuild(l *Loan) error {
	if l == nil {
		return errors.New("cannot rebuild a nil loan")
	}
	if l.DisbursedAt == nil {
		return errors.New("cannot rebuild repayments without a disbursement date")
	}
	for i := range l.Schedule {
		in := &l.Schedule[i]
		in.PaidPrincipal, in.PaidInterest, in.PenaltyAccrued, in.PenaltyPaid = 0, 0, 0, 0
		in.LastAccrual = in.DueDate
	}
	asOf := *l.DisbursedAt
	for i := range l.Repayments {
		rp := &l.Repayments[i]
		if rp.Reversed {
			continue // keep its original allocations as history
		}
		d := dateOnly(rp.PaidAt)
		accrue(l, d)
		rp.Allocations = allocate(l, rp.Amount)
		asOf = d
	}
	refresh(l, asOf)
	complete := true
	for _, in := range l.Schedule {
		if in.Status != "paid" {
			complete = false
			break
		}
	}
	if l.Status == StatusCompleted && !complete {
		l.Status, l.CompletedAt = StatusActive, nil
	}
	return nil
}

// saveLoanMutationLocked persists a loan mutation and its audit snapshot together.
// The caller must hold the store write lock.
func (s *Server) saveLoanMutationLocked(l *Loan) error {
	if s.st.db == nil {
		return s.st.save()
	}
	b := s.st.borrowers[l.BorrowerID]
	if b == nil {
		return fmt.Errorf("borrower %s not found for loan %s", l.BorrowerID, l.ID)
	}
	payload, err := s.st.snapshotBytesLocked()
	if err != nil {
		return fmt.Errorf("serialize application state: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return persistLoanAndSnapshotTx(ctx, s.st.db, b, l, payload)
}

// ---------------------------------------------------------------------------
// Repayment reversal (manager+)
// ---------------------------------------------------------------------------

func (s *Server) reverseRepayment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		writeErr(w, 400, "a reason is required to reverse a repayment")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	if l.Status != StatusActive && l.Status != StatusCompleted {
		writeErr(w, 409, "repayments can only be reversed on active or completed loans")
		return
	}
	if l.DisbursedAt == nil {
		writeErr(w, 409, "loan has no disbursement date; repayment reversal is unavailable")
		return
	}
	var rp *Repayment
	for i := range l.Repayments {
		if l.Repayments[i].ID == r.PathValue("rid") {
			rp = &l.Repayments[i]
		}
	}
	if rp == nil {
		writeErr(w, 404, "repayment not found")
		return
	}
	if rp.Reversed {
		writeErr(w, 409, "repayment is already reversed")
		return
	}
	oldLoan := cloneLoanForRollback(l)
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	now := time.Now().UTC()
	rp.Reversed, rp.ReversedAt, rp.ReversedBy, rp.ReverseReason = true, &now, userFrom(r).Username, in.Reason
	if err := rebuild(l); err != nil {
		*l = oldLoan
		writeErr(w, http.StatusConflict, "repayment reversal could not be safely replayed: "+err.Error())
		return
	}
	s.audit(r, "repayment.reverse", l.ID, fmt.Sprintf("%s %.2f: %s", rp.ID, rp.Amount, in.Reason))
	if err := s.saveLoanMutationLocked(l); err != nil {
		*l = oldLoan
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "repayment reversal was not saved; no changes were committed")
		return
	}
	writeJSON(w, 200, map[string]any{"repayment": rp, "loan_status": l.Status})
}

// ---------------------------------------------------------------------------
// Write-off (manager+)
// ---------------------------------------------------------------------------

func (s *Server) writeOff(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Reason == "" {
		writeErr(w, 400, "a reason is required to write off a loan")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	l, ok := s.st.loans[r.PathValue("id")]
	if !ok {
		writeErr(w, 404, "loan not found")
		return
	}
	if l.Status != StatusActive {
		writeErr(w, 409, "only active loans can be written off (current status: "+string(l.Status)+")")
		return
	}
	oldLoan := cloneLoanForRollback(l)
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	d := today()
	t := track(l, d)
	l.Status, l.WrittenOffAt, l.WriteOffReason, l.WriteOffAmount = StatusWrittenOff, &d, in.Reason, t.TotalOutstanding
	s.audit(r, "loan.writeoff", l.ID, fmt.Sprintf("%.2f: %s", t.TotalOutstanding, in.Reason))
	if err := s.saveLoanMutationLocked(l); err != nil {
		*l = oldLoan
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "loan write-off was not saved; no changes were committed")
		return
	}
	writeJSON(w, 200, l)
}

// ---------------------------------------------------------------------------
// Reminders: overdue and soon-due installments with ready-to-send messages
// ---------------------------------------------------------------------------

type Reminder struct {
	LoanID      string  `json:"loan_id"`
	BorrowerID  string  `json:"borrower_id"`
	Name        string  `json:"name"`
	Phone       string  `json:"phone"`
	Installment int     `json:"installment"`
	DueDate     string  `json:"due_date"`
	Amount      float64 `json:"amount"`
	DaysOverdue int     `json:"days_overdue"`
	Kind        string  `json:"kind"` // overdue | upcoming
	Message     string  `json:"message"`
}

func (s *Server) reminders(w http.ResponseWriter, r *http.Request) {
	days := 7
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 60 {
			writeErr(w, 400, "days must be between 0 and 60")
			return
		}
		days = n
	}
	asOf, err := asOfParam(r)
	if err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	out := []Reminder{}
	for _, l := range s.st.loans {
		if l.Status != StatusActive {
			continue
		}
		b := s.st.borrowers[l.BorrowerID]
		if b == nil {
			continue
		}
		first := strings.Fields(b.FullName)
		greet := b.FullName
		if len(first) > 0 {
			greet = first[0]
		}
		v := view(l, asOf)
		for _, in := range v.Schedule {
			if in.Status == "paid" {
				continue
			}
			rem := Reminder{
				LoanID: l.ID, BorrowerID: b.ID, Name: b.FullName, Phone: b.Phone,
				Installment: in.Number, DueDate: in.DueDate.Format("2006-01-02"),
				Amount: in.Outstanding, DaysOverdue: in.DaysOverdue,
			}
			switch {
			case in.Status == "overdue":
				rem.Kind = "overdue"
				rem.Message = fmt.Sprintf("Dear %s, your loan %s installment #%d (due %s) is %d day(s) overdue. Amount due incl. penalties: KES %.2f. Please pay today to stop further penalties.",
					greet, l.ID, in.Number, rem.DueDate, in.DaysOverdue, in.Outstanding)
			case in.DueDate.Sub(asOf) <= time.Duration(days)*24*time.Hour:
				rem.Kind = "upcoming"
				rem.Message = fmt.Sprintf("Dear %s, a reminder that your loan %s installment #%d of KES %.2f is due on %s. Thank you.",
					greet, l.ID, in.Number, in.Outstanding, rem.DueDate)
			default:
				continue
			}
			out = append(out, rem)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == "overdue"
		}
		if out[i].DaysOverdue != out[j].DaysOverdue {
			return out[i].DaysOverdue > out[j].DaysOverdue
		}
		return out[i].DueDate < out[j].DueDate
	})
	writeJSON(w, 200, out)
}
