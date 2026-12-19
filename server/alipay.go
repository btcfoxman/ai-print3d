package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

const provinces = " 北京 天津 河北 山西 内蒙古 辽宁 吉林 黑龙江 上海 江苏 浙江 安徽 福建 江西 山东 河南 湖北 湖南 广东 广西 海南 重庆 四川 贵州 云南 西藏 陕西 甘肃 青海 宁夏 新疆 "

var mobileCN = regexp.MustCompile(`^1[3-9][0-9]{9}$`)

func (a delivery) mainland() bool {
	for _, s := range []string{a.Name, a.Street, a.City, a.State} {
		if strings.TrimSpace(s) == "" || len(s) > 180 || strings.ContainsAny(s, "\r\n") {
			return false
		}
	}
	return !strings.ContainsAny(a.State, " \t") && strings.Contains(provinces, " "+a.State+" ") && mobileCN.MatchString(a.Phone) && len([]rune(a.Street)) >= 4
}

func securePayURL(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.Contains(s, `\`)
}
func field(m M, k string) string {
	switch v := m[k].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	case int64:
		return strconv.FormatInt(v, 10)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

// External Pay signs the non-empty raw values in key order, before URL encoding.
func alipaySignature(m M) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != "sign" && field(m, k) != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		pairs = append(pairs, k+"="+field(m, k))
	}
	h := hmac.New(sha256.New, []byte(env("ALIPAY_SECRET")))
	h.Write([]byte(strings.Join(pairs, "&")))
	return hex.EncodeToString(h.Sum(nil))
}

func decodePay(r io.Reader) M {
	d := json.NewDecoder(r)
	// Preserve the spelling of numeric amounts such as 89.00 for callback verification.
	d.UseNumber()
	var data M
	if d.Decode(&data) != nil || d.Decode(new(any)) != io.EOF {
		return nil
	}
	return data
}

func externalPay(action string, payload M) M {
	base := strings.TrimRight(env("ALIPAY_BASE_URL"), "/")
	if !securePayURL(base) || env("ALIPAY_APP_ID") == "" || env("ALIPAY_SECRET") == "" {
		return nil
	}
	payload["appId"] = env("ALIPAY_APP_ID")
	payload["timestamp"] = time.Now().Unix()
	payload["nonce"] = token(8)
	payload["sign"] = alipaySignature(payload)
	endpoint := base + "/api/publicly/external/pay/order/" + action
	var req *http.Request
	var err error
	if action == "create" {
		data, _ := json.Marshal(payload)
		req, err = http.NewRequest("POST", endpoint, bytes.NewReader(data))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
	} else {
		q := url.Values{}
		for k := range payload {
			if v := field(payload, k); v != "" {
				q.Set(k, v)
			}
		}
		req, err = http.NewRequest("GET", endpoint+"?"+q.Encode(), nil)
	}
	if err != nil {
		return nil
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, e := c.Do(req)
	if e != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil
	}
	body := decodePay(io.LimitReader(resp.Body, 1<<20))
	if body == nil || body["success"] == false {
		return nil
	}
	if code := field(body, "code"); code != "" && code != "200" && code != "0" && body["success"] != true {
		return nil
	}
	if data, ok := body["data"].(M); ok {
		return data
	}
	return body
}

func createAlipay(id string, item product) (string, string) {
	returnURL := public() + "/orders/" + id + "?from=alipay"
	subject, amount := item.nameCN(), item.yuan()
	data := externalPay("create", M{"extOrderNo": id, "uid": id, "amount": amount, "subject": subject,
		"notifyUrl": public() + "/api/v1/payments/webhooks/alipay", "returnUrl": returnURL, "traceId": id})
	ref := field(data, "gatewayOrderNo")
	if ext := field(data, "extOrderNo"); ext != "" && ext != id {
		return "", ""
	}
	if ref == "" {
		ref = field(data, "extOrderNo")
	}
	if ref == "" || len(ref) > 128 || payStatus(data) == "failed" {
		return "", ""
	}
	link := field(data, "checkoutUrl")
	if link == "" {
		pay := field(data, "payUrl")
		if checkout := env("ALIPAY_CHECKOUT_URL"); checkout != "" && securePayURL(checkout) {
			u, _ := url.Parse(checkout)
			q := u.Query()
			for k, v := range map[string]string{"gatewayOrderNo": field(data, "gatewayOrderNo"), "extOrderNo": id, "payUrl": pay, "amount": amount, "subject": subject, "returnUrl": returnURL, "traceId": id} {
				if v != "" {
					q.Set(k, v)
				}
			}
			u.RawQuery = q.Encode()
			link = u.String()
		} else {
			link = pay
		}
	}
	if !securePayURL(link) {
		return "", ""
	}
	return ref, link
}

func payStatus(m M) string {
	switch strings.ToUpper(field(m, "status")) {
	case "SUCCESS", "SUCCEEDED", "PAID", "TRADE_SUCCESS":
		return "paid"
	case "FAILED", "FAIL", "CLOSED", "CANCELLED", "CANCELED", "EXPIRED", "TRADE_CLOSED":
		return "failed"
	}
	return ""
}

var cnyAmount = regexp.MustCompile(`^[0-9]{1,8}(\.[0-9]{1,2})?$`)

func cents(s string) int {
	if !cnyAmount.MatchString(s) {
		return -1
	}
	whole, fraction, _ := strings.Cut(s, ".")
	n, _ := strconv.Atoi(whole + (fraction + "00")[:2])
	return n
}

// Only a server-to-server result can settle an order. Browser returns and
// notifications are signals to query the cashier, never proof of payment.
func queryAlipay(id, ref string) (string, receipt) {
	if ref == "" {
		return "mismatch", receipt{}
	}
	query := M{"extOrderNo": id}
	if id != ref {
		query["gatewayOrderNo"] = ref
	}
	data := externalPay("query", query)
	if data == nil {
		return "unavailable", receipt{}
	}
	gateway := field(data, "gatewayOrderNo")
	if field(data, "extOrderNo") != id || (ref != id && ref != gateway) {
		return "mismatch", receipt{}
	}
	if app := field(data, "appId"); app != "" && app != env("ALIPAY_APP_ID") {
		return "mismatch", receipt{}
	}
	if uid := field(data, "uid"); uid != "" && uid != id {
		return "mismatch", receipt{}
	}
	if currency := field(data, "currency"); currency != "" && !strings.EqualFold(currency, "cny") {
		return "mismatch", receipt{}
	}
	var expected int
	if db.QueryRow(ctx, "SELECT price FROM orders WHERE id=$1 AND provider='alipay' AND checkout_id=$2", id, ref).Scan(&expected) != nil {
		return "mismatch", receipt{}
	}
	if value := field(data, "amount"); (value != "" || payStatus(data) == "paid") && cents(value) != expected {
		return "mismatch", receipt{}
	}
	switch payStatus(data) {
	case "paid":
		payment := field(data, "tradeNo")
		if payment == "" {
			payment = gateway
		}
		if payment == "" {
			return "mismatch", receipt{}
		}
		return "paid", receipt{id, "alipay:" + payment, "cny", "cn", cents(field(data, "amount")), nil}
	case "failed":
		return "closed", receipt{}
	}
	switch strings.ToUpper(field(data, "status")) {
	case "WAIT_PAY", "PENDING", "NOTPAY", "WAIT_BUYER_PAY":
		return "unpaid", receipt{}
	}
	return "unavailable", receipt{}
}

func checkAlipay(id, ref string) bool {
	state, x := queryAlipay(id, ref)
	switch state {
	case "paid":
		return settleVia(x, "alipay", ref)
	case "closed":
		return expireCheckout(id, ref)
	}
	return false
}

func alipayNotify(w http.ResponseWriter, r *http.Request) {
	result := "fail"
	defer func() { w.Header().Set("Content-Type", "text/plain; charset=utf-8"); fmt.Fprint(w, result) }()
	m := decodePay(r.Body)
	ts, e := strconv.ParseInt(field(m, "timestamp"), 10, 64)
	now := time.Now().Unix()
	if e != nil || ts < now-300 || ts > now+300 || field(m, "nonce") == "" || env("ALIPAY_SECRET") == "" ||
		!same(field(m, "appId"), env("ALIPAY_APP_ID")) || !same(strings.ToLower(field(m, "sign")), alipaySignature(m)) {
		return
	}
	id := field(m, "merchantOrderNo")
	if id == "" {
		id = field(m, "extOrderNo")
	}
	var ref, stage string
	var manual bool
	var price int
	if db.QueryRow(ctx, "SELECT checkout_id,stage,price,coalesce(payment_id LIKE 'manual:%',false) FROM orders WHERE id=$1 AND provider='alipay'", id).Scan(&ref, &stage, &price, &manual) != nil {
		return
	}
	for _, key := range []string{"gatewayOrderNo", "externalOrderNo"} {
		if v := field(m, key); ref != id && v != "" && v != ref {
			return
		}
	}
	if amount := field(m, "amount"); amount != "" && cents(amount) != price {
		return
	}
	if (stage != "pending" && !manual) || checkAlipay(id, ref) {
		result = "success"
	}
}

func syncPayment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !permit(r, id, false) {
		fail(w, 403, "Denied")
		return
	}
	var ref string
	if db.QueryRow(ctx, "SELECT checkout_id FROM orders WHERE id=$1 AND stage='pending' AND provider='alipay'", id).Scan(&ref) == nil {
		checkAlipay(id, ref)
	}
	detail(w, r)
}
