import { api, money } from "../api.js";
import { useLoad } from "../hooks.js";
import { Badge, Notice } from "../components.jsx";

export default function Overdue({ asOf, openLoan }) {
  const { data, error, loading } = useLoad(() => api.overdue(asOf), [asOf]);
  if (loading && !data) return <p>Loading…</p>;
  return (
    <section>
      <h2>Overdue loans</h2>
      <Notice error={error} />
      <table>
        <thead><tr><th>Loan</th><th>Overdue installments</th><th>Max days overdue</th><th>Arrears</th><th>Penalties due</th><th>Total outstanding</th><th>Severity</th><th></th></tr></thead>
        <tbody>
          {(data || []).map((t) => (
            <tr key={t.loan_id}>
              <td>{t.loan_id}</td><td>{t.overdue_installments}</td><td>{t.max_days_overdue}</td>
              <td>{money(t.arrears_amount)}</td><td>{money(t.penalty_outstanding)}</td>
              <td>{money(t.total_outstanding)}</td>
              <td><Badge kind={t.max_days_overdue > 60 ? "overdue" : t.max_days_overdue > 30 ? "partial" : "pending"}>
                {t.max_days_overdue > 60 ? "severe" : t.max_days_overdue > 30 ? "high" : "watch"}
              </Badge></td>
              <td><button className="link" onClick={() => openLoan(t.loan_id)}>Open</button></td>
            </tr>
          ))}
          {data?.length === 0 && <tr><td colSpan="8" className="empty">No overdue loans 🎉</td></tr>}
        </tbody>
      </table>
    </section>
  );
}
