package main

import (
	"encoding/json"
	"github.com/stripe/stripe-go/v83/webhook"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/jsapi"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var client = &http.Client{Timeout: 25 * time.Second}

func enabled(region string) bool {
	if env("SALES_ENABLED") != "true" || env("TOKENHUB_KEY") == "" {
		return false
	}
	names := []string{"STRIPE_SECRET", "STRIPE_WEBHOOK"}
	if region == "cn" {
		names = []string{"WX_APPID", "WX_SECRET", "WX_MCHID", "WX_SERIAL", "WX_KEY", "WX_PUBLIC", "WX_PUBLIC_ID", "WX_V3"}
	} else if region != "us" {
		return false
	}
	for _, k := range names {
		if env(k) == "" {
			return false
		}
	}
	return true
}
func checkout(w http.ResponseWriter, r *http.Request) {
	var b struct{ Region, Code, Shipping string }
	if !input(w, r, &b) {
		return
	}
	if !enabled(b.Region) {
		fail(w, 503, "Pilot checkout is closed")
		return
	}
	id, key := token(14), token(32)
	price, currency := 4999, "usd"
	if b.Region == "cn" {
		price, currency = 8900, "cny"
		if len(b.Shipping) < 10 || len(b.Shipping) > 500 {
			fail(w, 400, "Shipping address required")
			return
		}
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var available bool
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1326)"); err == nil {
		err = tx.QueryRow(ctx, `SELECT count(*)<2 FROM orders WHERE created>=date_trunc('day',now(),'Asia/Shanghai') AND stage NOT IN ('expired','refunded')`).Scan(&available)
	}
	if err != nil || !available {
		fail(w, 409, "Daily capacity reached")
		return
	}
	_, err = tx.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,shipping) VALUES($1,$2,$3,$4,$5,$6)", id, hash(key), b.Region, price, currency, M{"address": b.Shipping})
	if err != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	result := M{"id": id, "key": key}
	if b.Region == "us" {
		form := url.Values{"mode": {"payment"}, "client_reference_id": {id}, "success_url": {public() + "/orders/" + id}, "cancel_url": {public() + "/products"}, "line_items[0][quantity]": {"1"}, "line_items[0][price_data][unit_amount]": {"4999"}, "line_items[0][price_data][currency]": {"usd"}, "line_items[0][price_data][product_data][name]": {"Solo • 12 cm custom sculpture"}, "shipping_address_collection[allowed_countries][]": {"US"}, "payment_method_types[]": {"card"}}
		req, _ := http.NewRequest("POST", "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(form.Encode()))
		req.SetBasicAuth(env("STRIPE_SECRET"), "")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Idempotency-Key", id)
		resp, e := client.Do(req)
		if e == nil {
			defer resp.Body.Close()
			var s struct{ URL string }
			if json.NewDecoder(resp.Body).Decode(&s) == nil && strings.HasPrefix(s.URL, "https://checkout.stripe.com/") {
				result["url"] = s.URL
				send(w, result)
				return
			}
		}
	} else if data := wechatPay(id, b.Code); data != nil {
		result["wx"] = data
		send(w, result)
		return
	}
	fail(w, 502, "Payment provider unavailable")
}
func wechatPay(id, code string) *jsapi.PrepayWithRequestPaymentResponse {
	app, mch := env("WX_APPID"), env("WX_MCHID")
	v := url.Values{"appid": {app}, "secret": {env("WX_SECRET")}, "js_code": {code}, "grant_type": {"authorization_code"}}
	resp, e := client.Get("https://api.weixin.qq.com/sns/jscode2session?" + v.Encode())
	if e != nil {
		return nil
	}
	defer resp.Body.Close()
	var payer struct{ Openid string }
	if json.NewDecoder(resp.Body).Decode(&payer) != nil || payer.Openid == "" {
		return nil
	}
	priv, e := utils.LoadPrivateKey(strings.ReplaceAll(env("WX_KEY"), "\\n", "\n"))
	if e != nil {
		return nil
	}
	pub, e := utils.LoadPublicKey(strings.ReplaceAll(env("WX_PUBLIC"), "\\n", "\n"))
	if e != nil {
		return nil
	}
	c, e := core.NewClient(ctx, option.WithWechatPayPublicKeyAuthCipher(mch, env("WX_SERIAL"), priv, env("WX_PUBLIC_ID"), pub))
	if e != nil {
		return nil
	}
	svc := jsapi.JsapiApiService{Client: c}
	data, _, e := svc.PrepayWithRequestPayment(ctx, jsapi.PrepayRequest{Appid: &app, Mchid: &mch, Description: core.String("单人雕塑定制"), OutTradeNo: &id, NotifyUrl: core.String(public() + "/api/v1/payments/webhooks/wechat"), Payer: &jsapi.Payer{Openid: &payer.Openid}, Amount: &jsapi.Amount{Total: core.Int64(8900)}})
	if e != nil {
		return nil
	}
	return data
}

type receipt struct {
	ID, Payment, Currency, Region string
	Total                         int
	Shipping                      json.RawMessage
}

func payment(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1048576)
	var x receipt
	switch r.PathValue("provider") {
	case "stripe":
		raw, e := io.ReadAll(r.Body)
		if e != nil || env("STRIPE_WEBHOOK") == "" {
			w.WriteHeader(400)
			return
		}
		ev, e := webhook.ConstructEventWithOptions(raw, r.Header.Get("Stripe-Signature"), env("STRIPE_WEBHOOK"), webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
		if e != nil {
			w.WriteHeader(400)
			return
		}
		if ev.Type != "checkout.session.completed" && ev.Type != "checkout.session.async_payment_succeeded" {
			w.WriteHeader(204)
			return
		}
		var s struct {
			Ref      string `json:"client_reference_id"`
			Amount   int    `json:"amount_total"`
			Currency string
			State    string          `json:"payment_status"`
			Payment  string          `json:"payment_intent"`
			Shipping json.RawMessage `json:"collected_information"`
			Details  json.RawMessage `json:"customer_details"`
		}
		if json.Unmarshal(ev.Data.Raw, &s) != nil || s.State != "paid" {
			w.WriteHeader(204)
			return
		}
		ship, _ := json.Marshal(M{"shipping": s.Shipping, "customer": s.Details})
		x = receipt{s.Ref, s.Payment, s.Currency, "us", s.Amount, ship}
	case "wechat":
		pub, e := utils.LoadPublicKey(strings.ReplaceAll(env("WX_PUBLIC"), "\\n", "\n"))
		if e != nil {
			w.WriteHeader(400)
			return
		}
		handler, e := notify.NewRSANotifyHandler(env("WX_V3"), verifiers.NewSHA256WithRSAPubkeyVerifier(env("WX_PUBLIC_ID"), *pub))
		if e != nil {
			w.WriteHeader(400)
			return
		}
		var p struct {
			Appid, Mchid string
			ID           string `json:"out_trade_no"`
			Payment      string `json:"transaction_id"`
			State        string `json:"trade_state"`
			Amount       struct {
				Total    int
				Currency string
			}
		}
		_, e = handler.ParseNotifyRequest(ctx, r, &p)
		if e != nil || p.State != "SUCCESS" || p.Mchid != env("WX_MCHID") || p.Appid != env("WX_APPID") {
			w.WriteHeader(400)
			return
		}
		x = receipt{p.ID, p.Payment, strings.ToLower(p.Amount.Currency), "cn", p.Amount.Total, nil}
	default:
		w.WriteHeader(404)
		return
	}
	if !settle(x) {
		w.WriteHeader(409)
		return
	}
	w.WriteHeader(204)
}
func settle(x receipt) bool {
	if x.Payment == "" || x.ID == "" {
		return false
	}
	tx, e := db.Begin(ctx)
	if e != nil {
		return false
	}
	defer tx.Rollback(ctx)
	var stage, ref, owner string
	e = tx.QueryRow(ctx, "SELECT stage,coalesce(payment_id,''),owner_hash FROM orders WHERE id=$1 AND region=$2 AND price=$3 AND currency=$4 FOR UPDATE", x.ID, x.Region, x.Total, x.Currency).Scan(&stage, &ref, &owner)
	if e != nil {
		return false
	}
	if ref != "" {
		return ref == x.Payment
	}
	if stage != "pending" {
		return false
	}
	_, e = tx.Exec(ctx, "UPDATE orders SET stage='paid',updated=now(),payment_id=$2,shipping=coalesce($3::jsonb,shipping) WHERE id=$1", x.ID, x.Payment, x.Shipping)
	if e != nil {
		return false
	}
	_, e = tx.Exec(ctx, "INSERT INTO spaces(id,manager_hash) VALUES($1,$2)", x.ID, owner)
	if e != nil || event(tx, x.ID, "paid") != nil || tx.Commit(ctx) != nil {
		return false
	}
	signal(x.ID)
	return true
}
