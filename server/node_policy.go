package main

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
)

func refinePolicy(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	var cfg struct {
		Rounds int  `json:"rounds"`
		Tokens *int `json:"tokens"`
	}
	var err error
	if r.Method == "POST" {
		if !input(w, r, &cfg) {
			return
		}
		if cfg.Rounds < 1 || cfg.Rounds > 30 || cfg.Tokens == nil || *cfg.Tokens < 0 || *cfg.Tokens > 100000000 {
			fail(w, 400, "轮次需为 1–30，Token 限额需为 0–100000000 的整数")
			return
		}
		_, err = db.Exec(r.Context(), "UPDATE refine_policy SET rounds=$1,tokens=$2 WHERE singleton", cfg.Rounds, *cfg.Tokens)
	} else {
		err = db.QueryRow(r.Context(), "SELECT rounds,tokens FROM refine_policy WHERE singleton").Scan(&cfg.Rounds, &cfg.Tokens)
	}
	if err != nil {
		fail(w, 503, "无法读取或保存精修策略")
		return
	}
	send(w, cfg)
}

type strokeSample struct {
	Crop    int       `json:"crop"`
	Feature string    `json:"feature"`
	X       float64   `json:"x"`
	Y       float64   `json:"y"`
	Radius  float64   `json:"radius"`
	Move    []float64 `json:"move"`
}

func (s strokeSample) valid() bool {
	switch s.Feature {
	case "eye", "nose", "mouth", "brow", "cheek", "chin", "jaw":
	default:
		return false
	}
	if s.Crop < 1 || s.Crop > 6 || s.X < 50 || s.X > 950 || s.Y < 50 || s.Y > 950 || s.Radius < 1 || s.Radius > 9 || len(s.Move) != 3 {
		return false
	}
	for _, d := range s.Move {
		if math.Abs(d) > .9 {
			return false
		}
	}
	return true
}

// AIID statements are scoped to the workstation's key. Only the matched
// integer totals and conversion factors leave the workstation.
type nodeBill struct {
	Unit, Debit, Refund, Tokens int64
	Rate                        float64
	Currency                    string
}

var aiidID = regexp.MustCompile(`^[0-9]{15,23}[a-zA-Z0-9]{16}$`)

func (b *nodeBill) valid() bool {
	if b == nil || b.Unit <= 0 || b.Unit > 1e12 || b.Rate <= 0 || b.Rate > 1e8 ||
		b.Debit < 0 || b.Debit > 1e13 || b.Refund < 0 || b.Refund > b.Debit ||
		b.Tokens < 0 || b.Tokens > 1e9 || float64(b.Debit-b.Refund)*b.Rate/float64(b.Unit) >= 1e7 {
		return false
	}
	switch b.Currency {
	case "💎", "CNY", "USD", "EUR":
		return true
	}
	return false
}

// The archive deliberately excludes prompts, images, free text, paths and order identifiers.
func storeNodeUsage(tx pgx.Tx, e nodeEvent, at time.Time) error {
	if e.Kind == "ai" {
		m := e.Meter
		{
			legacy := readMeter([]byte(e.Result))
			m.engine = legacy.engine
			if m.engine == "" {
				var info struct{ Model string }
				if json.Unmarshal([]byte(e.Request), &info) == nil {
					m.engine = ref(info.Model, "")
				}
			}
			m.split = legacy.split
			if m.Counts != nil {
				m.split = splitTokens(m.Counts, m.Tokens)
			}
			if m.split != nil && m.Tokens != nil && *m.Tokens != m.split.total() {
				m.split = nil
			}
			if m.Tokens == nil {
				m.Tokens = legacy.Tokens
			}
			if m.Amount == nil {
				m.Amount, m.Currency = legacy.Amount, legacy.Currency
			}
		}
		m.sanitize()
		_, err := tx.Exec(ctx, `INSERT INTO order_usage(source,oid,step,kind,job,started,host,tokens,amount,currency,basis,round_no,failed,engine,token_split)
 SELECT 'pc:'||$1,oid,step,'text',-id,$3,'pc',$4,$5,$6,CASE WHEN $6='' THEN '' ELSE 'response' END,$7,$8,$9,$10
 FROM node_tasks WHERE id=$2 ON CONFLICT(source) DO UPDATE SET token_split=excluded.token_split,engine=excluded.engine
 WHERE order_usage.job=excluded.job AND order_usage.token_split IS NULL AND excluded.token_split IS NOT NULL`, e.ID, e.Task, at, m.Tokens, m.Amount, m.Currency, m.Round, e.Failed, m.engine, m.split)
		b := e.AIIDBill
		if err != nil || !aiidID.MatchString(e.AIIDRequest) {
			return err
		}
		if !b.valid() {
			_, err = tx.Exec(ctx, `UPDATE order_usage SET request_id=$3
              WHERE source='pc:'||$1 AND job=$2 AND request_id=''`, e.ID, -e.Task, e.AIIDRequest)
			return err
		}
		// Replays replace a statement snapshot. Do not forget refunds when an
		// older batch arrives or a charge falls out of the provider's window.
		_, err = tx.Exec(ctx, `UPDATE order_usage SET request_id=$3,
          amount=($4::bigint::numeric/$5::bigint)*$6::numeric,currency=$7,basis='ledger',
          tokens=coalesce(tokens,nullif($8::bigint,0)),pc_bill=$9,reconciled_at=now()
          WHERE source='pc:'||$1 AND job=$2 AND host='pc' AND request_id IN ('',$3)
          AND NOT EXISTS(SELECT FROM order_usage WHERE host='pc' AND request_id=$3 AND basis='ledger' AND source<>'pc:'||$1)
          AND (pc_bill IS NULL OR ((pc_bill->>'Debit')::bigint<=$10 AND (pc_bill->>'Refund')::bigint<=$11))`,
			e.ID, -e.Task, e.AIIDRequest, b.Debit-b.Refund, b.Unit, b.Rate, b.Currency, b.Tokens, b, b.Debit, b.Refund)
		return err
	}
	if e.Kind != "runtime" {
		return nil
	}
	var s struct {
		Round, Best, Vertices int
		Decision              string
		Strokes               []strokeSample
	}
	if json.Unmarshal([]byte(e.Result), &s) != nil {
		return nil
	}
	if e.Title == "选定精修轮次" && s.Best > 0 && s.Best <= 30 {
		_, err := tx.Exec(ctx, "UPDATE node_tasks SET selected_round=$2 WHERE id=$1 AND selected_round IS NULL AND $2<=round_limit", e.Task, s.Best)
		return err
	}
	if e.Title != "精修轮次" || s.Round < 1 || s.Round > 30 || s.Vertices < 0 || s.Vertices > 100000000 || s.Strokes == nil || len(s.Strokes) > 12 {
		return nil
	}
	switch s.Decision {
	case "accept", "improve", "keep", "retry", "review", "remodel", "geometry", "budget", "duplicate", "error":
	default:
		return nil
	}
	for _, stroke := range s.Strokes {
		if !stroke.valid() {
			return nil
		}
	}
	data, _ := json.Marshal(s.Strokes)
	_, err := tx.Exec(ctx, `INSERT INTO refine_samples(task,round_no,decision,vertices,strokes)
 SELECT id,$2,$3,$4,$5 FROM node_tasks WHERE id=$1 AND step='refine' AND $2<=round_limit ON CONFLICT DO NOTHING`, e.Task, s.Round, s.Decision, s.Vertices, data)
	return err
}

func sampleExport(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	rows, err := db.Query(r.Context(), `SELECT jsonb_build_object('session',dense_rank() OVER(ORDER BY n.id),'version',n.node_version,
 'round',s.round_no,'decision',s.decision,'vertices',s.vertices,'strokes',s.strokes,'selected',coalesce(n.selected_round=s.round_no,false),
 'taskState',n.state,'thinPercent',n.print_report->'percent','blocked',n.print_report->'blocked')
 FROM refine_samples s JOIN node_tasks n ON n.id=s.task ORDER BY n.id,s.round_no`)
	if err != nil {
		fail(w, 503, "导出失败")
		return
	}
	defer rows.Close()
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", `attachment; filename="refinement.jsonl"`)
	for rows.Next() {
		var line json.RawMessage
		if rows.Scan(&line) != nil {
			return
		}
		if _, err = w.Write(append(line, '\n')); err != nil {
			return
		}
	}
}
