import { useEffect, useState } from "react";
import { api, session } from "./api.js";
import Dashboard from "./pages/Dashboard.jsx";
import Borrowers from "./pages/Borrowers.jsx";
import Loans from "./pages/Loans.jsx";
import LoanDetail from "./pages/LoanDetail.jsx";
import Overdue from "./pages/Overdue.jsx";
import Login from "./pages/Login.jsx";
import Audit from "./pages/Audit.jsx";
import Users from "./pages/Users.jsx";
import Account from "./pages/Account.jsx";
import Reminders from "./pages/Reminders.jsx";

const rank = { officer: 1, manager: 2, admin: 3 };
const TABS = [
  ["dashboard", "Dashboard", "officer"],
  ["borrowers", "Borrowers", "officer"],
  ["loans", "Loans", "officer"],
  ["overdue", "Overdue", "officer"],
  ["reminders", "Reminders", "officer"],
  ["audit", "Audit", "manager"],
  ["users", "Staff", "admin"],
  ["account", "Account", "officer"],
];

export default function App() {
  const [user, setUser] = useState(null);
  const [checking, setChecking] = useState(session.hasToken());
  const [tab, setTab] = useState("dashboard");
  const [loanId, setLoanId] = useState(null);
  const [asOf, setAsOf] = useState("");

  const logout = () => {
    session.set("");
    setUser(null);
    setTab("dashboard");
  };

  useEffect(() => {
    session.onUnauthorized(logout);
    if (session.hasToken()) {
      api.me().then(setUser).catch(logout).finally(() => setChecking(false));
    }
  }, []);

  if (checking) return <p style={{ padding: 24 }}>Loading…</p>;
  if (!user) return <Login onLogin={setUser} />;

  const openLoan = (id) => {
    setLoanId(id);
    setTab("loan");
  };

  return (
    <div className="app">
      <header className="topbar">
        <div className="brand">MicroLend</div>
        <nav>
          {TABS.filter(([, , min]) => rank[user.role] >= rank[min]).map(([key, label]) => (
            <button key={key} className={tab === key ? "active" : ""} onClick={() => setTab(key)}>
              {label}
            </button>
          ))}
        </nav>
        <label className="asof" title="Calculate penalties and arrears as of this date">
          As of
          <input type="date" value={asOf} onChange={(e) => setAsOf(e.target.value)} />
          {asOf && <button className="link" onClick={() => setAsOf("")}>today</button>}
        </label>
        <div className="who">
          {user.username} <span className="badge">{user.role}</span>
          <button className="link" onClick={logout}>Sign out</button>
        </div>
      </header>
      <main>
        {tab === "dashboard" && <Dashboard asOf={asOf} openLoan={openLoan} />}
        {tab === "borrowers" && <Borrowers openLoan={openLoan} />}
        {tab === "loans" && <Loans openLoan={openLoan} />}
        {tab === "overdue" && <Overdue asOf={asOf} openLoan={openLoan} />}
        {tab === "reminders" && <Reminders asOf={asOf} openLoan={openLoan} />}
        {tab === "audit" && rank[user.role] >= 2 && <Audit />}
        {tab === "users" && user.role === "admin" && <Users me={user} />}
        {tab === "account" && <Account user={user} />}
        {tab === "loan" && loanId && <LoanDetail id={loanId} asOf={asOf} user={user} back={() => setTab("loans")} />}
      </main>
    </div>
  );
}
