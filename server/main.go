package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/skip2/go-qrcode"
	"github.com/zishang520/socket.io/v2/socket"
	"log"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

//go:embed schema.sql
var schema string
var db *pgxpool.Pool
var ctx = context.Background()
var env = os.Getenv
var cache = redis.NewClient(&redis.Options{Addr: "redis:6379", MaxRetries: -1})

type M = map[string]any

func token(n int) string {
	b := make([]byte, n)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b)
}
func hash(s string) string  { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func same(a, b string) bool { return b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
func public() string        { return env("PUBLIC_ORIGIN") }
func send(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, n int, s string) {
	w.WriteHeader(n)
	json.NewEncoder(w).Encode(M{"error": s})
}
func input(w http.ResponseWriter, r *http.Request, v any) bool {
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(v) != nil {
		fail(w, 400, "Invalid data")
		return false
	}
	return true
}
func guard(r *http.Request) string {
	return strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
}
func admin(r *http.Request) bool { return same(guard(r), env("ADMIN_TOKEN")) }
func permit(r *http.Request, id string, manager bool) bool {
	if admin(r) {
		return true
	}
	q := "SELECT owner_hash,coalesce(provider='wechat',false) FROM orders WHERE id=$1"
	if manager {
		q = "SELECT manager_hash,coalesce(provider='wechat',false) OR manager_hash<>owner_hash FROM spaces JOIN orders USING(id) WHERE id=$1 AND deleted_at IS NULL"
	}
	var h string
	var allowToken bool
	return db.QueryRow(ctx, q, id).Scan(&h, &allowToken) == nil && authorized(r, h, allowToken)
}
func main() {
	if env("REQUIRE_S3_CENTER") == "1" && !spaceStorageReady() {
		log.Fatal("S3 Center configuration required")
	}
	var err error
	db, err = pgxpool.New(ctx, env("DATABASE_URL"))
	if err != nil {
		log.Fatal("database config")
	}
	defer db.Close()
	if len(os.Args) < 2 || os.Args[1] != "migrate" {
		s, e := readS3Settings()
		if e != nil {
			log.Fatal("S3C settings unavailable")
		}
		s3Live.Store(&s)
		go refreshS3Settings()
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "node-release", "node-import":
			if releaseCommand(os.Args[1:]) != nil {
				log.Fatal("S3C release operation failed")
			}
			return
		case "migrate":
			_, err = db.Exec(ctx, schema)
			if err != nil {
				log.Fatal(err)
			}
			return
		case "worker":
			go runner(true)
			runner(false)
			return
		case "scheduler":
			go purgeMedia()
			go syncSpaces()
			go reconcileUsageLoop()
			schedule()
			return
		}
	}
	io := socket.NewServer(nil, nil)
	io.SetPath("/ws")
	go func() {
		sub := cache.Subscribe(ctx, "updates")
		defer sub.Close()
		for m := range sub.Channel() {
			io.Emit("updated", m.Payload)
		}
	}()
	mux := http.NewServeMux()
	mux.Handle("/ws/", io.ServeHandler(nil))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if db.Ping(c) != nil || cache.Ping(c).Err() != nil {
			fail(w, 503, "Unavailable")
			return
		}
		send(w, M{"ok": true, "revision": env("REVISION")})
	})
	mux.Handle("/api/v1/", http.StripPrefix("/api/v1", routes()))
	log.Fatal((&http.Server{Addr: ":8080", Handler: mux, ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 75 * time.Second}).ListenAndServe())
}
func routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("POST /auth/register", authenticate)
	m.HandleFunc("POST /auth/login", authenticate)
	m.HandleFunc("POST /auth/logout", logout)
	m.HandleFunc("GET /account", myAccount)
	m.HandleFunc("GET /account/addresses", addresses)
	m.HandleFunc("POST /account/addresses", addresses)
	m.HandleFunc("GET /admin/customers", adminCustomers)
	m.HandleFunc("POST /admin/customers", adminCustomers)
	m.HandleFunc("GET /catalog", catalog)
	m.HandleFunc("GET /admin/launch", catalog)
	m.HandleFunc("GET /admin/ai", adminAI)
	m.HandleFunc("GET /admin/model", adminModel)
	m.HandleFunc("POST /admin/model", adminModel)
	m.HandleFunc("GET /admin/ai/jobs", adminAIJobs)
	m.HandleFunc("GET /admin/ai/presets", adminPresets)
	m.HandleFunc("POST /admin/ai/presets", adminPresets)
	m.HandleFunc("GET /admin/ai/logs", adminAILogs)
	m.HandleFunc("POST /admin/ai/jobs/{job}/reason", adminTaskReason)
	m.HandleFunc("POST /admin/ai", adminAI)
	m.HandleFunc("POST /orders/{id}/lettering", letteringPreview)
	m.HandleFunc("POST /orders/{id}/close-checkout", closeCheckout)
	m.HandleFunc("POST /orders/{id}/sync-payment", syncPayment)
	m.HandleFunc("POST /waitlist", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			Email  string
			People int
		}
		if !input(w, r, &b) {
			return
		}
		a, e := mail.ParseAddress(strings.TrimSpace(b.Email))
		if e != nil || len(a.Address) > 254 {
			fail(w, 400, "Invalid email")
			return
		}
		if b.People == 0 {
			b.People = 1
		}
		if b.People < 1 || b.People > len(products) {
			fail(w, 400, "Unsupported product")
			return
		}
		_, e = db.Exec(ctx, `INSERT INTO reservations(email,products) VALUES($1,ARRAY[$2::int])
        ON CONFLICT(email) DO UPDATE SET products=array_append(reservations.products,$2)
        WHERE NOT $2=ANY(reservations.products)`, strings.ToLower(a.Address), b.People)
		if e != nil {
			fail(w, 503, "Unavailable")
			return
		}
		send(w, M{"ok": true})
	})
	m.HandleFunc("POST /orders", checkout)
	m.HandleFunc("POST /wechat/orders", wechatOrders)
	m.HandleFunc("POST /payments/webhooks/{provider}", payment)
	m.HandleFunc("GET /orders/{id}", detail)
	m.HandleFunc("POST /orders/{id}/{action}", change)
	m.HandleFunc("POST /orders/{id}/retry", retryLatestModel)
	m.HandleFunc("POST /admin/orders/{id}/redo/{step}", redoStep)
	m.HandleFunc("POST /admin/orders/{id}/production/{step}", workUpload)
	m.HandleFunc("POST /admin/orders/{id}/production/{step}/{op}", directWorkUpload)
	m.HandleFunc("POST /admin/node/pair", pairNode)
	m.HandleFunc("POST /admin/orders/{id}/node/{step}", requestWork)
	m.HandleFunc("GET /admin/node/logs", nodeLogs)
	m.HandleFunc("POST /node/logs", nodeAPI)
	m.HandleFunc("POST /node/claim", nodeAPI)
	m.HandleFunc("GET /node/prints", nodeAPI)
	m.HandleFunc("GET /node/prints/{id}/file", nodeAPI)
	m.HandleFunc("POST /node/prints/{id}/{action}", nodeAPI)
	m.HandleFunc("POST /admin/orders/{id}/print-station", assignPrint)
	m.HandleFunc("GET /node/versions/{version}", nodeAPI)
	m.HandleFunc("GET /admin/s3c", adminS3C)
	m.HandleFunc("POST /admin/s3c", adminS3C)
	m.HandleFunc("GET /admin/node/versions", manageVersions)
	m.HandleFunc("GET /admin/node/policy", refinePolicy)
	m.HandleFunc("POST /admin/node/policy", refinePolicy)
	m.HandleFunc("GET /admin/node/samples", sampleExport)
	m.HandleFunc("GET /admin/node/prices", priceSettings)
	m.HandleFunc("POST /admin/node/prices", priceSettings)
	m.HandleFunc("POST /admin/node/versions", manageVersions)
	m.HandleFunc("GET /admin/node/versions/{version}", manageVersions)
	m.HandleFunc("GET /node/tasks/{task}/{op}", nodeAPI)
	m.HandleFunc("POST /node/tasks/{task}/{op}", nodeAPI)
	m.HandleFunc("POST /uploads/{id}", upload)
	m.HandleFunc("GET /files/{key}", file)
	m.HandleFunc("GET /downloads/{key}", spaceDownload)
	m.HandleFunc("GET /admin/orders", dashboard)
	m.HandleFunc("GET /admin/orders/{id}/materials", orderMaterials)
	m.HandleFunc("POST /admin/orders/{id}/jobs/{job}/retry", retryJob)
	m.HandleFunc("GET /admin/orders/{id}/materials/{key}", materialFile)
	m.HandleFunc("POST /admin/orders/{id}/manual-payment", adminRecovery)
	m.HandleFunc("GET /admin/waitlist", func(w http.ResponseWriter, r *http.Request) {
		if !admin(r) {
			fail(w, 403, "Denied")
			return
		}
		var data json.RawMessage
		if db.QueryRow(ctx, "SELECT coalesce(jsonb_agg(t),'[]') FROM (SELECT email,created,products FROM reservations ORDER BY created DESC)t").Scan(&data) != nil {
			fail(w, 503, "Unavailable")
			return
		}
		w.Header().Set("Content-Disposition", "attachment; filename=launch-notifications.json")
		send(w, data)
	})
	m.HandleFunc("GET /spaces/{id}", detail)
	m.HandleFunc("POST /spaces/{id}/{action}", change)
	m.HandleFunc("GET /v/{code}", view)
	m.HandleFunc("POST /v/{code}/unlock", view)
	m.HandleFunc("POST /orders/{id}/space-password", spacePrivacy)
	m.HandleFunc("POST /orders/{id}/delete-space", spacePrivacy)
	m.HandleFunc("GET /admin/qr", qrList)
	m.HandleFunc("POST /admin/qr/{op}", qrAction)
	m.HandleFunc("GET /qr/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !admin(r) {
			fail(w, 403, "Denied")
			return
		}
		var code string
		if db.QueryRow(ctx, "SELECT s.code FROM spaces s LEFT JOIN qr_stock q ON q.code=s.code WHERE s.id=$1 AND coalesce(q.phase,'used')<>'void'", r.PathValue("id")).Scan(&code) != nil {
			fail(w, 404, "Unbound")
			return
		}
		data, _ := qrcode.Encode(public()+"/v/"+code, qrcode.High, 600)
		w.Header().Set("Content-Type", "image/png")
		w.Write(data)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private,no-store")
		if r.Method == "POST" && !strings.HasPrefix(r.URL.Path, "/payments/") && !admin(r) && env("TEST_DATABASE_URL") == "" {
			key := "limit:" + hash(r.Header.Get("X-Real-IP")) + time.Now().UTC().Format("200601021504")
			count, e := cache.Incr(ctx, key).Result()
			if count == 1 {
				cache.Expire(ctx, key, 2*time.Minute)
			}
			if e != nil || count > 40 {
				fail(w, 429, "Please retry later")
				return
			}
		}
		if r.Method == "POST" && !strings.HasPrefix(r.URL.Path, "/payments/") {
			_, cookieErr := r.Cookie(sessionCookie)
			if origin := r.Header.Get("Origin"); origin != "" && strings.TrimRight(public(), "/") != origin && (cookieErr == nil || strings.HasPrefix(r.URL.Path, "/auth/")) {
				fail(w, 403, "Origin denied")
				return
			}
		}
		m.ServeHTTP(w, sessionRequest(r))
	})
}
func event(tx pgx.Tx, id, action string) error {
	_, err := tx.Exec(ctx, "INSERT INTO events(oid,action) VALUES($1,$2)", id, action)
	return err
}
func signal(id string) {
	if env("TEST_DATABASE_URL") == "" {
		cache.Publish(ctx, "updates", hash(id))
	}
}
func detail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	mgr := strings.HasPrefix(r.URL.Path, "/spaces/")
	if !permit(r, id, mgr) {
		fail(w, 403, "Denied")
		return
	}
	query := `SELECT jsonb_build_object('id',id,'stage',stage,
    'modelTransfer',(SELECT CASE WHEN model_ready THEN state END FROM jobs WHERE oid=orders.id AND kind='model' ORDER BY jobs.id DESC LIMIT 1),
    'provider',provider,'space',(select jsonb_build_object('deleted',deleted_at IS NOT NULL,'locked',view_hash<>'','managed',manager_hash=orders.owner_hash) from spaces where spaces.id=orders.id),'manual',coalesce(payment_id like 'manual:%',false),'needsAddress',coalesce(payment_id like 'manual:%' AND shipping IS NULL,false),'people',people,'price',price,'currency',currency,'preview',preview,
    'versions',CASE WHEN stage IN ('preview','drawing') THEN coalesce((
      SELECT jsonb_agg(jsonb_build_object(
       'preview',v.key,'style',v.style,'engraving',v.engraving,
       'monoState',nullif(w.state,'superseded'),
       'monoBlocked',w.state='failed' AND (strpos(w.failure,'content_blocked')>0 OR EXISTS(
         SELECT FROM ai_calls WHERE job_id=w.id AND error_code='content_blocked'))
      ) ORDER BY v.created,v.key)
      FROM preview_versions v LEFT JOIN LATERAL (
       SELECT id,state,failure FROM jobs WHERE oid=v.oid AND kind='mono' AND payload->>'Preview'=v.key
       ORDER BY id DESC LIMIT 1
      ) w ON true WHERE v.oid=orders.id
    ),'[]'::jsonb) ELSE '[]'::jsonb END,
    'monoBlocked',(select state='failed' and (strpos(failure,'content_blocked')>0 or exists(select from ai_calls a where a.job_id=jobs.id and a.error_code='content_blocked')) from jobs where oid=$1 and kind='mono' and payload->>'Preview'=orders.preview order by jobs.id desc limit 1),'monoState',(select state from jobs where oid=$1 and kind='mono' and payload->>'Preview'=orders.preview order by jobs.id desc limit 1),'draws',draws,'failed',(select state='failed' from jobs where oid=$1 and kind='preview' order by jobs.id desc limit 1),
    'retryPreview',(select case when state='failed' and failure like '图像接口 HTTP 502%' and external_id='' then jobs.id end from jobs where oid=$1 and kind='preview' order by jobs.id desc limit 1),
    'frontIssue',(select case when state='failed' and failure like '正面检查未通过%' then failure end from jobs where oid=$1 and kind='preview' order by jobs.id desc limit 1),'engraving',engraving,'style',style,'tracking',tracking,'model',CASE WHEN $2 THEN model ELSE '' END,'shipping',CASE WHEN $2 THEN shipping END) FROM orders WHERE id=$1`
	if mgr {
		query = `SELECT jsonb_build_object('id',id,'code',code,'locked',view_hash<>'','buyer',$3::boolean,'downloads',downloads,
 'files',coalesce((SELECT jsonb_agg(jsonb_build_object('key',m.key,'kind',m.kind,'created',m.created,'storage',m.backend) ORDER BY m.created DESC) FROM media m WHERE m.oid=$1 AND m.kind IN ('memory','video','html')),'[]'),'draft',draft,'failed',(select state='failed' from jobs where oid=$1 and kind='video' order by jobs.id desc limit 1),'published',published,'busy',exists(select from jobs where oid=$1 and kind='video' and state in ('running','queued')),'admin',$2::boolean) FROM spaces WHERE id=$1 AND deleted_at IS NULL`
	}
	var data M
	args := []any{id, admin(r)}
	if mgr {
		args = append(args, !admin(r) && permit(r, id, false))
	}
	if db.QueryRow(ctx, query, args...).Scan(&data) != nil {
		fail(w, 404, "Not found")
		return
	}
	if !mgr {
		stage, _ := data["stage"].(string)
		preview, _ := data["preview"].(string)
		transfer, _ := data["modelTransfer"].(string)
		data["progress"] = orderStatus(stage, transfer, preview != "", data["needsAddress"] == true)
	}
	send(w, data)
}
func dashboard(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var data json.RawMessage
	e := db.QueryRow(ctx, `SELECT jsonb_build_object('qrReady',(SELECT count(*) FROM qr_stock WHERE phase='ready' AND oid IS NULL),'qrMissing',(SELECT count(*) FROM qr_stock WHERE phase IN ('new','making') AND oid IS NOT NULL),'externalInput',EXISTS(SELECT FROM workshop WHERE digest<>'' AND external_input),'autoBase',EXISTS(SELECT FROM workshop WHERE digest<>'' AND auto_base),'nodeConfigured',EXISTS(SELECT FROM workshop WHERE digest<>''),'nodeSeen',(SELECT seen FROM workshop),'pendingStorage',(select count(*) from media where backend='pending_s3'),'downloads',(select coalesce(sum(downloads),0) from spaces),'customers',(select count(*) from customers),'spaces',(select count(*) from spaces where deleted_at is null),'waiting',(select count(*) from reservations),'orders',coalesce((select jsonb_agg(t) from (select o.id,o.stage,o.work_rev as revision,
    EXISTS(SELECT FROM node_tasks t WHERE t.oid=o.id AND t.revision=o.work_rev AND t.state IN ('queued','running')) as "nodeActive",
    (SELECT CASE WHEN model_ready THEN state END FROM jobs WHERE oid=o.id AND kind='model' ORDER BY jobs.id DESC LIMIT 1) as "modelTransfer",
    o.provider,o.checkout_id,(o.payment_id like 'manual:%' AND o.shipping IS NULL) as needs_address,
    (select substr(e.action,length('manual-payment:')+1) from events e where e.oid=o.id and e.action like 'manual-payment:%' order by e.id desc limit 1) as remark,
    (select substr(e.action,length('duplicate-alipay:')+1) from events e where e.oid=o.id and e.action like 'duplicate-alipay:%' order by e.id desc limit 1) as duplicate,
    (select login from customers c where 'account:'||c.id=o.owner_hash) as buyer,o.people,o.price,o.currency,o.style,o.engraving,o.model,o.snapshot->>'grid' AS grid,o.snapshot->>'white' as white,(select count(*) from media m where m.oid=o.id and m.kind='model_view' and m.backend='s3' AND m.key=o.snapshot->'views'->>m.view_side) as synced,o.snapshot->'directions' AS directions,o.snapshot->'views' AS views,o.preview,(select state from jobs where oid=o.id and kind='mono' and payload->>'Preview'=o.preview order by jobs.id desc limit 1) as mono_state,o.tracking,o.created,o.cost_cents,s.code,s.downloads,s.deleted_at IS NOT NULL as space_deleted from orders o left join spaces s using(id) order by created desc limit 150)t),'[]'),'jobs',coalesce((select jsonb_agg(t) from (select id,oid,kind,state,credits,updated,failure,retry_count,retry_at,retry_of,model_ready,payload->>'engine' as engine,
    (select a.request_id from ai_calls a where a.job_id=jobs.id and (a.failure=jobs.failure or (strpos(jobs.failure,'content_blocked')>0 and a.operation in ('图像进度','白模进度'))) and a.failure<>'' and a.started>=now()-interval '30 days' order by a.id desc limit 1) as request_id
    from jobs order by id desc limit 50)t),'[]'))`).Scan(&data)
	if e != nil {
		fail(w, 503, "Database unavailable")
		return
	}
	send(w, data)
}

type actionInput struct {
	BedCleared                                       bool              `json:"bedCleared,omitempty"`
	Build                                            *buildTicket      `json:"build,omitempty"`
	Revision                                         *int64            `json:"revision,omitempty"`
	AIProvider                                       string            `json:"ai_provider,omitempty"`
	Views                                            map[string]string `json:"views,omitempty"`
	Engine                                           string            `json:"engine,omitempty"`
	RetryPreview                                     int64
	LatestPreview                                    string
	CameraConfirmed                                  bool
	AIIntro                                          bool
	People                                           int
	Delivery                                         json.RawMessage `json:"delivery,omitempty"`
	Style, Engraving, Preview, Tracking, Code, Token string
	Photos                                           []string
	Cost                                             int
}

func validText(s string) bool {
	return utf8.RuneCountInString(s) <= 18 && !strings.ContainsAny(s, "\r\n\x00")
}
func change(w http.ResponseWriter, r *http.Request) {
	id, a := r.PathValue("id"), r.PathValue("action")
	mgr := strings.HasPrefix(r.URL.Path, "/spaces/")
	var b actionInput
	if !input(w, r, &b) {
		return
	}
	tx, e := db.Begin(ctx)
	if e != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	b.Build = nil
	var stage, prev, owner string
	var revision int64
	var draws, people int
	var missingAddress, wxOrder bool
	if tx.QueryRow(ctx, "SELECT stage,preview,draws,people,owner_hash,work_rev,coalesce(payment_id like 'manual:%' AND shipping IS NULL,false),coalesce(provider='wechat',false) FROM orders WHERE id=$1 FOR UPDATE", id).Scan(&stage, &prev, &draws, &people, &owner, &revision, &missingAddress, &wxOrder) != nil {
		fail(w, 404, "Not found")
		return
	}
	b.People = people // Orders fix the product at checkout, including retries.
	result := M{"ok": true}
	conflict := errors.New("invalid transition")
	enqueue := func(kind string) error {
		if err := tx.QueryRow(ctx, "SELECT provider FROM model_settings WHERE singleton").Scan(&b.AIProvider); err != nil {
			return err
		}
		_, er := tx.Exec(ctx, "INSERT INTO jobs(oid,kind,payload) VALUES($1,$2,$3)", id, kind, b)
		return er
	}
	photos := func(kind string, min, max int) bool {
		if len(b.Photos) < min || len(b.Photos) > max {
			return false
		}
		seen := make(map[string]bool, len(b.Photos))
		for _, p := range b.Photos {
			if kind == "photo" && people > 1 && seen[p] {
				return false
			}
			seen[p] = true
			var ok bool
			if tx.QueryRow(ctx, "select exists(select from media where oid=$1 and key=$2 and kind=$3)", id, p, kind).Scan(&ok) != nil || !ok {
				return false
			}
		}
		return true
	}
	if mgr {
		var manager, draft string
		if tx.QueryRow(ctx, "SELECT manager_hash,draft FROM spaces WHERE id=$1 AND deleted_at IS NULL FOR UPDATE", id).Scan(&manager, &draft) != nil {
			fail(w, 404, "Not ready")
			return
		}
		if a != "accept" && !authorized(r, manager, wxOrder || owner != manager) {
			fail(w, 403, "Denied")
			return
		}
		if stage == "refunded" || stage == "refund_review" {
			fail(w, 409, "Order cancelled")
			return
		}
		switch a {
		case "videos":
			var attempts int
			if b.AIIntro && tx.QueryRow(ctx, "SELECT count(*) FROM jobs WHERE oid=$1 AND kind='video' AND external_id<>'' AND state='failed'", id).Scan(&attempts) != nil {
				e = conflict
			} else if attempts >= 3 || !photos("memory", 5, 15) {
				e = conflict
			} else {
				e = enqueue("video")
			}
		case "publish":
			if draft == "" || b.Preview != draft {
				e = conflict
			} else {
				_, e = tx.Exec(ctx, "UPDATE spaces SET published=draft,view_version=$2 WHERE id=$1", id, token(16))
			}
		case "unpublish":
			_, e = tx.Exec(ctx, "UPDATE spaces SET published='',view_version=$2 WHERE id=$1", id, token(16))
		case "transfer":
			v := token(24)
			result["token"] = v
			_, e = tx.Exec(ctx, "UPDATE spaces SET transfer_hash=$2,expires=now()+interval '24 hours' WHERE id=$1", id, hash(v))
		case "revoke":
			_, e = tx.Exec(ctx, "UPDATE spaces SET transfer_hash=null WHERE id=$1", id)
		case "accept":
			v := token(32)
			result["key"] = v
			var s string
			e = tx.QueryRow(ctx, "UPDATE spaces SET manager_hash=$2,transfer_hash=null WHERE id=$1 AND transfer_hash=$3 AND expires>now() RETURNING id", id, hash(v), hash(b.Token)).Scan(&s)
		default:
			e = conflict
		}
	} else {
		if !admin(r) && !authorized(r, owner, wxOrder) {
			fail(w, 403, "Denied")
			return
		}
		if a == "white-preview" {
			// Explicit backfill for an existing order, or a deliberate admin retry.
			// This action must not advance the order or reset its inactivity timer.
			if !safeFile.MatchString(b.Preview) || stage == "drawing" || stage == "pending" || stage == "expired" || stage == "refunded" || stage == "refund_review" {
				fail(w, 409, "Preview changed")
				return
			}
			if prev != b.Preview {
				var valid bool
				if stage != "preview" || tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM preview_versions WHERE oid=$1 AND key=$2)`, id, b.Preview).Scan(&valid) != nil || !valid {
					fail(w, 409, "Preview changed")
					return
				}
			}
			var state string
			if tx.QueryRow(ctx, `SELECT coalesce((SELECT state FROM jobs WHERE oid=$1 AND kind='mono' AND payload->>'Preview'=$2 ORDER BY id DESC LIMIT 1),'')`, id, b.Preview).Scan(&state) != nil {
				fail(w, 503, "Unavailable")
				return
			}
			if state != "" && state != "superseded" && !(admin(r) && state == "failed") {
				fail(w, 409, "White preview already requested")
				return
			}
			b = actionInput{People: people, Preview: b.Preview}
			if enqueue("mono") != nil || event(tx, id, a) != nil || tx.Commit(ctx) != nil {
				fail(w, 409, "White preview unavailable")
				return
			}
			signal(id)
			send(w, result)
			return
		}
		next := ""
		if a == "retry-preview" {
			var saved actionInput
			if b.RetryPreview <= 0 || tx.QueryRow(ctx, `SELECT payload FROM jobs WHERE oid=$1 AND id=$2 AND kind='preview' AND state='failed' AND external_id='' AND failure LIKE '图像接口 HTTP 502%' AND id=(SELECT max(id) FROM jobs WHERE oid=$1 AND kind='preview')`, id, b.RetryPreview).Scan(&saved) != nil {
				fail(w, 409, "Preview changed")
				return
			}
			b = actionInput{People: people, Style: saved.Style, Engraving: saved.Engraving, Photos: saved.Photos}
		}
		switch {
		case a == "address" && missingAddress && (stage == "paid" || stage == "paused") && authorized(r, owner, wxOrder):
			var addr delivery
			if json.Unmarshal(b.Delivery, &addr) != nil || !addr.mainland() {
				fail(w, 400, "请填写完整的中国大陆收件地址和手机号")
				return
			}
			next = "paid"
			_, e = tx.Exec(ctx, "UPDATE orders SET shipping=$2 WHERE id=$1", id, addr)
			if e == nil {
				e = rememberShipping(tx, owner, addr)
			}
		case (a == "previews" || a == "retry-preview") && !missingAddress && (stage == "paid" || stage == "preview") && draws < 3 && validText(b.Engraving) && (b.Style == "clay" || b.Style == "chibi") && validPortraitCount(people, len(b.Photos)) && photos("photo", 1, len(products)):
			if _, err := inscription(b.Engraving); err != nil {
				fail(w, 422, errLettering.Error())
				return
			}
			next = "drawing"
			e = enqueue("preview")

		case a == "confirm" && b.CameraConfirmed && stage == "preview" && prev != "" && b.Preview != "":
			// An older client may only confirm the current image. New clients also
			// send the latest key they saw, to detect a redraw in a second tab.
			if (b.LatestPreview != "" && b.LatestPreview != prev) || (b.Preview != prev && b.LatestPreview == "") {
				e = conflict
				break
			}
			if b.Preview != prev {
				updated, err := tx.Exec(ctx, `UPDATE orders o SET preview=v.key, photo=v.photo,
					style=v.style, engraving=v.engraving FROM preview_versions v
					WHERE o.id=$1 AND v.oid=o.id AND v.key=$2`, id, b.Preview)
				if err != nil || updated.RowsAffected() != 1 {
					e = conflict
					break
				}
			}
			next = "modeling"
			var cfg modelDefaults
			if e = tx.QueryRow(ctx, modelDefaultsSQL).Scan(&cfg.Engine, &cfg.Directions, &cfg.Profiles); e != nil {
				break
			}
			_, e = tx.Exec(ctx, `UPDATE orders SET snapshot=jsonb_build_object('photo',photo,'preview',preview,'style',style,'engraving',engraving,'model',$6::text,'directions',$7::text[],'requirements',$8::jsonb,'views','{}'::jsonb,'people',people,'sku',$2::text,'height_mm',$3::int,'base_width_mm',$4::int,'base_depth_mm',$5::int) WHERE id=$1`, id, portrait(people).SKU, portrait(people).Height, portrait(people).Width, portrait(people).Depth, cfg.Engine, cfg.Directions, cfg.selected())
			if e == nil {
				e = queueModelStep(tx, id, b.Preview, people)
			}
		case a == "cancel" && (stage == "paid" || stage == "preview" || stage == "paused"):
			next = "refund_review"
		case a == "receive" && stage == "shipped" && authorized(r, owner, wxOrder):
			next = "received"
		case a == "complete" && stage == "received" && authorized(r, owner, wxOrder):
			next = "completed"
		case !admin(r):
			e = conflict
		case (a == "approve-refine" || a == "approve-slice" || a == "approve" || a == "print" || a == "finish" || a == "clear" || a == "reprint" || a == "bind-qr" || a == "ship") && (b.Revision == nil || *b.Revision != revision || alreadyWorking(tx, id)):
			fail(w, 409, "生产版本已变化，请刷新订单后重新核对")
			return
		case (a == "approve-refine" || a == "approve-slice" || a == "print") && inspectionBlocked(tx, id):
			fail(w, 409, "当前精修模型未通过打印检测，请先修复并重新检测")
			return
		case a == "approve" && stage == "review":
			next = "refining"
			var current bool
			if tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM orders o JOIN media m ON m.key=o.model AND m.kind='model' AND m.oid=o.id WHERE o.id=$1)`, id).Scan(&current) != nil || !current {
				e = conflict
			}
		case a == "approve-refine" && stage == "refine_review":
			next = "slicing"
		case (a == "approve-slice" || a == "print") && hasPrintJob(tx, id):
			fail(w, 409, "切片已进入现场审核或派单流程，请在对应节点操作")
			return
		case a == "approve-slice" && stage == "slice_review":
			next = "queued"
		case a == "print" && stage == "queued":
			next = "printing"
		case a == "finish" && stage == "printing":
			next = "clear_bed"
		case a == "clear" && stage == "clear_bed":
			next = "quality"
		case a == "reprint" && (stage == "printing" || stage == "clear_bed") && !b.BedCleared:
			fail(w, 409, "请先现场停机并确认清床")
			return
		case a == "reprint" && (stage == "quality" || stage == "packing" || stage == "printing" || stage == "clear_bed"):
			next = "queued"
			e = invalidateFrom(tx, id, "print")
		case a == "bind-qr" && stage == "quality" && b.Cost >= 0:
			next = "packing"
			if !verifyQR(tx, id, b.Code, true) {
				fail(w, 409, "请确认贴片已入库并扫描本订单实物二维码")
				return
			}
			if e == nil {
				_, e = tx.Exec(ctx, "UPDATE orders SET cost_cents=$2 WHERE id=$1", id, b.Cost)
			}
		case a == "ship" && stage == "packing" && strings.TrimSpace(b.Tracking) != "":
			next = "shipped"
			if !verifyQR(tx, id, b.Code, false) {
				fail(w, 409, "发货核码不符，请重新扫描已贴好的底座二维码")
				return
			}
			_, e = tx.Exec(ctx, "UPDATE orders SET tracking=$2 WHERE id=$1", id, strings.TrimSpace(b.Tracking))
		case a == "refunded" && stage == "refund_review":
			next = "refunded"
			_, e = tx.Exec(ctx, "UPDATE qr_stock SET phase='void',note='订单已退款',updated=now() WHERE oid=$1 AND phase<>'void'", id)
		default:
			e = conflict
		}
		if e == nil {
			_, e = tx.Exec(ctx, "UPDATE orders SET stage=$2,updated=now(),work_rev=work_rev+CASE WHEN $3 THEN 1 ELSE 0 END WHERE id=$1", id, next, a != "confirm")
		}
	}
	if e != nil || event(tx, id, a) != nil || tx.Commit(ctx) != nil {
		fail(w, 409, "Check current status or inputs")
		return
	}
	signal(id)
	send(w, result)
}
