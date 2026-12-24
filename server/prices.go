package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

// OpenAI input already includes cached reads. Native cache_read_input_tokens /
// cache_creation_input_tokens may be separate. Check the total before pricing.
type tokenSplit struct {
	Input  int `json:"input"`
	Output int `json:"output"`
	Read   int `json:"read"`
	Write  int `json:"write"`
}

func splitTokens(u M, reported *int64) *tokenSplit {
	input, ok := u["prompt_tokens"]
	if !ok {
		input = u["input_tokens"]
	}
	output, ok := u["completion_tokens"]
	if !ok {
		output = u["output_tokens"]
	}
	if quantity(input) == nil || quantity(output) == nil {
		return nil
	}
	d := tokenSplit{Input: intQuantity(input), Output: intQuantity(output)}
	details, _ := u["prompt_tokens_details"].(M)
	if details == nil {
		details, _ = u["input_tokens_details"].(M)
	}
	get := func(keys ...string) int {
		for _, k := range keys {
			if n := intQuantity(details[k]); n > 0 {
				return n
			}
			if n := intQuantity(u[k]); n > 0 {
				return n
			}
		}
		return 0
	}
	d.Read = get("cached_tokens", "cache_read_input_tokens", "cache_read_tokens", "prompt_cache_hit_tokens")
	d.Write = get("cache_creation_input_tokens", "cache_creation_tokens", "cache_write_tokens")
	cached := d.Read + d.Write
	sum := d.Input + d.Output
	separate := u["input_tokens"] != nil && u["prompt_tokens"] == nil && (u["cache_read_input_tokens"] != nil || u["cache_creation_input_tokens"] != nil)
	if reported != nil {
		switch int(*reported) {
		case sum:
			separate = false
		case sum + cached:
			separate = true
		default:
			return nil
		}
	}
	if !separate {
		d.Input -= cached
	}
	if d.Input < 0 {
		return nil
	}
	return &d
}
func (t tokenSplit) total() int64 { return int64(t.Input + t.Output + t.Read + t.Write) }

type prices struct {
	Model    string             `json:"model"`
	Currency string             `json:"currency"`
	Rates    map[string]float64 `json:"rates"`
}

func priceSettings(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	if r.Method == "POST" {
		var p prices
		if !input(w, r, &p) {
			return
		}
		p.Model = strings.TrimSpace(p.Model)
		if p.Model != "" && ref(p.Model, "") == "" || p.Rates == nil {
			fail(w, 400, "请检查模型名称及价格")
			return
		}
		switch p.Currency {
		case "USD", "CNY", "EUR", "💎":
		default:
			fail(w, 400, "不支持的计价单位")
			return
		}
		for k, v := range p.Rates {
			switch k {
			case "input", "output", "read", "write", "image", "video", "model":
			default:
				fail(w, 400, "未知计价项")
				return
			}
			if v < 0 || v > 1000000 {
				fail(w, 400, "价格需在 0 到 1000000 之间")
				return
			}
		}
		var err error
		if len(p.Rates) == 0 {
			_, err = db.Exec(r.Context(), "DELETE FROM usage_prices WHERE model=$1", p.Model)
		} else {
			_, err = db.Exec(r.Context(), `INSERT INTO usage_prices(model,currency,rates) VALUES($1,$2,$3)
   ON CONFLICT(model) DO UPDATE SET currency=excluded.currency,rates=excluded.rates`, p.Model, p.Currency, p.Rates)
		}
		if err != nil {
			fail(w, 503, "保存价格失败")
			return
		}
	}
	var data json.RawMessage
	err := db.QueryRow(r.Context(), `SELECT jsonb_build_object('prices',coalesce((SELECT jsonb_agg(p ORDER BY model) FROM usage_prices p),'[]'),
 'models',coalesce((SELECT jsonb_agg(DISTINCT engine) FROM order_usage WHERE engine<>''),'[]'))`).Scan(&data)
	if err != nil {
		fail(w, 503, "读取价格失败")
		return
	}
	send(w, data)
}

// Keep the actual amount immutable. Changes to the price book are reflected
// on read, including historical entries that have no provider receipt.
const usageRows = `SELECT jsonb_agg(jsonb_build_object(
 'id',u.source,'step',u.step,'job',u.job,'kind',u.kind,'tokens',u.tokens,'output',u.output_count,
 'seconds',u.seconds,'credits',u.credits,'engine',u.engine,'split',u.token_split,
 'amount',coalesce(u.amount,round(calc.estimate,10)),
 'currency',CASE WHEN u.amount IS NOT NULL THEN u.currency ELSE p.currency END,
 'basis',CASE WHEN u.amount IS NULL AND calc.estimate IS NOT NULL THEN 'estimate' ELSE u.basis END,
 'started',u.started,'round',u.round_no,'failed',u.failed) ORDER BY u.started)
 FROM order_usage u
 LEFT JOIN LATERAL (SELECT currency,rates FROM usage_prices WHERE model IN ('',u.engine) ORDER BY model DESC LIMIT 1)p ON u.amount IS NULL
 LEFT JOIN LATERAL (SELECT CASE
 WHEN u.kind='text' AND jsonb_typeof(u.token_split)='object' THEN
  (SELECT CASE WHEN bool_and(v.value::bigint=0 OR p.rates ? v.key) THEN sum(v.value::numeric*(p.rates->>v.key)::numeric)/1000000 END
   FROM jsonb_each_text(u.token_split)v)
 WHEN u.kind='image' AND u.output_count>0 THEN u.output_count*(p.rates->>'image')::numeric
 WHEN u.kind='video' AND u.output_count>0 AND u.seconds>0 THEN u.seconds*(p.rates->>'video')::numeric
 WHEN u.kind='model' AND u.output_count>0 THEN u.output_count*(p.rates->>'model')::numeric
 END estimate)calc ON u.amount IS NULL AND p.rates IS NOT NULL
 WHERE u.oid=o.id`
