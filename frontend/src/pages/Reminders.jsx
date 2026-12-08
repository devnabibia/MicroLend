import { useState } from "react";
import { api, money } from "../api.js";
import { useLoad } from "../hooks.js";
import { Badge, Notice } from "../components.jsx";
import { downloadCsv } from "../csv.js";

export default function Reminders({ asOf, openLoan }) {
  const [days, setDays] = useState(7);
  const { data, error, loading } = useLoad(() => api.reminders(days, asOf), [days, asOf]);
  const [copied, setCopied] = useState("");

  async function copy(r) {
    try {
      await navigator.clipboard.writeText(r.message);
      setCopied(`${r.loan_id}-${r.installment}`);
      setTimeout(() => setCopied(""), 1500);
    } catch {
      window.prompt("Copy message:", r.message);
    }
  }

  const list = data || [];
  return (
    <section>
      <h2>Payment reminders</h2>
      <p className="muted">
        Overdue installments plus those falling due soon. Copy the message or open it in your SMS app.
        (Messages are not sent automatically.)
      </p>
      <div className="toolbar row">
        <label>Due within{" "}
          <select value={days} onChange={(e) => setDays(Number(e.target.value))}>
            {[0, 3, 7, 14, 30].map((d) => <option key={d} value={d}>{d} days</option>)}
          </select>
        </label>
        <button
          className="link"
          disabled={!list.length}
          onClick={() => downloadCsv("reminders.csv", [["kind", "loan", "name", "phone", "installment", "due_date", "amount", "days_overdue", "message"], ...list.map((r) => [r.kind, r.loan_id, r.name, r.phone, r.installment, r.due_date, r.amount, r.days_overdue, r.message])])}
        >
          Export CSV
        </button>
      </div>
      <Notice error={error} />
      {loading && !data && <p>Loading…</p>}
      <div className="scroll">
        <table>
          <thead><tr><th>Type</th><th>Borrower</th><th>Phone</th><th>Loan</th><th>#</th><th>Due</th><th>Amount</th><th>Days late</th><th></th></tr></thead>
          <tbody>
            {list.map((r) => (
              <tr key={`${r.loan_id}-${r.installment}`}>
                <td><Badge kind={r.kind === "overdue" ? "overdue" : "pending"}>{r.kind}</Badge></td>
                <td>{r.name}</td><td>{r.phone}</td>
                <td><button className="link" onClick={() => openLoan(r.loan_id)}>{r.loan_id}</button></td>
                <td>{r.installment}</td><td>{r.due_date}</td><td>{money(r.amount)}</td>
                <td>{r.days_overdue || "—"}</td>
                <td>
                  <button className="link" onClick={() => copy(r)}>{copied === `${r.loan_id}-${r.installment}` ? "Copied ✓" : "Copy message"}</button>{" · "}
                  <a className="link" href={`sms:${r.phone}?body=${encodeURIComponent(r.message)}`}>SMS</a>
                </td>
              </tr>
            ))}
            {!loading && list.length === 0 && <tr><td colSpan="9" className="empty">Nothing to remind right now</td></tr>}
          </tbody>
        </table>
      </div>
    </section>
  );
}
