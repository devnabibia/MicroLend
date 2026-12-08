export function Stat({ label, value, tone }) {
  return (
    <div className={`stat ${tone || ""}`}>
      <div className="stat-label">{label}</div>
      <div className="stat-value">{value}</div>
    </div>
  );
}

export function Badge({ children, kind }) {
  return <span className={`badge ${kind || children}`}>{children}</span>;
}

export function Notice({ error, ok }) {
  if (error) return <div className="notice error">{error}</div>;
  if (ok) return <div className="notice ok">{ok}</div>;
  return null;
}

export function Field({ label, children }) {
  return (
    <label className="field">
      <span>{label}</span>
      {children}
    </label>
  );
}
