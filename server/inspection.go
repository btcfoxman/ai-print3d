package main

import (
	"encoding/json"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// A rejected candidate is not a rejection of the previous approved file.
func inspectionBlocked(tx pgx.Tx, id string) bool {
	var blocked bool
	err := tx.QueryRow(ctx, `SELECT coalesce((SELECT (t.print_report->>'blocked')::boolean
 FROM node_tasks t JOIN orders o ON t.oid=o.id WHERE t.oid=$1 AND t.print_report IS NOT NULL
 AND CASE WHEN t.inspection='refine' THEN t.result ELSE t.source END=o.snapshot->>'refined'
 ORDER BY t.id DESC LIMIT 1),false)`, id).Scan(&blocked)
	return err != nil || blocked
}

// Only measurements belong here. The heavy mesh stays in object storage.
type printReport struct {
	Limit       float64     `json:"limit"`
	Dimensions  []float64   `json:"dimensions"`
	Watertight  bool        `json:"watertight"`
	Opened      int         `json:"opened"`
	Nonmanifold int         `json:"nonmanifold"`
	Bodies      int         `json:"bodies"`
	Solid       bool        `json:"solid"`
	Crossings   *int        `json:"crossings"`
	Flat        bool        `json:"flat"`
	Contact     float64     `json:"contact"`
	Overhang    float64     `json:"overhang"`
	Samples     int         `json:"samples"`
	Valid       int         `json:"valid"`
	Thin        int         `json:"thin"`
	Minimum     *float64    `json:"minimum"`
	Percent     *float64    `json:"percent"`
	Markers     [][]float64 `json:"markers"`
	Changed     int         `json:"changed"`
	Before      *float64    `json:"before,omitempty"`
	Blocked     bool        `json:"blocked"`
}

func (p printReport) valid() bool {
	if p.Markers == nil || len(p.Markers) > p.Thin || len(p.Dimensions) != 3 || p.Limit < .2 || p.Limit > 3 || len(p.Markers) > 256 || p.Opened < 0 || p.Nonmanifold < 0 || p.Bodies < 0 || p.Contact < 0 || p.Overhang < 0 || p.Overhang > 100 || p.Changed < 0 || p.Samples < 0 || p.Samples > 1000000 || p.Valid < 0 || p.Valid > p.Samples || p.Thin < 0 || p.Thin > p.Valid || p.Crossings != nil && *p.Crossings < 0 {
		return false
	}
	for _, v := range p.Dimensions {
		if v < 0 || v > 10000 {
			return false
		}
	}
	for _, point := range p.Markers {
		if len(point) != 4 || point[3] < 0 || point[3] > p.Limit+.001 {
			return false
		}
		for _, v := range point {
			if v < -10000 || v > 10000 {
				return false
			}
		}
	}
	if p.Valid > 0 {
		if p.Minimum == nil || *p.Minimum < 0 || p.Percent == nil || *p.Percent < 0 || *p.Percent > 100 {
			return false
		}
		diff := *p.Percent - 100*float64(p.Thin)/float64(p.Valid)
		if diff < -0.0001 || diff > .0001 {
			return false
		}
	}
	if p.Changed > 0 && (p.Before == nil || *p.Before > 100 || p.Percent == nil || *p.Before <= *p.Percent) {
		return false
	}
	return p.Blocked || (p.Solid && p.Watertight && p.Flat && p.Contact > 0 && p.Opened == 0 && p.Nonmanifold == 0 && p.Bodies == 1 && p.Crossings != nil && *p.Crossings == 0 && p.Samples >= 1000 && 100*p.Valid >= 98*p.Samples && p.Dimensions[0] <= 230 && p.Dimensions[1] <= 230)
}

func receiveInspection(w http.ResponseWriter, r *http.Request, n int64) {
	if r.Method != "POST" {
		fail(w, 405, "POST")
		return
	}
	var body struct {
		Revision int64
		Report   printReport
	}
	if !input(w, r, &body) {
		return
	}
	p := body.Report
	if !p.valid() {
		fail(w, 400, "检测数据不完整")
		return
	}
	data, _ := json.Marshal(p)
	var id string
	// A lost acknowledgement may repeat the identical report. Never reattach it
	// after cancellation or after the input revision has changed.
	err := db.QueryRow(r.Context(), `UPDATE node_tasks t SET print_report=$3::jsonb,
 state=CASE WHEN $4 THEN 'failed' WHEN t.inspection='check' THEN 'done' ELSE 'running' END,
 message=CASE WHEN $4 THEN '打印适应性检查未通过，已停止并保留原件' WHEN t.inspection='check' THEN '检测完成，模型及后续工序保持不变' ELSE '检测已完成，等待回传' END,
 updated=now() FROM orders o WHERE t.id=$1 AND t.revision=$2 AND o.id=t.oid AND o.work_rev=t.revision
 AND (t.station='' OR t.station=$6) AND t.inspection IN ('refine','slice','check') AND (t.inspection='refine' OR $5::int=0)
 AND ((t.state='running' AND t.print_report IS NULL) OR (t.print_report=$3::jsonb AND (t.state='running' OR t.state='done' AND t.inspection='check' OR t.state='failed' AND $4)))
 RETURNING t.oid`, n, body.Revision, data, p.Blocked, p.Changed, stationID(r)).Scan(&id)
	if err != nil {
		fail(w, 409, "检测任务已变更")
		return
	}
	signal(id)
	send(w, M{"ok": true})
}
