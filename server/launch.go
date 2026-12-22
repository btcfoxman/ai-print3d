package main

import (
	"github.com/wechatpay-apiv3/wechatpay-go/utils"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
)

const capacitySQL = `SELECT greatest(0,2-count(*)) FROM orders
 WHERE stage NOT IN ('expired','refunded') AND
 (created>=date_trunc('day',now(),'Asia/Shanghai') OR EXISTS (
  SELECT FROM events WHERE oid=orders.id AND action='manual-reactivated'
  AND events.created>=date_trunc('day',now(),'Asia/Shanghai')))`

func missing(region string) []string {
	names := []string{"PUBLIC_ORIGIN", "AIID_KEY", "SUPPORT_EMAIL"}
	switch region {
	case "alipay":
		names = append(names, "ALIPAY_BASE_URL", "ALIPAY_APP_ID", "ALIPAY_SECRET")
		if env("ALIPAY_CHECKOUT_URL") != "" {
			names = append(names, "ALIPAY_CHECKOUT_URL")
		}
	case "us":
		names = append(names, "STRIPE_SECRET", "STRIPE_WEBHOOK")
	case "cn":
		names = append(names, "WX_APPID", "WX_SECRET", "WX_MCHID", "WX_SERIAL", "WX_KEY", "WX_PUBLIC", "WX_PUBLIC_ID", "WX_V3")
	default:
		return []string{"region"}
	}
	bad := []string{}
	if db == nil {
		if env("IAPI_KEY") == "" {
			bad = append(bad, "IAPI_KEY")
		}
	} else if c, err := activeModels(); err != nil || c.key == "" {
		bad = append(bad, "IAPI_KEY")
	}
	for _, k := range names {
		v := env(k)
		valid := strings.TrimSpace(v) != ""
		switch k {
		case "ALIPAY_BASE_URL", "ALIPAY_CHECKOUT_URL":
			valid = securePayURL(v)
		case "SUPPORT_EMAIL":
			a, e := mail.ParseAddress(v)
			valid = e == nil && a.Address == v
		case "WX_KEY":
			_, e := utils.LoadPrivateKey(strings.ReplaceAll(v, `\n`, "\n"))
			valid = e == nil
		case "WX_PUBLIC":
			_, e := utils.LoadPublicKey(strings.ReplaceAll(v, `\n`, "\n"))
			valid = e == nil
		case "WX_V3":
			valid = len(v) == 32
		case "STRIPE_SECRET":
			valid = strings.HasPrefix(v, "sk_live_") || strings.HasPrefix(v, "rk_live_") ||
				(public() != "https://3d.kuaxixing.com" && strings.HasPrefix(v, "sk_test_"))
		case "STRIPE_WEBHOOK":
			valid = strings.HasPrefix(v, "whsec_")
		}
		if !valid {
			bad = append(bad, k)
		}
	}
	return bad
}

func enabled(region string) bool {
	channels := env("PAYMENT_CHANNELS")
	if channels == "" {
		channels = "cn,us"
	}
	return env("SALES_ENABLED") == "true" && strings.Contains(","+channels+",", ","+region+",") && len(missing(region)) == 0
}

func catalog(w http.ResponseWriter, r *http.Request) {
	internal := r.URL.Path == "/admin/launch"
	if internal && !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var left int
	if db.QueryRow(ctx, capacitySQL).Scan(&left) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	out := M{"alipay": enabled("alipay"), "us": enabled("us"), "cn": enabled("cn"), "products": productsJSON, "solo": M{"usd": portrait(1).USD, "cny": portrait(1).CNY}, "remaining": left, "support": env("SUPPORT_EMAIL")}
	if internal {
		out["sales"] = env("SALES_ENABLED") == "true"
		out["missing"] = M{"alipay": missing("alipay"), "us": missing("us"), "cn": missing("cn")}
	}
	send(w, out)
}

type delivery struct{ Name, Street, City, State, Zip, Phone string }

var zipPattern = regexp.MustCompile(`^[0-9]{5}(-[0-9]{4})?$`)

func (a delivery) valid() bool {
	const states = " AL AZ AR CA CO CT DE FL GA ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY "
	for _, v := range []string{a.Name, a.Street, a.City} {
		if strings.TrimSpace(v) == "" || len(v) > 160 || strings.ContainsAny(v, "\r\n") {
			return false
		}
	}
	return len(a.State) == 2 && strings.Contains(states, " "+a.State+" ") && zipPattern.MatchString(a.Zip)
}
