package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/jackc/pgx/v5"
	"io"
	"log"
	"net/http"
	"net/url"
	"time"
)

// Only query the read-only billing API on the original, allowlisted provider.
// A customer-supplied OpenAI compatible host never receives a billing request.
func readBill(c context.Context, host, key, path string, out any) error {
	if host != "api.aiid.edu.kg" && host != "api.iapi.si" && host != "iapi.si" {
		return errors.New("unknown host")
	}
	req, err := http.NewRequestWithContext(c, "GET", "https://"+host+"/api/"+path, nil)
	if err != nil {
		return err
	}
	if path == "log/token" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("User-Agent", "Print3D/1.0")
	res, err := aiClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New("billing API unavailable")
	}
	var envelope struct {
		Success bool
		Data    json.RawMessage
	}
	if json.NewDecoder(io.LimitReader(res.Body, 12<<20)).Decode(&envelope) != nil || !envelope.Success {
		return errors.New("no statement")
	}
	return json.Unmarshal(envelope.Data, out)
}

type gatewayLog struct {
	Type       int
	Quota      int64
	Prompt     int64  `json:"prompt_tokens"`
	Completion int64  `json:"completion_tokens"`
	Request    string `json:"request_id"`
	Other      string
}
type sums struct {
	debits, refunds, tokens int64
	found                   bool
}
type billTarget struct{ request, remote string }

func matchingBills(targets map[string]billTarget, logs []gatewayLog) map[string]*sums {
	index := map[string]string{}
	add := func(key, source string) {
		if old, ok := index[key]; ok && old != source {
			index[key] = ""
			return
		}
		index[key] = source
	}
	for id, t := range targets {
		if t.request != "" {
			add("r:"+t.request, id)
		}
		if t.remote != "" {
			add("t:"+t.remote, id)
		}
	}
	totals := map[string]*sums{}
	for _, item := range logs {
		if (item.Type != 2 && item.Type != 6) || item.Quota < 0 || item.Quota > 1e13 {
			continue
		}
		var info struct {
			Task     string `json:"task_id"`
			Response string `json:"response_id"`
		}
		_ = json.Unmarshal([]byte(item.Other), &info)
		id := index["r:"+item.Request]
		ambiguous := false
		for _, task := range []string{info.Task, info.Response} {
			if task == "" {
				continue
			}
			if k := index["t:"+hash(task)]; k != "" {
				if id != "" && k != id {
					ambiguous = true
					break
				}
				id = k
			}
		}
		if ambiguous || id == "" {
			continue
		}
		t := totals[id]
		if t == nil {
			t = &sums{}
			totals[id] = t
		}
		if item.Type == 6 {
			t.refunds += item.Quota
			continue
		}
		t.found = true
		t.debits += item.Quota
		if item.Prompt >= 0 && item.Completion >= 0 && item.Prompt < 1e9 && item.Completion < 1e9 {
			t.tokens += item.Prompt + item.Completion
		}
	}
	return totals
}
func reconcileProvider(host, key string) error {
	if key == "" {
		return nil
	}
	c, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rows, err := db.Query(c, `SELECT source,request_id,remote_hash FROM order_usage WHERE host=$1 AND (request_id<>'' OR remote_hash<>'')
  AND (reconciled_at IS NULL OR started>now()-interval '1 hour' OR (started>now()-interval '30 days' AND reconciled_at<now()-interval '6 hours'))`, host)
	if err != nil {
		return err
	}
	targets := map[string]billTarget{}
	for rows.Next() {
		var id string
		var t billTarget
		if err = rows.Scan(&id, &t.request, &t.remote); err != nil {
			rows.Close()
			return err
		}
		targets[id] = t
	}
	if rows.Err() != nil {
		return rows.Err()
	}
	if len(targets) == 0 {
		return nil
	}
	var status struct {
		Unit    int64   `json:"quota_per_unit"`
		Display string  `json:"quota_display_type"`
		Symbol  string  `json:"custom_currency_symbol"`
		Custom  float64 `json:"custom_currency_exchange_rate"`
		CNY     float64 `json:"usd_exchange_rate"`
	}
	if err = readBill(c, host, key, "status", &status); err != nil {
		return err
	}
	currency, rate := "USD", 1.0
	switch status.Display {
	case "CUSTOM":
		currency, rate = status.Symbol, status.Custom
	case "CNY":
		currency, rate = "CNY", status.CNY
	case "USD":
	default:
		currency, rate = "quota", float64(status.Unit)
	}
	if rate <= 0 || rate > 1e8 || status.Unit <= 0 || currency == "" || len(currency) > 12 {
		return errors.New("unknown billing unit")
	}
	var logs []gatewayLog
	if err = readBill(c, host, key, "log/token", &logs); err != nil {
		return err
	}
	totals := matchingBills(targets, logs)
	batch := &pgx.Batch{}
	for id, t := range totals {
		// Never treat a refund alone in a truncated statement as a new credit.
		if !t.found || t.refunds > t.debits {
			continue
		}
		batch.Queue(`UPDATE order_usage SET amount=($2::bigint::numeric/$3::bigint)*$4::numeric,currency=$5,basis='ledger',
    tokens=CASE WHEN kind='text' THEN coalesce(tokens,nullif($6::bigint,0)) ELSE tokens END WHERE source=$1`, id, t.debits-t.refunds, status.Unit, rate, currency, t.tokens)
	}
	keys := make([]string, 0, len(targets))
	for id := range targets {
		keys = append(keys, id)
	}
	batch.Queue(`UPDATE order_usage SET reconciled_at=now() WHERE source=ANY($1)`, keys)
	return db.SendBatch(c, batch).Close()
}
func reconcileUsageLoop() {
	if err := backfillUsage(); err != nil {
		log.Print("usage backfill unavailable")
	}
	for {
		for _, provider := range []string{"aiid", "iapi"} {
			cfg, err := modelsFor(provider)
			if err != nil || cfg.key == "" {
				continue
			}
			u, err := url.Parse(cfg.base)
			if err != nil || u.Scheme != "https" || u.Port() != "" {
				continue
			}
			if err = reconcileProvider(u.Hostname(), cfg.key); err != nil {
				log.Printf("usage reconciliation pending for %s", provider)
			}
		}
		time.Sleep(2 * time.Minute)
	}
}
