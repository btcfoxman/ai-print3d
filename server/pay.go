package main

import (
	"encoding/json"
	"github.com/stripe/stripe-go/v83/webhook"
	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/auth/verifiers"
	"github.com/wechatpay-apiv3/wechatpay-go/core/notify"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/jsapi"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var client = &http.Client{Timeout: 25 * time.Second}

func checkout(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Region, Provider, Code, Shipping, SKU string
		AddressID                             string
		MakeDefault                           bool
		People                                *int
		Delivery                              delivery
	}
	if !input(w, r, &b) {
		return
	}
	channel := b.Region
	switch {
	case b.Region == "cn" && b.Provider == "alipay":
		channel = "alipay"
	case b.Region == "cn" && (b.Provider == "" || b.Provider == "wechat"):
		b.Provider = "wechat"
	case b.Region == "us" && (b.Provider == "" || b.Provider == "stripe"):
		b.Provider = "stripe"
	default:
		fail(w, 400, "Unsupported payment channel")
		return
	}
	owner := current(r).owner()
	if b.Provider != "wechat" && owner == "" {
		fail(w, 401, "login_required")
		return
	}
	if !enabled(channel) {
		fail(w, 503, "Pilot checkout is closed")
		return
	}
	id, key := token(14), token(32)
	deadline := time.Now().UTC().Add(32 * time.Minute)
	var payer, buyer string
	var ship any = b.Delivery
	if b.Region == "us" && !b.Delivery.valid() {
		fail(w, 400, "Enter a complete shipping address in the contiguous US")
		return
	}
	people := 1
	if b.People != nil {
		people = *b.People
	}
	if people < 1 || people > len(products) || b.SKU != "" && b.SKU != portrait(people).SKU {
		fail(w, 400, "Unsupported product")
		return
	}
	item := portrait(people)
	price, currency := item.USD, "usd"
	if b.Region == "cn" {
		price, currency = item.CNY, "cny"
		if channel == "alipay" {
			if !b.Delivery.mainland() {
				fail(w, 400, "请填写完整的中国大陆收件地址和手机号")
				return
			}
			deadline = time.Now().UTC().Add(2 * time.Hour)
		} else {
			ship = M{"address": b.Shipping}
			if b.Code == "" || len(b.Shipping) < 10 || len(b.Shipping) > 500 {
				fail(w, 400, "Shipping address required")
				return
			}
			payer = wechatLogin(b.Code)
			if payer == "" {
				fail(w, 401, "Sign in with WeChat again")
				return
			}
			buyer = hash(payer)
			owner = hash(key)
		}
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var left int
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1326)"); err == nil {
		err = tx.QueryRow(ctx, capacitySQL).Scan(&left)
	}
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	if left < 1 {
		fail(w, 409, "Daily capacity reached")
		return
	}
	if b.Provider != "wechat" {
		_, err = updateBook(tx, current(r), b.Region, addressChange{Action: "checkout", ID: b.AddressID, Delivery: b.Delivery, MakeDefault: b.MakeDefault})
		if err == errAddress {
			fail(w, 409, "Invalid address")
			return
		}
		if err != nil {
			fail(w, 503, "Unavailable")
			return
		}
	}
	_, err = tx.Exec(ctx, "INSERT INTO orders(id,owner_hash,region,price,currency,shipping,checkout_until,wx_buyer,provider,people) VALUES($1,$2,$3,$4,$5,$6,$7,nullif($8,''),$9,$10)", id, owner, b.Region, price, currency, ship, deadline, buyer, b.Provider, people)
	if err != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	result := M{"id": id, "people": people, "sku": item.SKU, "price": price, "currency": currency}
	if b.Provider == "wechat" {
		result["key"] = key
	}
	if b.Region == "us" {
		form := url.Values{"mode": {"payment"}, "client_reference_id": {id}, "success_url": {public() + "/orders/" + id}, "cancel_url": {public() + "/orders/" + id}, "line_items[0][quantity]": {"1"}, "line_items[0][price_data][unit_amount]": {strconv.Itoa(price)}, "line_items[0][price_data][currency]": {"usd"}, "line_items[0][price_data][product_data][name]": {item.nameUS()}, "expires_at": {strconv.FormatInt(deadline.Unix(), 10)}, "payment_method_types[]": {"card"}}
		req, _ := http.NewRequest("POST", "https://api.stripe.com/v1/checkout/sessions", strings.NewReader(form.Encode()))
		req.SetBasicAuth(env("STRIPE_SECRET"), "")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Idempotency-Key", id)
		resp, e := client.Do(req)
		if e == nil {
			defer resp.Body.Close()
			var s stripeCheckout
			if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&s) == nil && strings.HasPrefix(s.ID, "cs_") && strings.HasPrefix(s.URL, "https://checkout.stripe.com/") {
				result["url"] = s.URL
				result["checkout"] = s.ID
			}
		}
	} else if channel == "alipay" {
		if ref, link := createAlipay(id, item); link != "" {
			result["checkout"] = ref
			result["url"] = link
		}
	} else if data := wechatPay(id, payer, deadline, item); data != nil {
		result["wx"] = data
		result["checkout"] = id
	}
	if ref, ok := result["checkout"].(string); ok {
		delete(result, "checkout")
		tag, err := db.Exec(ctx, "UPDATE orders SET checkout_id=$2 WHERE id=$1 AND stage='pending' AND checkout_id IS NULL", id, ref)
		if err == nil && tag.RowsAffected() == 1 {
			signal(id)
			send(w, result)
			return
		}
	}
	// No payment URL or signed prepay parameters were returned to the buyer.
	expireCheckout(id, "")
	fail(w, 502, "Payment provider unavailable")
}
func wechatLogin(code string) string {
	app := env("WX_APPID")
	if code == "" || len(code) > 256 || app == "" || env("WX_SECRET") == "" {
		return ""
	}
	v := url.Values{"appid": {app}, "secret": {env("WX_SECRET")}, "js_code": {code}, "grant_type": {"authorization_code"}}
	resp, e := client.Get("https://api.weixin.qq.com/sns/jscode2session?" + v.Encode())
	if e != nil {
		return ""
	}
	defer resp.Body.Close()
	var payer struct {
		Openid  string
		Errcode int
	}
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&payer) != nil || payer.Errcode != 0 || strings.TrimSpace(payer.Openid) == "" {
		return ""
	}
	return payer.Openid
}
func wechatPay(id, openid string, deadline time.Time, item product) *jsapi.PrepayWithRequestPaymentResponse {
	app, mch := env("WX_APPID"), env("WX_MCHID")
	svc := wechatService()
	if svc == nil {
		return nil
	}
	data, _, e := svc.PrepayWithRequestPayment(ctx, jsapi.PrepayRequest{TimeExpire: &deadline, Appid: &app, Mchid: &mch, Description: core.String(item.nameCN()), OutTradeNo: &id, NotifyUrl: core.String(public() + "/api/v1/payments/webhooks/wechat"), Payer: &jsapi.Payer{Openid: &openid}, Amount: &jsapi.Amount{Total: core.Int64(int64(item.CNY))}})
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
	case "alipay":
		alipayNotify(w, r)
		return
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
		switch ev.Type {
		case "checkout.session.completed", "checkout.session.async_payment_succeeded", "checkout.session.expired":
			var s stripeCheckout
			if ev.Data == nil || json.Unmarshal(ev.Data.Raw, &s) != nil || !s.apply() {
				w.WriteHeader(409)
				return
			}
		default:
		}
		w.WriteHeader(204)
		return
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
	provider := "stripe"
	if x.Region == "cn" {
		provider = "wechat"
	}
	return settleVia(x, provider, "")
}
func settleVia(x receipt, provider, checkoutID string) bool {
	result := bookPayment(x, provider, checkoutID, "")
	return result == "booked" || result == "already_paid"
}

func bookPayment(x receipt, provider, checkoutID, remark string) string {
	if x.Payment == "" || x.ID == "" {
		return "conflict"
	}
	tx, e := db.Begin(ctx)
	if e != nil {
		return "conflict"
	}
	defer tx.Rollback(ctx)
	var stage, ref, owner string
	e = tx.QueryRow(ctx, "SELECT stage,coalesce(payment_id,''),owner_hash FROM orders WHERE id=$1 AND region=$2 AND price=$3 AND currency=$4 AND coalesce(provider,case when region='cn' then 'wechat' else 'stripe' end)=$5 AND ($6='' OR checkout_id=$6) FOR UPDATE", x.ID, x.Region, x.Total, x.Currency, provider, checkoutID).Scan(&stage, &ref, &owner)
	if e != nil {
		return "conflict"
	}
	if ref != "" {
		if ref == "manual:"+x.ID && provider == "alipay" && strings.HasPrefix(x.Payment, "alipay:") {
			// The cashier link can outlive a direct transfer. Flag a second payment
			// once, without changing fulfillment or charging/refunding anything.
			var noted bool
			if tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM events WHERE oid=$1 AND action LIKE 'duplicate-alipay:%')", x.ID).Scan(&noted) != nil {
				return "conflict"
			}
			if !noted {
				if event(tx, x.ID, "duplicate-alipay:"+x.Payment) != nil || tx.Commit(ctx) != nil {
					return "conflict"
				}
				signal(x.ID)
			}
			return "already_paid"
		}
		if ref == x.Payment {
			return "already_paid"
		}
		return "conflict"
	}
	if stage == "expired" && remark != "" && provider == "alipay" && checkoutID != "" {
		// A closed checkout has returned its slot. Reserve today's capacity again
		// without changing the original creation date or restoring purged data.
		if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(1326)"); e != nil {
			return "conflict"
		}
		var left int
		if tx.QueryRow(ctx, capacitySQL).Scan(&left) != nil {
			return "conflict"
		}
		if left < 1 {
			return "full"
		}
		if event(tx, x.ID, "manual-reactivated") != nil {
			return "conflict"
		}
	} else if stage != "pending" {
		return "conflict"
	}
	_, e = tx.Exec(ctx, "UPDATE orders SET stage='paid',updated=now(),payment_id=$2,shipping=CASE WHEN stage='expired' THEN NULL ELSE coalesce(shipping,'{}'::jsonb)||coalesce($3::jsonb,'{}'::jsonb) END WHERE id=$1", x.ID, x.Payment, x.Shipping)
	if e != nil {
		return "conflict"
	}
	_, e = tx.Exec(ctx, "INSERT INTO spaces(id,manager_hash) VALUES($1,$2)", x.ID, owner)
	if e != nil || reserveQR(tx, x.ID) != nil || event(tx, x.ID, "paid") != nil {
		return "conflict"
	}
	if remark != "" && event(tx, x.ID, "manual-payment:"+remark) != nil {
		return "conflict"
	}
	if tx.Commit(ctx) != nil {
		return "conflict"
	}
	signal(x.ID)
	return "booked"
}
