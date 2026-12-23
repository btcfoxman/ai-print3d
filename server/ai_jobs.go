package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// A direct job link has to work after it has fallen out of the recent list.
// Files are resolved through the order material policy, never via raw payloads.
func adminAIJobs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	q := r.URL.Query()
	page, err := strconv.Atoi(q.Get("page"))
	id, idErr := strconv.ParseInt(q.Get("id"), 10, 64)
	term := strings.ToLower(strings.TrimSpace(q.Get("q")))
	if (err != nil && q.Get("page") != "") || page < 0 || page > 1000000 || (q.Get("id") != "" && (idErr != nil || id <= 0)) || len(term) > 128 {
		fail(w, 400, "无效筛选")
		return
	}
	var data json.RawMessage
	err = db.QueryRow(r.Context(), `WITH matched AS (
 SELECT j.id FROM jobs j WHERE ($1::bigint=0 OR j.id=$1)
 AND ($2='' OR j.state=$2) AND ($3='' OR j.kind=$3)
 AND ($4='' OR strpos(lower(concat_ws(' ',j.oid,'#'||j.id,j.payload->>'engine',j.ai_plan->j.kind->>'model')), $4)>0
  OR EXISTS(SELECT FROM ai_calls a WHERE a.job_id=j.id AND strpos(lower(concat_ws(' ',a.model,a.request_id)), $4)>0))
 ), page AS (SELECT id FROM matched ORDER BY id DESC LIMIT 25 OFFSET $5)
 SELECT jsonb_build_object('total',(SELECT count(*) FROM matched),'records',coalesce(jsonb_agg(t ORDER BY t.id DESC),'[]')) FROM (
 SELECT j.id,j.oid,j.kind,j.state,j.updated,j.created,j.failure,j.retry_count,j.retry_at,j.retry_of,j.model_ready,j.credits,
 CASE WHEN j.kind='model' THEN coalesce(j.payload->>'engine','hy-3d-3.6') ELSE coalesce(j.ai_plan->j.kind->>'model',calls.model) END AS model,
 CASE WHEN j.kind='model' AND j.payload->>'engine' IS NOT NULL THEN 'aiid'
 WHEN j.kind<>'model' AND (j.kind<>'video' OR j.payload->>'AIIntro'='true') THEN coalesce(j.payload->>'ai_provider','iapi') END AS provider,
 calls.count,calls.request_id,
 CASE WHEN $1>0 THEN j.ai_plan END AS plan,
 CASE WHEN $1>0 AND j.kind='model' THEN o.snapshot->'requirements' END AS requirements,
 CASE WHEN j.kind='model' THEN o.snapshot->'directions' END AS directions
 FROM page JOIN jobs j USING(id) LEFT JOIN orders o ON o.id=j.oid
 LEFT JOIN LATERAL (
 SELECT count(*) AS count,(array_agg(a.model ORDER BY a.id) FILTER(WHERE a.model<>'' AND a.operation NOT IN ('文本','正面检查')))[1] AS model,
 (array_agg(a.request_id ORDER BY (a.failure<>'') DESC,a.id DESC) FILTER(WHERE a.request_id<>''))[1] AS request_id
 FROM ai_calls a WHERE a.job_id=j.id AND a.started>=now()-interval '30 days'
 ) calls ON true
 ) t`, id, q.Get("state"), q.Get("kind"), term, page*25).Scan(&data)
	if err != nil {
		fail(w, 503, "任务读取失败")
		return
	}
	send(w, data)
}
