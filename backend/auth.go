package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// Users, roles, audit trail
// ---------------------------------------------------------------------------

type Role string

const (
	RoleOfficer Role = "officer" // register borrowers, apply for loans, record repayments
	RoleManager Role = "manager" // + approve / reject / disburse, view audit log
	RoleAdmin   Role = "admin"   // + manage staff accounts
)

var roleRank = map[Role]int{RoleOfficer: 1, RoleManager: 2, RoleAdmin: 3}

type User struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	FullName     string    `json:"full_name"`
	Role         Role      `json:"role"`
	Active       bool      `json:"active"`
	CreatedAt    time.Time `json:"created_at"`
	PasswordHash string    `json:"-"`
}

type userRecord struct {
	User         User   `json:"user"`
	PasswordHash string `json:"password_hash"`
}

type AuditEntry struct {
	ID     int       `json:"id"`
	Time   time.Time `json:"time"`
	User   string    `json:"user"`
	Role   Role      `json:"role"`
	Action string    `json:"action"`
	Target string    `json:"target,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

const maxAudit = 5000

// audit records an action. The store's write lock must be held by the caller.
func (s *Server) audit(r *http.Request, action, target, detail string) {
	u := userFrom(r)
	s.st.aSeq++
	s.st.auditLog = append(s.st.auditLog, AuditEntry{
		ID: s.st.aSeq, Time: time.Now().UTC(), User: u.Username, Role: u.Role,
		Action: action, Target: target, Detail: detail,
	})
	if len(s.st.auditLog) > maxAudit {
		s.st.auditLog = s.st.auditLog[len(s.st.auditLog)-maxAudit:]
	}
}

// ---------------------------------------------------------------------------
// Password hashing: PBKDF2-HMAC-SHA256 (stdlib only)
// ---------------------------------------------------------------------------

const pbkdf2Iter = 120000

func pbkdf2(password, salt []byte, iter int) []byte {
	prf := hmac.New(sha256.New, password)
	prf.Write(salt)
	var blk [4]byte
	binary.BigEndian.PutUint32(blk[:], 1)
	prf.Write(blk[:])
	u := prf.Sum(nil)
	t := append([]byte(nil), u...)
	for i := 1; i < iter; i++ {
		prf.Reset()
		prf.Write(u)
		u = prf.Sum(u[:0])
		for j := range t {
			t[j] ^= u[j]
		}
	}
	return t
}

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	h := pbkdf2([]byte(pw), salt, pbkdf2Iter)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbkdf2Iter,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(h))
}

func checkPassword(pw, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	return subtle.ConstantTimeCompare(pbkdf2([]byte(pw), salt, iter), want) == 1
}

var dummyHash = hashPassword("not-a-real-password") // equalises timing for unknown usernames

// ---------------------------------------------------------------------------
// Signed tokens (HMAC-SHA256, JWT-like)
// ---------------------------------------------------------------------------

type claims struct {
	Sub  string `json:"sub"`
	Role Role   `json:"role"`
	Exp  int64  `json:"exp"`
}

func (s *Server) sign(c claims) string {
	body, _ := json.Marshal(c)
	p := base64.RawURLEncoding.EncodeToString(body)
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(p))
	return p + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) verify(tok string) (claims, bool) {
	var c claims
	i := strings.LastIndexByte(tok, '.')
	if i < 0 {
		return c, false
	}
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(tok[:i]))
	sig, err := base64.RawURLEncoding.DecodeString(tok[i+1:])
	if err != nil || !hmac.Equal(sig, m.Sum(nil)) {
		return c, false
	}
	body, err := base64.RawURLEncoding.DecodeString(tok[:i])
	if err != nil || json.Unmarshal(body, &c) != nil || time.Now().Unix() > c.Exp {
		return c, false
	}
	return c, true
}

// ---------------------------------------------------------------------------
// Middleware
// ---------------------------------------------------------------------------

type ctxKey struct{}

func userFrom(r *http.Request) *User {
	if u, ok := r.Context().Value(ctxKey{}).(*User); ok {
		return u
	}
	return &User{Username: "system", Role: RoleAdmin}
}

// need wraps a handler so that only authenticated users with at least `min` role may call it.
func (s *Server) need(min Role, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		hdr := r.Header.Get("Authorization")
		if !strings.HasPrefix(hdr, "Bearer ") {
			writeErr(w, http.StatusUnauthorized, "authentication required")
			return
		}
		c, ok := s.verify(strings.TrimPrefix(hdr, "Bearer "))
		if !ok {
			writeErr(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}
		s.st.mu.RLock()
		var u *User
		if cur, found := s.st.users[c.Sub]; found && cur.Active {
			cp := *cur
			u = &cp
		}
		s.st.mu.RUnlock()
		if u == nil {
			writeErr(w, http.StatusUnauthorized, "account disabled or not found")
			return
		}
		if roleRank[u.Role] < roleRank[min] {
			writeErr(w, http.StatusForbidden, "requires role: "+string(min))
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	}
}

// ---------------------------------------------------------------------------
// Login throttling: 5 failures lock the username for 5 minutes
// ---------------------------------------------------------------------------

type throttle struct {
	mu    sync.Mutex
	fails map[string]int
	until map[string]time.Time
}

func newThrottle() *throttle {
	return &throttle{fails: map[string]int{}, until: map[string]time.Time{}}
}

func (t *throttle) locked(name string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return time.Now().Before(t.until[name])
}

func (t *throttle) fail(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fails[name]++
	if t.fails[name] >= 5 {
		t.until[name] = time.Now().Add(5 * time.Minute)
		t.fails[name] = 0
	}
}

func (t *throttle) reset(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.fails, name)
	delete(t.until, name)
}

// ---------------------------------------------------------------------------
// Handlers
// ---------------------------------------------------------------------------

func (st *Store) findUser(username string) *User {
	for _, u := range st.users {
		if strings.EqualFold(u.Username, username) {
			return u
		}
	}
	return nil
}

// saveUserMutationLocked persists staff state, the newest audit event, and the
// legacy snapshot in one PostgreSQL transaction. Caller holds the store lock.
func (s *Server) saveUserMutationLocked(user *User) error {
	if s.st.db == nil { return s.st.save() }
	payload, err := s.st.snapshotBytesLocked()
	if err != nil { return fmt.Errorf("serialize application state: %w", err) }
	var audit *AuditEntry
	if n := len(s.st.auditLog); n > 0 { audit = &s.st.auditLog[n-1] }
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return persistUserAndSnapshotTx(ctx, s.st.db, user, audit, payload)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Username, Password string }
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	name := strings.ToLower(strings.TrimSpace(in.Username))
	if s.limiter.locked(name) {
		writeErr(w, 429, "too many failed attempts; try again in a few minutes")
		return
	}
	s.st.mu.RLock()
	u := s.st.findUser(name)
	var cp User
	hash := dummyHash
	if u != nil {
		cp = *u
		hash = u.PasswordHash
	}
	s.st.mu.RUnlock()

	ok := checkPassword(in.Password, hash)
	if u == nil || !ok || !cp.Active {
		s.limiter.fail(name)
		writeErr(w, 401, "invalid username or password")
		return
	}
	s.limiter.reset(name)
	exp := time.Now().Add(12 * time.Hour)
	tok := s.sign(claims{Sub: cp.ID, Role: cp.Role, Exp: exp.Unix()})
	s.st.mu.Lock()
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	s.audit(r.WithContext(context.WithValue(r.Context(), ctxKey{}, &cp)), "auth.login", cp.ID, "")
	if err := s.saveUserMutationLocked(nil); err != nil {
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		s.st.mu.Unlock()
		writeErr(w, http.StatusServiceUnavailable, "login audit event was not saved")
		return
	}
	s.st.mu.Unlock()
	writeJSON(w, 200, map[string]any{"token": tok, "expires_at": exp, "user": cp})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, userFrom(r)) }

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	if len(in.New) < 8 {
		writeErr(w, 400, "new password must be at least 8 characters")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	u := s.st.users[userFrom(r).ID]
	if !checkPassword(in.Current, u.PasswordHash) {
		writeErr(w, 403, "current password is incorrect")
		return
	}
	oldHash := u.PasswordHash
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	u.PasswordHash = hashPassword(in.New)
	s.audit(r, "auth.password_change", u.ID, "")
	if err := s.saveUserMutationLocked(u); err != nil {
		u.PasswordHash = oldHash
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "password change was not saved")
		return
	}
	writeJSON(w, 200, map[string]string{"status": "password updated"})
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	out := make([]*User, 0, len(s.st.users))
	for _, u := range s.st.users {
		out = append(out, u)
	}
	sortUsers(out)
	writeJSON(w, 200, out)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		FullName string `json:"full_name"`
		Role     Role   `json:"role"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	switch {
	case len(in.Username) < 3:
		writeErr(w, 400, "username must be at least 3 characters")
		return
	case roleRank[in.Role] == 0:
		writeErr(w, 400, "role must be officer, manager or admin")
		return
	case len(in.Password) < 8:
		writeErr(w, 400, "password must be at least 8 characters")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	if s.st.findUser(in.Username) != nil {
		writeErr(w, 409, "username already exists")
		return
	}
	s.st.uSeq++
	u := &User{
		ID: fmt.Sprintf("U-%d", s.st.uSeq), Username: in.Username, FullName: in.FullName,
		Role: in.Role, Active: true, CreatedAt: time.Now().UTC(), PasswordHash: hashPassword(in.Password),
	}
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	s.st.users[u.ID] = u
	s.audit(r, "user.create", u.ID, string(u.Role))
	if err := s.saveUserMutationLocked(u); err != nil {
		delete(s.st.users, u.ID)
		s.st.uSeq--
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "staff account was not saved")
		return
	}
	writeJSON(w, 201, u)
}

func (s *Server) setActive(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Active bool `json:"active"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	id := r.PathValue("id")
	if id == userFrom(r).ID {
		writeErr(w, 400, "you cannot change your own active status")
		return
	}
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	u, ok := s.st.users[id]
	if !ok {
		writeErr(w, 404, "user not found")
		return
	}
	oldActive := u.Active
	oldASeq := s.st.aSeq
	oldAudit := append([]AuditEntry(nil), s.st.auditLog...)
	u.Active = in.Active
	s.audit(r, "user.set_active", id, strconv.FormatBool(in.Active))
	if err := s.saveUserMutationLocked(u); err != nil {
		u.Active = oldActive
		s.st.aSeq, s.st.auditLog = oldASeq, oldAudit
		writeErr(w, http.StatusServiceUnavailable, "staff account update was not saved")
		return
	}
	writeJSON(w, 200, u)
}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request) {
	limit := 200
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 && n <= maxAudit {
		limit = n
	}
	s.st.mu.RLock()
	defer s.st.mu.RUnlock()
	log := s.st.auditLog
	if len(log) > limit {
		log = log[len(log)-limit:]
	}
	out := make([]AuditEntry, len(log))
	for i, e := range log { // newest first
		out[len(log)-1-i] = e
	}
	writeJSON(w, 200, out)
}

// ---------------------------------------------------------------------------
// Bootstrap
// ---------------------------------------------------------------------------

// ensureAdmin creates the first admin account when the system has no users.
func ensureAdmin(st *Store, username, password string) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.users) > 0 {
		return false
	}
	st.uSeq++
	u := &User{ID: fmt.Sprintf("U-%d", st.uSeq), Username: username, FullName: "Administrator",
		Role: RoleAdmin, Active: true, CreatedAt: time.Now().UTC(), PasswordHash: hashPassword(password)}
	st.users[u.ID] = u
	var saveErr error
	if st.db != nil {
		var payload []byte
		payload, saveErr = st.snapshotBytesLocked()
		if saveErr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			saveErr = persistUserAndSnapshotTx(ctx, st.db, u, nil, payload)
			cancel()
		}
	} else {
		saveErr = st.save()
	}
	if saveErr != nil {
		delete(st.users, u.ID)
		st.uSeq--
		log.Printf("bootstrap admin was not saved: %v", saveErr)
		return false
	}
	return true
}

func loadSecret() []byte {
	if v := os.Getenv("JWT_SECRET"); len(v) >= 16 {
		return []byte(v)
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	log.Println("JWT_SECRET not set (or < 16 chars): using a random secret; all sessions end on restart")
	return b
}
