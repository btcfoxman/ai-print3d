package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wechatpay-apiv3/wechatpay-go/core"
	"github.com/wechatpay-apiv3/wechatpay-go/core/option"
	"github.com/wechatpay-apiv3/wechatpay-go/services/payments/jsapi"
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
)

func expireCheckout(id, ref string) bool {
	tag, e := db.Exec(ctx, `UPDATE orders SET stage='expired',updated=now(), shipping=NULL, wx_buyer=NULL
 WHERE id=$1 AND coalesce(checkout_id,'')=$2 AND stage='pending' AND payment_id IS NULL`, id, ref)
	if e == nil && tag.RowsAffected() == 1 {
		signal(id)
	}
	return e == nil
}

type stripeCheckout struct {
	ID, URL, Currency, Status string
	Ref                       string          `json:"client_reference_id"`
	Amount                    int             `json:"amount_total"`
	State                     string          `json:"payment_status"`
	Payment                   string          `json:"payment_intent"`
	Customer                  json.RawMessage `json:"customer_details"`
}

func (s stripeCheckout) apply() bool {
	var bound bool
	if s.ID == "" || s.Ref == "" || db.QueryRow(ctx, `SELECT EXISTS(SELECT FROM orders WHERE id=$1 AND region='us' AND checkout_id=$2)`, s.Ref, s.ID).Scan(&bound) != nil || !bound {
		return false
	}
	if s.State == "paid" {
		details, _ := json.Marshal(M{"customer": s.Customer})
		return settle(receipt{s.Ref, s.Payment, s.Currency, "us", s.Amount, details})
	}
	if s.Status == "expired" && s.State == "unpaid" {
		return expireCheckout(s.Ref, s.ID)
	}
	return true
}

func wechatService() *jsapi.JsapiApiService {
	priv, e := utils.LoadPrivateKey(strings.ReplaceAll(env("WX_KEY"), `\n`, "\n"))
	if e != nil {
		return nil
	}
	pub, e := utils.LoadPublicKey(strings.ReplaceAll(env("WX_PUBLIC"), `\n`, "\n"))
	if e != nil {
		return nil
	}
	c, e := core.NewClient(ctx, option.WithWechatPayPublicKeyAuthCipher(env("WX_MCHID"), env("WX_SERIAL"), priv, env("WX_PUBLIC_ID"), pub))
	if e != nil {
		return nil
	}
	return &jsapi.JsapiApiService{Client: c}
}

func checkWechat(id string, closeOrder bool) {
	svc := wechatService()
	if svc == nil {
		return
	}
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	mch := env("WX_MCHID")
	p, _, e := svc.QueryOrderByOutTradeNo(c, jsapi.QueryOrderByOutTradeNoRequest{OutTradeNo: &id, Mchid: &mch})
	if e != nil || p == nil || p.OutTradeNo == nil || *p.OutTradeNo != id || p.Appid == nil || *p.Appid != env("WX_APPID") || p.Mchid == nil || *p.Mchid != mch || p.TradeState == nil {
		return
	}
	switch *p.TradeState {
	case "SUCCESS":
		if p.Amount != nil && p.Amount.Total != nil && p.Amount.Currency != nil && p.TransactionId != nil {
			settle(receipt{id, *p.TransactionId, strings.ToLower(*p.Amount.Currency), "cn", int(*p.Amount.Total), nil})
		}
	case "NOTPAY":
		if closeOrder {
			if _, err := svc.CloseOrder(c, jsapi.CloseOrderRequest{OutTradeNo: &id, Mchid: &mch}); err == nil {
				expireCheckout(id, id)
			}
		}
	case "CLOSED":
		expireCheckout(id, id)
	}
}

type pending struct {
	id, region, ref, provider string
	due                       bool
}

func (p pending) check(closeOrder bool) {
	if p.ref == "" {
		// Crash before the API returned credentials. Never release a bound session on a local timeout.
		if p.due {
			expireCheckout(p.id, "")
		}
		return
	}
	if p.provider == "alipay" {
		checkAlipay(p.id, p.ref)
		return
	}
	if p.region == "cn" {
		checkWechat(p.id, closeOrder || p.due)
		return
	}
	if env("STRIPE_SECRET") == "" {
		return
	}
	endpoint := "https://api.stripe.com/v1/checkout/sessions/" + url.PathEscape(p.ref)
	method := "GET"
	if closeOrder {
		method = "POST"
		endpoint += "/expire"
	}
	req, err := http.NewRequest(method, endpoint, nil)
	if err != nil {
		return
	}
	req.SetBasicAuth(env("STRIPE_SECRET"), "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, e := client.Do(req)
	if e != nil {
		return
	}
	defer resp.Body.Close()
	var s stripeCheckout
	if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&s) == nil && s.ID == p.ref && s.Ref == p.id {
		s.apply()
	}
}

func reconcilePending() {
	rows, e := db.Query(ctx, `SELECT id,region,coalesce(checkout_id,''),checkout_until<=now(),coalesce(provider,'') FROM orders
 WHERE (stage='pending' AND checkout_until IS NOT NULL AND created<now()-interval '30 seconds')
 OR (provider='alipay' AND payment_id LIKE 'manual:%' AND checkout_until>now()-interval '24 hours'
     AND NOT EXISTS(SELECT FROM events WHERE oid=orders.id AND action LIKE 'duplicate-alipay:%'))
 ORDER BY (stage='pending') DESC,created DESC LIMIT 20`)
	if e != nil {
		return
	}
	var batch []pending
	for rows.Next() {
		var p pending
		if rows.Scan(&p.id, &p.region, &p.ref, &p.due, &p.provider) == nil {
			batch = append(batch, p)
		}
	}
	rows.Close()
	for _, p := range batch {
		p.check(false)
	}
}

func closeCheckout(w http.ResponseWriter, r *http.Request) {
	p := pending{id: r.PathValue("id")}
	if !permit(r, p.id, false) {
		fail(w, 403, "Denied")
		return
	}
	if db.QueryRow(ctx, "SELECT region,checkout_id FROM orders WHERE id=$1 AND stage='pending' AND provider<>'alipay'", p.id).Scan(&p.region, &p.ref) != nil {
		fail(w, 409, "Refresh your order status")
		return
	}
	p.check(true)
	var stage string
	if db.QueryRow(ctx, "SELECT stage FROM orders WHERE id=$1", p.id).Scan(&stage) != nil || stage == "pending" {
		fail(w, 409, "Payment status not yet confirmed. Check again shortly.")
		return
	}
	send(w, M{"stage": stage})
}
