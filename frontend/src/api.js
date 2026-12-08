// Thin wrapper around the Go API. Base URL is /api (proxied in dev) or VITE_API_URL.
const BASE = import.meta.env.VITE_API_URL || "/api";

let token = sessionStorage.getItem("token") || "";
let unauthorizedHandler = () => {};

export const session = {
  hasToken: () => !!token,
  set(t) {
    token = t || "";
    if (t) sessionStorage.setItem("token", t);
    else sessionStorage.removeItem("token");
  },
  onUnauthorized(fn) {
    unauthorizedHandler = fn;
  },
};

async function request(path, { method = "GET", body } = {}) {
  const headers = {};
  if (body) headers["Content-Type"] = "application/json";
  if (token) headers.Authorization = `Bearer ${token}`;
  const res = await fetch(BASE + path, { method, headers, body: body ? JSON.stringify(body) : undefined });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401 && path !== "/auth/login") unauthorizedHandler();
  if (!res.ok) throw new Error(data.error || `Request failed (${res.status})`);
  return data;
}

const q = (asOf) => (asOf ? `?as_of=${asOf}` : "");

export const api = {
  login: (username, password) => request("/auth/login", { method: "POST", body: { username, password } }),
  me: () => request("/auth/me"),
  changePassword: (current, next) => request("/auth/password", { method: "POST", body: { current, new: next } }),
  users: () => request("/users"),
  createUser: (u) => request("/users", { method: "POST", body: u }),
  setActive: (id, active) => request(`/users/${id}/active`, { method: "POST", body: { active } }),
  audit: (limit = 200) => request(`/audit?limit=${limit}`),

  portfolio: (asOf) => request(`/portfolio${q(asOf)}`),
  overdue: (asOf) => request(`/overdue${q(asOf)}`),

  borrowers: () => request("/borrowers"),
  createBorrower: (b) => request("/borrowers", { method: "POST", body: b }),

  loans: (status) => request(`/loans${status ? `?status=${status}` : ""}`),
  loan: (id) => request(`/loans/${id}`),
  applyLoan: (l) => request("/loans", { method: "POST", body: l }),
  approve: (id) => request(`/loans/${id}/approve`, { method: "POST" }),
  reject: (id, reason) => request(`/loans/${id}/reject`, { method: "POST", body: { reason } }),
  disburse: (id, date) => request(`/loans/${id}/disburse`, { method: "POST", body: date ? { date } : undefined }),

  schedule: (id, asOf) => request(`/loans/${id}/schedule${q(asOf)}`),
  tracking: (id, asOf) => request(`/loans/${id}/tracking${q(asOf)}`),
  penalties: (id, asOf) => request(`/loans/${id}/penalties${q(asOf)}`),
  repayments: (id) => request(`/loans/${id}/repayments`),
  reverseRepayment: (id, rid, reason) => request(`/loans/${id}/repayments/${rid}/reverse`, { method: "POST", body: { reason } }),
  writeOff: (id, reason) => request(`/loans/${id}/writeoff`, { method: "POST", body: { reason } }),
  reminders: (days, asOf) => request(`/reminders?days=${days}${asOf ? `&as_of=${asOf}` : ""}`),
  repay: (id, r) => request(`/loans/${id}/repayments`, { method: "POST", body: r }),
};

export const money = (n) =>
  new Intl.NumberFormat("en-KE", { style: "currency", currency: "KES", maximumFractionDigits: 2 }).format(n || 0);

export const fdate = (s) => (s ? String(s).slice(0, 10) : "—");
