import { useState } from "react";
import { api, money, fdate } from "../api.js";
import { useLoad } from "../hooks.js";
import { Field, Notice } from "../components.jsx";

const empty = { full_name: "", national_id: "", phone: "", address: "", monthly_income: "" };

export default function Borrowers() {
  const { data, error, reload } = useLoad(api.borrowers, []);
  const [form, setForm] = useState(empty);
  const [msg, setMsg] = useState({ error: "", ok: "" });
  const [search, setSearch] = useState("");
  const set = (k) => (e) => setForm({ ...form, [k]: e.target.value });
  const rows = (data || []).filter((b) => `${b.id} ${b.full_name} ${b.national_id} ${b.phone}`.toLowerCase().includes(search.toLowerCase()));

  async function submit(e) {
    e.preventDefault();
    try {
      const b = await api.createBorrower({ ...form, monthly_income: Number(form.monthly_income) || 0 });
      setMsg({ ok: `Registered ${b.full_name} (${b.id})`, error: "" });
      setForm(empty);
      reload();
    } catch (err) {
      setMsg({ error: err.message, ok: "" });
    }
  }

  return (
    <section>
      <h2>Borrowers</h2>
      <form className="card form" onSubmit={submit}>
        <h3>Register borrower</h3>
        <Field label="Full name"><input required value={form.full_name} onChange={set("full_name")} /></Field>
        <Field label="National ID"><input required value={form.national_id} onChange={set("national_id")} /></Field>
        <Field label="Phone"><input required value={form.phone} onChange={set("phone")} /></Field>
        <Field label="Address"><input value={form.address} onChange={set("address")} /></Field>
        <Field label="Monthly income"><input type="number" min="0" value={form.monthly_income} onChange={set("monthly_income")} /></Field>
        <button className="primary">Register</button>
        <Notice {...msg} />
      </form>

      <div className="toolbar"><input placeholder="Search name, ID or phone…" value={search} onChange={(e) => setSearch(e.target.value)} /></div>
      <Notice error={error} />
      <div className="scroll"><table>
        <thead><tr><th>ID</th><th>Name</th><th>National ID</th><th>Phone</th><th>Address</th><th>Income</th><th>Registered</th></tr></thead>
        <tbody>
          {rows.map((b) => (
            <tr key={b.id}>
              <td>{b.id}</td><td>{b.full_name}</td><td>{b.national_id}</td><td>{b.phone}</td>
              <td>{b.address || "—"}</td><td>{money(b.monthly_income)}</td><td>{fdate(b.created_at)}</td>
            </tr>
          ))}
          {data?.length === 0 && <tr><td colSpan="7" className="empty">No borrowers yet</td></tr>}
        </tbody>
      </table></div>
    </section>
  );
}
