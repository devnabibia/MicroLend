import { useState } from "react";
import { api, session } from "../api.js";
import { Field, Notice } from "../components.jsx";

export default function Login({ onLogin }) {
  const [form, setForm] = useState({ username: "", password: "" });
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  async function submit(e) {
    e.preventDefault();
    setBusy(true);
    try {
      const res = await api.login(form.username, form.password);
      session.set(res.token);
      onLogin(res.user);
    } catch (err) {
      setError(err.message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="login">
      <form className="card" onSubmit={submit}>
        <div className="brand">MicroLend</div>
        <p className="muted">Sign in to manage borrowers and loans</p>
        <Field label="Username">
          <input autoFocus required value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} />
        </Field>
        <Field label="Password">
          <input required type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} />
        </Field>
        <button className="primary" disabled={busy}>{busy ? "Signing in…" : "Sign in"}</button>
        <Notice error={error} />
      </form>
    </div>
  );
}
