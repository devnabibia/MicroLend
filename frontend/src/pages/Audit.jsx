import { api } from "../api.js";
import { useLoad } from "../hooks.js";
import { Notice } from "../components.jsx";
import { downloadCsv } from "../csv.js";

export default function Audit() {
  const { data, error, reload } = useLoad(() => api.audit(500), []);
  return (
    <section>
      <h2>Audit log</h2>
      <div className="toolbar row">
        <button className="link" onClick={reload}>Refresh</button>
        <button
          className="link"
          disabled={!data?.length}
          onClick={() => downloadCsv("audit-log.csv", [["time", "user", "role", "action", "target", "detail"], ...data.map((e) => [e.time, e.user, e.role, e.action, e.target, e.detail])])}
        >
          Export CSV
        </button>
      </div>
      <Notice error={error} />
      <div className="scroll">
        <table>
          <thead><tr><th>Time (UTC)</th><th>User</th><th>Role</th><th>Action</th><th>Target</th><th>Detail</th></tr></thead>
          <tbody>
            {(data || []).map((e) => (
              <tr key={e.id}>
                <td>{e.time.replace("T", " ").slice(0, 19)}</td><td>{e.user}</td><td>{e.role}</td>
                <td>{e.action}</td><td>{e.target || "—"}</td><td>{e.detail || "—"}</td>
              </tr>
            ))}
            {data?.length === 0 && <tr><td colSpan="6" className="empty">No activity yet</td></tr>}
          </tbody>
        </table>
      </div>
    </section>
  );
}
