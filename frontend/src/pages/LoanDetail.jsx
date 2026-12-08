import { useState } from "react";
import { api, money, fdate } from "../api.js";
import { useLoad } from "../hooks.js";
import { Badge, Field, Notice, Stat } from "../components.jsx";
import { downloadCsv } from "../csv.js";

export default function LoanDetail({ id, asOf, user, back }) {
  const loan = useLoad(() => api.loan(id), [id]);
  const active = loan.data && ["active", "completed", "written_off"].includes(loan.data.status);
  const tracking = useLoad(() => (active ? api.tracking(id, asOf) : Promise.resolve(null)), [id, asOf, loan.data?.status]);
  const schedule = useLoad(() => (active ? api.schedule(id, asOf) : Promise.resolve(null)), [id, asOf, loan.data?.status]);
  const penalties = useLoad(() => (active ? api.penalties(id, asOf) : Promise.resolve(null)), [id, asOf, loan.data?.status]);
  const reps = useLoad(() => (active ? api.repayments(id) : Promise.resolve([])), [id, loan.data?.status]);

  const [msg, setMsg] = useState({ error: "", ok: "" });
  const [pay, setPay] = useState({ amount: "", method: "mpesa", reference: "", paid_at: "" });
  const [disbDate, setDisbDate] = useState("");
  const [reason, setReason] = useState("");
  const isManager = user.role !== "officer";
  const ask = (what) => (window.prompt(`${what}\n\nReason (required):`) || "").trim();

  const refreshAll = () => {
    loan.reload(); tracking.reload(); schedule.reload(); penalties.reload(); reps.reload();
  };

  async function act(fn, okText) {
    try {
      await fn();
      setMsg({ ok: okText, error: "" });
      refreshAll();
    } catch (e) {
      setMsg({ error: e.message, ok: "" });
    }
  }

  if (loan.loading && !loan.data) return <p>Loading…</p>;
  if (loan.error) return <Notice error={loan.error} />;
  const l = loan.data;
  const t = tracking.data;

  return (
    <section>
      <button className="link" onClick={back}>← Back to loans</button>
      <h2>
        Loan {l.id} <Badge>{l.status}</Badge>
      </h2>
      <p className="muted">
        Borrower {l.borrower_id} · {money(l.principal)} at {l.annual_interest_rate}% ({l.interest_method}) ·{" "}
        {l.term_installments} {l.frequency} installments · penalty {l.penalty_rate_daily}%/day (cap {l.penalty_cap_percent}%)
        {l.purpose ? ` · ${l.purpose}` : ""}
        {l.created_by ? ` · applied by ${l.created_by}` : ""}
        {l.approved_by ? ` · approved by ${l.approved_by}` : ""}
        {l.disbursed_by ? ` · disbursed by ${l.disbursed_by}` : ""}
      </p>
      <Notice {...msg} />

      {l.status === "pending" && user.role === "officer" && <p className="muted">Awaiting manager approval.</p>}
      {l.status === "pending" && user.role !== "officer" && (
        <div className="card row">
          <button className="primary" onClick={() => act(() => api.approve(id), "Loan approved")}>Approve</button>
          <input placeholder="Rejection reason" value={reason} onChange={(e) => setReason(e.target.value)} />
          <button className="danger" onClick={() => window.confirm("Reject this application?") && act(() => api.reject(id, reason), "Loan rejected")}>Reject</button>
        </div>
      )}
      {l.status === "approved" && user.role === "officer" && <p className="muted">Approved — awaiting disbursement by a manager.</p>}
      {l.status === "approved" && user.role !== "officer" && (
        <div className="card row">
          <Field label="Disbursement date (optional)">
            <input type="date" value={disbDate} onChange={(e) => setDisbDate(e.target.value)} />
          </Field>
          <button className="primary" onClick={() => window.confirm(`Disburse ${money(l.principal)} and generate the schedule?`) && act(() => api.disburse(id, disbDate), "Loan disbursed, schedule generated")}>
            Disburse
          </button>
        </div>
      )}
      {l.status === "active" && isManager && (
        <div className="card row">
          <span className="muted">Uncollectable?</span>
          <button
            className="danger"
            onClick={() => {
              const why = ask("Write off this loan? Penalties stop accruing and no further repayments are accepted.");
              if (why) act(() => api.writeOff(id, why), "Loan written off");
            }}
          >
            Write off loan
          </button>
        </div>
      )}
      {l.status === "written_off" && (
        <div className="notice error">
          Written off on {fdate(l.written_off_at)} ({money(l.write_off_amount)} outstanding): {l.write_off_reason}
        </div>
      )}
      {l.status === "rejected" && <p>Rejected: {l.rejection_reason || "no reason given"}</p>}

      {t && (
        <>
          <h3>Tracking <small>as of {t.as_of}</small></h3>
          <div className="grid">
            <Stat label="Total outstanding" value={money(t.total_outstanding)} />
            <Stat label="Principal outstanding" value={money(t.principal_outstanding)} />
            <Stat label="Interest outstanding" value={money(t.interest_outstanding)} />
            <Stat label="Penalty outstanding" value={money(t.penalty_outstanding)} tone="warn" />
            <Stat label="Arrears" value={money(t.arrears_amount)} tone={t.arrears_amount > 0 ? "danger" : ""} />
            <Stat label="Max days overdue" value={t.max_days_overdue} tone={t.max_days_overdue > 0 ? "danger" : ""} />
            <Stat label="Paid so far" value={money(t.total_paid)} />
            <Stat label="Installments paid" value={`${t.paid_installments} / ${l.term_installments}`} />
          </div>
          <div className="progress"><div style={{ width: `${Math.min(t.progress_percent, 100)}%` }} /></div>
          <p className="muted">
            {t.progress_percent}% repaid{t.next_due ? ` · next due #${t.next_due.number} on ${fdate(t.next_due.due_date)} (${money(t.next_due.outstanding)})` : ""}
          </p>
        </>
      )}

      {l.status === "active" && (
        <form
          className="card form"
          onSubmit={(e) => {
            e.preventDefault();
            act(
              () => api.repay(id, { ...pay, amount: Number(pay.amount), paid_at: pay.paid_at || undefined }),
              "Repayment recorded"
            ).then(() => setPay({ ...pay, amount: "", reference: "" }));
          }}
        >
          <h3>Record repayment</h3>
          <Field label="Amount"><input required type="number" min="0.01" step="0.01" value={pay.amount} onChange={(e) => setPay({ ...pay, amount: e.target.value })} /></Field>
          <Field label="Method">
            <select value={pay.method} onChange={(e) => setPay({ ...pay, method: e.target.value })}>
              <option>mpesa</option><option>cash</option><option>bank</option>
            </select>
          </Field>
          <Field label="Reference"><input value={pay.reference} onChange={(e) => setPay({ ...pay, reference: e.target.value })} /></Field>
          <Field label="Payment date (optional)"><input type="date" value={pay.paid_at} onChange={(e) => setPay({ ...pay, paid_at: e.target.value })} /></Field>
          <button className="primary">Record payment</button>
          <p className="muted">Payments clear the oldest installment first: penalty → interest → principal.</p>
        </form>
      )}

      {schedule.data && (
        <>
          <h3>Repayment schedule</h3>
          <p className="muted">
            Total interest {money(schedule.data.total_interest)} · total payable {money(schedule.data.total_payable)}
          </p>
          <button
            className="link"
            onClick={() =>
              downloadCsv(`${l.id}-schedule.csv`, [
                ["#", "due", "principal", "interest", "installment", "paid", "penalty_due", "outstanding", "status"],
                ...schedule.data.installments.map((i) => [i.number, fdate(i.due_date), i.principal, i.interest, i.total, i.paid_principal + i.paid_interest, (i.penalty_accrued - i.penalty_paid).toFixed(2), i.outstanding, i.status]),
              ])
            }
          >
            Export schedule CSV
          </button>
          <div className="scroll">
            <table>
              <thead><tr><th>#</th><th>Due</th><th>Principal</th><th>Interest</th><th>Installment</th><th>Paid (P+I)</th><th>Penalty</th><th>Outstanding</th><th>Status</th></tr></thead>
              <tbody>
                {schedule.data.installments.map((i) => (
                  <tr key={i.number}>
                    <td>{i.number}</td><td>{fdate(i.due_date)}</td><td>{money(i.principal)}</td>
                    <td>{money(i.interest)}</td><td>{money(i.total)}</td>
                    <td>{money(i.paid_principal + i.paid_interest)}</td>
                    <td>{money(i.penalty_accrued - i.penalty_paid)}</td>
                    <td>{money(i.outstanding)}</td>
                    <td><Badge>{i.status}</Badge>{i.days_overdue > 0 && <small> {i.days_overdue}d</small>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}

      {penalties.data && penalties.data.installments.length > 0 && (
        <>
          <h3>Penalties</h3>
          <p className="muted">
            Accrued {money(penalties.data.total_accrued)} · paid {money(penalties.data.total_paid)} · due {money(penalties.data.total_due)}
          </p>
          <table>
            <thead><tr><th>#</th><th>Due date</th><th>Days overdue</th><th>Overdue amount</th><th>Accrued</th><th>Paid</th><th>Due</th><th>Cap</th></tr></thead>
            <tbody>
              {penalties.data.installments.map((p) => (
                <tr key={p.installment}>
                  <td>{p.installment}</td><td>{p.due_date}</td><td>{p.days_overdue}</td>
                  <td>{money(p.overdue_amount)}</td><td>{money(p.penalty_accrued)}</td>
                  <td>{money(p.penalty_paid)}</td><td>{money(p.penalty_due)}</td>
                  <td>{p.cap_reached ? "reached" : "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}

      {reps.data?.length > 0 && (
        <>
          <h3>Repayment history</h3>
          <table>
            <thead><tr><th>ID</th><th>Date</th><th>Amount</th><th>Method</th><th>Reference</th><th>Allocation</th><th></th></tr></thead>
            <tbody>
              {reps.data.map((r) => (
                <tr key={r.id} className={r.reversed ? "reversed" : ""}>
                  <td>{r.id}</td><td>{fdate(r.paid_at)}</td><td>{money(r.amount)}</td>
                  <td>{r.method || "—"}</td><td>{r.reference || "—"}</td>
                  <td>
                    {r.allocations.map((a) => (
                      <div key={a.installment} className="muted">
                        #{a.installment}: pen {money(a.penalty)}, int {money(a.interest)}, prin {money(a.principal)}
                      </div>
                    ))}
                  </td>
                  <td>
                    {r.reversed ? (
                      <span className="muted">Reversed by {r.reversed_by}: {r.reverse_reason}</span>
                    ) : (
                      isManager && ["active", "completed"].includes(l.status) && (
                        <button
                          className="link"
                          onClick={() => {
                            const why = ask(`Reverse repayment ${r.id} of ${money(r.amount)}? The schedule and penalties will be recalculated.`);
                            if (why) act(() => api.reverseRepayment(id, r.id, why), `Repayment ${r.id} reversed`);
                          }}
                        >
                          Reverse
                        </button>
                      )
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </section>
  );
}
