import { api, money } from "../api.js";
import { useLoad } from "../hooks.js";
import { Stat, Notice } from "../components.jsx";

export default function Dashboard({ asOf }) {
  const { data: p, error, loading } = useLoad(() => api.portfolio(asOf), [asOf]);
  if (loading && !p) return <p>Loading…</p>;
  if (error) return <Notice error={error} />;
  const c = p.loans_by_status || {};
  return (
    <section>
      <h2>Portfolio overview <small>as of {p.as_of}</small></h2>
      <div className="grid">
        <Stat label="Borrowers" value={p.borrowers} />
        <Stat label="Total disbursed" value={money(p.total_disbursed)} />
        <Stat label="Total collected" value={money(p.total_collected)} />
        <Stat label="Principal outstanding" value={money(p.principal_outstanding)} />
        <Stat label="Interest outstanding" value={money(p.interest_outstanding)} />
        <Stat label="Penalties outstanding" value={money(p.penalty_outstanding)} tone="warn" />
        <Stat label="Arrears" value={money(p.arrears_amount)} tone="danger" />
        <Stat label="Written off" value={money(p.written_off_amount)} />
        <Stat label="Portfolio at risk" value={`${p.portfolio_at_risk_percent}%`} tone={p.portfolio_at_risk_percent > 10 ? "danger" : ""} />
      </div>
      <h3>Loans by status</h3>
      <div className="grid">
        {["pending", "approved", "active", "completed", "rejected", "written_off"].map((s) => (
          <Stat key={s} label={s.replace("_", " ")} value={c[s] || 0} />
        ))}
      </div>
    </section>
  );
}
