package main

import (
	"context"
	"encoding/json"
	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const sessionCookie = "print3d_session"

type customer struct{ ID, Login string }
type customerKey struct{}

func current(r *http.Request) customer {
	a, _ := r.Context().Value(customerKey{}).(customer)
	return a
}
func (a customer) owner() string {
	if a.ID == "" {
		return ""
	}
	return "account:" + a.ID
}
func sessionRequest(r *http.Request) *http.Request {
	c, err := r.Cookie(sessionCookie)
	if err != nil || len(c.Value) != 64 {
		return r
	}
	var a customer
	if db.QueryRow(r.Context(), `SELECT c.id,c.login FROM customer_sessions s JOIN customers c ON c.id=s.customer_id
 WHERE s.digest=$1 AND s.expires>now()`, hash(c.Value)).Scan(&a.ID, &a.Login) != nil {
		return r
	}
	return r.WithContext(context.WithValue(r.Context(), customerKey{}, a))
}
func authorized(r *http.Request, stored string, allowToken bool) bool {
	return same(current(r).owner(), stored) || (allowToken && guard(r) != "" && same(hash(guard(r)), stored))
}

var phoneFormat = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)

func loginName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if len(s) > 254 {
		return ""
	}
	if strings.Contains(s, "@") {
		addr, e := mail.ParseAddress(s)
		if e != nil || addr.Address != s || !strings.Contains(strings.SplitN(s, "@", 2)[1], ".") {
			return ""
		}
		return s
	}
	s = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(s)
	if mobileCN.MatchString(s) {
		s = "+86" + s
	}
	if !phoneFormat.MatchString(s) {
		return ""
	}
	return s
}
func writeSession(w http.ResponseWriter, key string, seconds int) {
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: key, Path: "/", HttpOnly: true, Secure: strings.HasPrefix(public(), "https://"), SameSite: http.SameSiteLaxMode, MaxAge: seconds})
}
func authenticate(w http.ResponseWriter, r *http.Request) {
	var b struct{ Login, Password string }
	if !input(w, r, &b) {
		return
	}
	login := loginName(b.Login)
	if login == "" || utf8.RuneCountInString(strings.TrimSpace(b.Password)) < 8 || len(b.Password) > 72 {
		fail(w, 400, "invalid_credentials")
		return
	}
	var id, encoded string
	register := r.URL.Path == "/auth/register"
	if register {
		p, err := bcrypt.GenerateFromPassword([]byte(b.Password), 12)
		if err != nil {
			fail(w, 400, "invalid_credentials")
			return
		}
		id = token(16)
		encoded = string(p)
	} else {
		err := db.QueryRow(ctx, "SELECT id,password_hash FROM customers WHERE login=$1", login).Scan(&id, &encoded)
		if err != nil && err != pgx.ErrNoRows {
			fail(w, 503, "Unavailable")
			return
		}
		if err == pgx.ErrNoRows {
			encoded = "$2a$12$" + strings.Repeat("a", 53)
		}
		if bcrypt.CompareHashAndPassword([]byte(encoded), []byte(b.Password)) != nil || id == "" {
			fail(w, 401, "login_failed")
			return
		}
	}
	tx, e := db.Begin(ctx)
	if e != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	if register {
		tag, err := tx.Exec(ctx, "INSERT INTO customers(id,login,password_hash) VALUES($1,$2,$3) ON CONFLICT(login) DO NOTHING", id, login, encoded)
		if err != nil {
			fail(w, 503, "Unavailable")
			return
		}
		if tag.RowsAffected() == 0 {
			fail(w, 409, "registered")
			return
		}
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		if _, e = tx.Exec(ctx, "DELETE FROM customer_sessions WHERE digest=$1", hash(c.Value)); e != nil {
			fail(w, 503, "Unavailable")
			return
		}
	}
	key := token(32)
	if _, e = tx.Exec(ctx, "INSERT INTO customer_sessions(digest,customer_id,expires) VALUES($1,$2,now()+interval '30 days')", hash(key), id); e != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	writeSession(w, key, 30*86400)
	send(w, M{"login": login})
}
func logout(w http.ResponseWriter, r *http.Request) {
	if c, e := r.Cookie(sessionCookie); e == nil {
		if _, e = db.Exec(ctx, "DELETE FROM customer_sessions WHERE digest=$1", hash(c.Value)); e != nil {
			fail(w, 503, "Unavailable")
			return
		}
	}
	writeSession(w, "", -1)
	send(w, M{"ok": true})
}
func myAccount(w http.ResponseWriter, r *http.Request) {
	a := current(r)
	if a.ID == "" {
		send(w, M{"login": "", "orders": []string{}})
		return
	}
	var data json.RawMessage
	if db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(t),'[]') FROM (SELECT id,stage,created,price,currency FROM orders WHERE owner_hash=$1 ORDER BY created DESC)t`, a.owner()).Scan(&data) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	send(w, M{"login": a.Login, "orders": data})
}

// Old browsers hold a random pre-account credential. Bind it once, without
// touching a gift recipient's separately transferred management rights.
func claimLegacy(w http.ResponseWriter, r *http.Request) {
	a := current(r)
	if a.ID == "" {
		fail(w, 401, "login_required")
		return
	}
	var b struct{ ID, Key string }
	if !input(w, r, &b) {
		return
	}
	if len(b.ID) != 28 || len(b.Key) != 64 {
		fail(w, 400, "Invalid order")
		return
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	old := hash(b.Key)
	tag, err := tx.Exec(ctx, `UPDATE orders SET owner_hash=$2 WHERE id=$1 AND owner_hash=$3 AND provider IN ('stripe','alipay')`, b.ID, a.owner(), old)
	if err != nil || tag.RowsAffected() != 1 {
		fail(w, 403, "Denied")
		return
	}
	if _, err = tx.Exec(ctx, "UPDATE spaces SET manager_hash=$2 WHERE id=$1 AND manager_hash=$3", b.ID, a.owner(), old); err != nil || event(tx, b.ID, "account_claim") != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	send(w, M{"ok": true})
}
