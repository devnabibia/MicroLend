import { useState } from "react";
import { api } from "../api.js";
import { Field, Notice } from "../components.jsx";

export default function Account({ user }) {
  const [f, setF] = useState({ current: "", next: "", confirm: "" });
  const [msg, setMsg] = useState({ error: "", ok: "" });

  async function submit(e) {
    e.preventDefault();
    if (f.next !== f.confirm) return setMsg({ error: "New passwords do not match", ok: "" });
    try {
      await api.changePassword(f.current, f.next);
      setMsg({ ok: "Password updated", error: "" });
      setF({ current: "", next: "", confirm: "" });
    } catch (err) {
      setMsg({ error: err.message, ok: "" });
    }
  }

  return (
    <section>
      <h2>My account</h2>
      <p className="muted">{user.full_name || user.username} · {user.username} · role: {user.role}</p>
      <form className="card form" onSubmit={submit}>
        <h3>Change password</h3>
        <Field label="Current password"><input required type="password" value={f.current} onChange={(e) => setF({ ...f, current: e.target.value })} /></Field>
        <Field label="New password (min 8)"><input required minLength={8} type="password" value={f.next} onChange={(e) => setF({ ...f, next: e.target.value })} /></Field>
        <Field label="Confirm new password"><input required type="password" value={f.confirm} onChange={(e) => setF({ ...f, confirm: e.target.value })} /></Field>
        <button className="primary">Update password</button>
        <Notice {...msg} />
      </form>
    </section>
  );
}
