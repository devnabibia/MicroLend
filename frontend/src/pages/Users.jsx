import { useState } from "react";
import { api, fdate } from "../api.js";
import { useLoad } from "../hooks.js";
import { Badge, Field, Notice } from "../components.jsx";

const empty = { username: "", full_name: "", role: "officer", password: "" };

export default function Users({ me }) {
  const { data, error, reload } = useLoad(api.users, []);
  const [f, setF] = useState(empty);
  const [msg, setMsg] = useState({ error: "", ok: "" });
  const set = (k) => (e) => setF({ ...f, [k]: e.target.value });

  async function submit(e) {
    e.preventDefault();
    try {
      const u = await api.createUser(f);
      setMsg({ ok: `Created ${u.username}`, error: "" });
      setF(empty);
      reload();
    } catch (err) {
      setMsg({ error: err.message, ok: "" });
    }
  }

  async function toggle(u) {
    try {
      await api.setActive(u.id, !u.active);
      reload();
    } catch (err) {
      setMsg({ error: err.message, ok: "" });
    }
  }

  return (
    <section>
      <h2>Staff accounts</h2>
      <form className="card form" onSubmit={submit}>
        <h3>Add staff member</h3>
        <Field label="Username"><input required minLength={3} value={f.username} onChange={set("username")} /></Field>
        <Field label="Full name"><input value={f.full_name} onChange={set("full_name")} /></Field>
        <Field label="Role">
          <select value={f.role} onChange={set("role")}>
            <option value="officer">Loan officer</option>
            <option value="manager">Manager</option>
            <option value="admin">Admin</option>
          </select>
        </Field>
        <Field label="Initial password (min 8)"><input required minLength={8} type="password" value={f.password} onChange={set("password")} /></Field>
        <button className="primary">Create</button>
        <Notice {...msg} />
      </form>
      <Notice error={error} />
      <table>
        <thead><tr><th>ID</th><th>Username</th><th>Name</th><th>Role</th><th>Status</th><th>Created</th><th></th></tr></thead>
        <tbody>
          {(data || []).map((u) => (
            <tr key={u.id}>
              <td>{u.id}</td><td>{u.username}</td><td>{u.full_name || "—"}</td><td>{u.role}</td>
              <td><Badge kind={u.active ? "active" : "rejected"}>{u.active ? "active" : "disabled"}</Badge></td>
              <td>{fdate(u.created_at)}</td>
              <td>{u.id !== me.id && <button className="link" onClick={() => toggle(u)}>{u.active ? "Disable" : "Enable"}</button>}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}
