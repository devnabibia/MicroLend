import { useState } from "react";
import { api, money, fdate } from "../api.js";
import { useLoad } from "../hooks.js";
import { Badge, Field, Notice } from "../components.jsx";
import { downloadCsv } from "../csv.js";

const empty = {
  borrower_id: "", principal: "", annual_interest_rate: "24", term_installments: "6",
  frequency: "monthly", interest_method: "reducing", penalty_rate_daily: "0.1",
  penalty_cap_percent: "50", purpose: "",
};

export default function Loans({ openLoan }) {
  const [status, setStatus] = useState("");
  const loans = useLoad(() => api.loans(status), [status]);
  const borrowers = useLoad(api.borrowers, []);
  const [form, setForm] = useState(empty);
  const [msg, setMsg] = useState({ error: "", ok: "" });
  const [search, setSearch] = useState("");
  const set = (k) => (e) => setForm({ ...form, [k]: e.target.value });
  const nameOf = (id) => borrowers.data?.find((b) => b.id === id)?.full_name || id;
  const rows = (loans.data || []).filter((l) => `${l.id} ${nameOf(l.borrower_id)} ${l.purpose || ""}`.toLowerCase().includes(search.toLowerCase()));

  async function submit(e) {
    e.preventDefault();
    try {
      const l = await api.applyLoan({
        ...form,
        principal: Number(form.principal),
        annual_interest_rate: Number(form.annual_interest_rate),
        term_installments: Number(form.term_installments),
        penalty_rate_daily: Number(form.penalty_rate_daily),
        penalty_cap_percent: Number(form.penalty_cap_percent),
      });
      setMsg({ ok: `Application ${l.id} submitted`, error: "" });
      setForm({ ...empty, borrower_id: form.borrower_id });
      loans.reload();
    } catch (err) {
      setMsg({ error: err.message, ok: "" });
    }
  }

  return (
    <section>
      <h2>Loans</h2>
      <form className="card form" onSubmit={submit}>
        <h3>New loan application</h3>
        <Field label="Borrower">
          <select required value={form.borrower_id} onChange={set("borrower_id")}>
            <option value="">Select…</option>
            {(borrowers.data || []).map((b) => (
              <option key={b.id} value={b.id}>{b.id} – {b.full_name}</option>
            ))}
          </select>
        </Field>
        <Field label="Principal (KES)"><input required type="number" min="1" step="0.01" value={form.principal} onChange={set("principal")} /></Field>
        <Field label="Annual interest %"><input required type="number" min="0" step="0.01" value={form.annual_interest_rate} onChange={set("annual_interest_rate")} /></Field>
        <Field label="Installments"><input required type="number" min="1" max="120" value={form.term_installments} onChange={set("term_installments")} /></Field>
        <Field label="Frequency">
          <select value={form.frequency} onChange={set("frequency")}>
            <option>weekly</option><option>biweekly</option><option>monthly</option>
          </select>
        </Field>
        <Field label="Interest method">
          <select value={form.interest_method} onChange={set("interest_method")}>
            <option value="reducing">Reducing balance</option><option value="flat">Flat</option>
          </select>
        </Field>
        <Field label="Penalty % / day"><input type="number" min="0" max="5" step="0.01" value={form.penalty_rate_daily} onChange={set("penalty_rate_daily")} /></Field>
        <Field label="Penalty cap % of installment"><input type="number" min="0" step="1" value={form.penalty_cap_percent} onChange={set("penalty_cap_percent")} /></Field>
        <Field label="Purpose"><input value={form.purpose} onChange={set("purpose")} /></Field>
        <button className="primary">Submit application</button>
        <Notice {...msg} />
      </form>

      <div className="toolbar">
        <label>Status{" "}
          <select value={status} onChange={(e) => setStatus(e.target.value)}>
            <option value="">All</option>
            {["pending", "approved", "active", "completed", "rejected", "written_off"].map((s) => <option key={s}>{s}</option>)}
          </select>
        </label>{" "}
        <input placeholder="Search loan, borrower, purpose…" value={search} onChange={(e) => setSearch(e.target.value)} />{" "}
        <button
          className="link"
          onClick={() => downloadCsv("loans.csv", [["id", "borrower", "principal", "rate", "method", "term", "frequency", "status", "applied"], ...rows.map((l) => [l.id, nameOf(l.borrower_id), l.principal, l.annual_interest_rate, l.interest_method, l.term_installments, l.frequency, l.status, fdate(l.applied_at)])])}
        >
          Export CSV
        </button>
      </div>
      <Notice error={loans.error} />
      <div className="scroll"><table>
        <thead><tr><th>ID</th><th>Borrower</th><th>Principal</th><th>Rate</th><th>Term</th><th>Status</th><th>Applied</th><th></th></tr></thead>
        <tbody>
          {rows.map((l) => (
            <tr key={l.id}>
              <td>{l.id}</td><td>{nameOf(l.borrower_id)}</td><td>{money(l.principal)}</td>
              <td>{l.annual_interest_rate}% {l.interest_method}</td>
              <td>{l.term_installments} × {l.frequency}</td>
              <td><Badge>{l.status}</Badge></td><td>{fdate(l.applied_at)}</td>
              <td><button className="link" onClick={() => openLoan(l.id)}>Open</button></td>
            </tr>
          ))}
          {loans.data?.length === 0 && <tr><td colSpan="8" className="empty">No loans</td></tr>}
        </tbody>
      </table></div>
    </section>
  );
}
