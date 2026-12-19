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
	if db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(t),'[]') FROM (SELECT id,stage,created,price,currency,people FROM orders WHERE owner_hash=$1 ORDER BY created DESC)t`, a.owner()).Scan(&data) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	send(w, M{"login": a.Login, "orders": data})
}

// Use the request body for search terms so contact details stay out of access logs.
func adminCustomers(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var b struct {
		Query string
		Page  int
	}
	if r.Method == "POST" && !input(w, r, &b) {
		return
	}
	q := strings.ToLower(strings.TrimSpace(b.Query))
	if len(q) > 254 || b.Page < 0 || b.Page > 1000000 {
		fail(w, 400, "Invalid page or filter")
		return
	}
	if strings.Trim(q, "0123456789+ ()-") == "" {
		q = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(q)
	}
	var data json.RawMessage
	err := db.QueryRow(ctx, `WITH matched AS (
 SELECT id,login,created FROM customers WHERE strpos(login,$1)>0
 ), paged AS (SELECT * FROM matched ORDER BY created DESC,id LIMIT 25 OFFSET $2)
 SELECT jsonb_build_object('total',(SELECT count(*) FROM matched),
 'users',coalesce((SELECT jsonb_agg(t ORDER BY t.created DESC,t.id) FROM (
 SELECT p.id,p.login,p.created,count(o.id) AS orders,count(s.id) FILTER(WHERE s.deleted_at IS NULL) AS spaces,coalesce(sum(s.downloads),0) AS downloads,
 coalesce(jsonb_agg(s.id ORDER BY o.created DESC) FILTER(WHERE s.id IS NOT NULL AND s.deleted_at IS NULL),'[]') AS space_ids
 FROM paged p LEFT JOIN orders o ON o.owner_hash='account:'||p.id
 LEFT JOIN spaces s ON s.id=o.id
 GROUP BY p.id,p.login,p.created)t),'[]'))`, q, b.Page*25).Scan(&data)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	send(w, data)
}
