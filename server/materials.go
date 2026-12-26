package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"regexp"

	"github.com/jackc/pgx/v5"
)

const materialKeyPattern = `^[a-f0-9]{40}\.(jpg|mp4|stl|glb|html|mp3|m4a|wav|ogg|txt|json|png|webp|webm|gcode|3mf)$`

var materialKey = regexp.MustCompile(materialKeyPattern)

// Keep the catalogue and the byte route under the same order and space policy.
// Transient provider references, private storage paths and request payloads
// must never be returned to the browser.
const orderFiles = `WITH files AS (
 SELECT m.key,m.kind,m.created,m.backend,m.source_key,m.view_side
 FROM media m WHERE m.oid=$1 AND (
   m.kind IN ('photo','preview','mono','model_grid','model_view','model','refine','slice')
   OR (m.kind IN ('memory','video','intro','html','audio','text')
       AND EXISTS(SELECT FROM spaces WHERE id=$1 AND deleted_at IS NULL)))
 AND m.key ~ '` + materialKeyPattern + `'
) `

// Read a consistent snapshot, including earlier attempts beyond the dashboard's
// global job limit. Resolve links through files even for legacy job payloads.
const materialQuery = orderFiles + `SELECT jsonb_build_object(
  'stage',o.stage,'revision',o.work_rev,
 'printJob',(SELECT jsonb_build_object('station',left(device,10),'state',state,'note',note,'updated',updated,
 'online',EXISTS(SELECT FROM print_stations s WHERE s.device=p.device AND s.seen>now()-interval '90 seconds'))
 FROM print_jobs p WHERE p.oid=o.id AND p.slice_key=o.snapshot->>'slice'),
 'stations',coalesce((SELECT jsonb_agg(left(device,10) ORDER BY device) FROM print_stations
 WHERE seen>now()-interval '90 seconds' AND o.stage IN ('slice_review','queued')),'[]'),
 'policy',(SELECT jsonb_build_object('rounds',rounds,'tokens',tokens) FROM refine_policy WHERE singleton),
 'usage',coalesce((` + usageRows + `),'[]'),
 'inspectionReady',EXISTS(SELECT FROM workshop WHERE digest<>'' AND inspection),
 'vision',EXISTS(SELECT FROM workshop WHERE digest<>'' AND vision),
 'original',(SELECT key FROM files WHERE kind='photo' AND key=o.snapshot->>'photo' AND o.snapshot->>'preview'=o.preview),
 'externalInput',EXISTS(SELECT FROM workshop WHERE digest<>'' AND external_input),'autoBase',EXISTS(SELECT FROM workshop WHERE digest<>'' AND auto_base),'nodeConfigured',EXISTS(SELECT FROM workshop WHERE digest<>''),
 'tasks',coalesce((SELECT jsonb_agg(t ORDER BY id DESC) FROM (SELECT id,step,state,message,instruction,cut,updated,result,revision,inspection,print_report AS report,round_limit AS "roundLimit",token_limit AS "tokenLimit",selected_round AS "bestRound",
 (SELECT jsonb_agg(jsonb_build_object('round',round_no,'decision',decision,'vertices',vertices,'count',jsonb_array_length(strokes)) ORDER BY round_no)
  FROM refine_samples WHERE task=node_tasks.id) AS rounds,(SELECT key FROM files WHERE key=node_tasks.source) AS source,continue_refine AS continuing,ARRAY(SELECT jsonb_object_keys(vision_refs)) AS refs FROM node_tasks WHERE oid=o.id ORDER BY id DESC LIMIT 30)t),'[]'),
 'grid',(SELECT key FROM files WHERE kind='model_grid' AND key=o.snapshot->>'grid'),
 'refinedByNode',EXISTS(SELECT FROM node_tasks WHERE oid=o.id AND step='refine' AND state='done' AND result=o.snapshot->>'refined'),
 'refined',(SELECT key FROM files WHERE kind='refine' AND key=o.snapshot->>'refined'),
 'slice',(SELECT key FROM files WHERE kind='slice' AND key=o.snapshot->>'slice'),
 'people',o.people,'created',o.created,'style',o.style,'engraving',o.engraving,
 'paid',o.payment_id IS NOT NULL,'needsAddress',coalesce(o.payment_id LIKE 'manual:%' AND o.shipping IS NULL,false),
 'tracking',o.tracking,'qr',s.code IS NOT NULL AND s.deleted_at IS NULL AND NOT EXISTS(SELECT FROM qr_stock WHERE code=s.code AND phase='void'),
 'sticker',(SELECT jsonb_build_object('id',q.id,'batch',q.batch,'phase',q.phase,'location',q.location,'eta',q.eta)
 FROM qr_stock q WHERE q.oid=o.id AND q.code=s.code AND q.phase<>'void'),
 'spaceDownloads',coalesce(s.downloads,0),'spaceLocked',coalesce(s.view_hash<>'',false),
 'space',CASE WHEN s.deleted_at IS NOT NULL THEN 'deleted' WHEN s.id IS NULL THEN 'missing'
              WHEN s.published<>'' THEN 'published' WHEN s.draft<>'' THEN 'draft' ELSE 'open' END,
 'confirmed',o.snapshot->>'preview'=o.preview AND o.preview<>'',
 'preview',(SELECT key FROM files WHERE kind='preview' AND key=o.preview),
 'model',(SELECT key FROM files WHERE kind='model' AND key=o.model),
 'white',(SELECT key FROM files WHERE kind='mono' AND key=coalesce(o.snapshot->>'white',(SELECT j.result_key FROM jobs j WHERE j.oid=o.id AND j.kind='mono' AND j.state='done' AND j.payload->>'Preview'=o.preview ORDER BY j.id DESC LIMIT 1))),
 'directions',coalesce(o.snapshot->'directions','[]'),
 'size',jsonb_build_array(o.snapshot->'height_mm',o.snapshot->'base_width_mm',o.snapshot->'base_depth_mm'),
 'files',coalesce((SELECT jsonb_agg(jsonb_build_object(
   'key',f.key,'kind',f.kind,'created',f.created,'storage',f.backend,
   'source',(SELECT key FROM files src WHERE src.key=f.source_key),
   'published',f.kind='video' AND f.key=s.published,'draft',f.kind='video' AND f.key=s.draft,
   'side',CASE WHEN f.kind='model_view' THEN coalesce(f.view_side,
     (SELECT side FROM unnest(ARRAY['front','back','left','right','top','bottom']) side WHERE o.snapshot->'views'->>side=f.key LIMIT 1)) END
 ) ORDER BY f.created,f.key) FROM files f),'[]'),
 'jobs',coalesce((SELECT jsonb_agg(jsonb_build_object(
   'id',j.id,'kind',j.kind,'state',j.state,'updated',j.updated,'failure',j.failure,
   'retries',j.retry_count,'retryAt',j.retry_at,'retryOf',j.retry_of,'modelReady',j.model_ready,
   'retryMode',(SELECT CASE WHEN r.resume THEN 'resume' ELSE 'restart' END FROM manual_job_retries r WHERE r.id=j.id),
   'result',(SELECT key FROM files WHERE kind=j.kind AND key=j.result_key AND j.state='done'),
   'style',CASE WHEN j.kind='preview' THEN j.payload->>'Style' END,
   'engraving',CASE WHEN j.kind='preview' THEN j.payload->>'Engraving' END,
   'preview',(SELECT key FROM files WHERE kind='preview' AND key=j.payload->>'Preview' AND j.kind IN ('mono','model_grid','model')),
   'photos',coalesce((SELECT jsonb_agg(f.key ORDER BY p.n)
      FROM jsonb_array_elements_text(nullif(j.payload->'Photos','null')) WITH ORDINALITY p(key,n)
      JOIN files f ON f.key=p.key AND ((j.kind='preview' AND f.kind='photo') OR (j.kind='video' AND f.kind='memory'))),'[]'),
   'intro',j.kind='video' AND j.payload->>'AIIntro'='true',
   'views',coalesce((SELECT jsonb_agg(f.key ORDER BY v.n)
     FROM unnest(ARRAY['back','left','right','top','bottom']) WITH ORDINALITY v(side,n)
     JOIN files f ON f.kind='model_view' AND f.key=j.payload->'views'->>v.side
     WHERE j.kind='model' AND (o.snapshot->'views'->>v.side=f.key OR (j.payload->'build'->>'grid'=f.source_key AND f.view_side=v.side))),'[]')
 ) ORDER BY j.id) FROM jobs j WHERE j.oid=o.id AND
 (j.kind IN ('preview','mono','model_grid','model') OR (j.kind='video' AND s.id IS NOT NULL AND s.deleted_at IS NULL))),'[]'),
 'events',coalesce((SELECT jsonb_agg(jsonb_build_object('action',action,'created',created) ORDER BY id)
 FROM events WHERE oid=o.id AND NOT obsolete AND action IN ('confirm','approve','refine','slice','approve-refine','approve-slice','dispatch-print','claim-print','return-print','reject-slice','print','finish','clear','reprint','bind-qr','ship','receive','complete')),'[]')
) FROM orders o LEFT JOIN spaces s ON s.id=o.id WHERE o.id=$1`

func orderMaterials(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var data json.RawMessage
	err := db.QueryRow(r.Context(), materialQuery, r.PathValue("id")).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "Not found")
		return
	}
	if err != nil {
		fail(w, 503, "Database unavailable")
		return
	}
	send(w, data)
}

// Additional formats for read-only inspection. Keep the public and signed file
// allowlist unchanged. HTML is always shown as inert text.
var materialTypes = map[string]string{
	".jpg": "image/jpeg", ".png": "image/png", ".webp": "image/webp",
	".mp4": "video/mp4", ".webm": "video/webm", ".ogg": "audio/ogg",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".wav": "audio/wav",
	".txt": "text/plain; charset=utf-8", ".json": "text/plain; charset=utf-8", ".html": "text/plain; charset=utf-8",
	".gcode": "application/octet-stream", ".3mf": "application/octet-stream", ".glb": "model/gltf-binary", ".stl": "model/stl",
}

func materialFile(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	id, key := r.PathValue("id"), r.PathValue("key")
	var kind string
	typ := materialTypes[filepath.Ext(key)]
	if typ == "" || db.QueryRow(r.Context(), orderFiles+`SELECT kind FROM files WHERE key=$2`, id, key).Scan(&kind) != nil {
		fail(w, 404, "Missing")
		return
	}
	if (!spaceStorageReady() || kind == "photo") && restore(key) != nil {
		fail(w, 503, "Media temporarily unavailable")
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	if kind == "preview" && r.URL.Query().Get("view") == "color" {
		servePortrait(w, r, id, key, false)
		return
	}
	w.Header().Set("Content-Type", typ)
	if spaceStorageReady() && kind != "photo" {
		externalFile(w, r, id, key)
		return
	}
	http.ServeFile(w, r, path(key))
}
