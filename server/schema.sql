CREATE TABLE IF NOT EXISTS customers(
 id text PRIMARY KEY, login text NOT NULL UNIQUE, password_hash text NOT NULL, created timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS address_books(
 customer_id text REFERENCES customers ON DELETE CASCADE, region text CHECK(region IN ('cn','us')),
 entries jsonb NOT NULL CHECK(jsonb_typeof(entries)='array'), PRIMARY KEY(customer_id,region));
CREATE TABLE IF NOT EXISTS customer_sessions(
 digest text PRIMARY KEY, customer_id text NOT NULL REFERENCES customers ON DELETE CASCADE, expires timestamptz NOT NULL);
CREATE INDEX IF NOT EXISTS session_expiry ON customer_sessions(expires);
CREATE TABLE IF NOT EXISTS orders(
 id text primary key, owner_hash text not null, region text not null, price integer not null, currency text not null,
 stage text not null default 'pending', shipping jsonb, payment_id text unique, style text default '', engraving text default '',
 photo text default '', preview text default '', draws int default 0, snapshot jsonb, model text default '', tracking text default '',
 created timestamptz default now(), updated timestamptz default now(), cost_cents int default 0);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS people integer NOT NULL DEFAULT 1 CHECK(people BETWEEN 1 AND 6);
CREATE INDEX IF NOT EXISTS customer_orders ON orders(owner_hash,created DESC);
CREATE TABLE IF NOT EXISTS spaces(
 id text primary key references orders, code text unique, manager_hash text not null,
 draft text default '', published text default '', transfer_hash text unique, expires timestamptz);
CREATE SEQUENCE IF NOT EXISTS qr_batch_seq;
CREATE TABLE IF NOT EXISTS qr_stock(
 id bigserial PRIMARY KEY, batch bigint NOT NULL DEFAULT 0, code text UNIQUE NOT NULL,
 phase text NOT NULL DEFAULT 'new' CHECK(phase IN ('new','making','ready','used','void')),
 oid text REFERENCES spaces(id), location text NOT NULL DEFAULT '', eta date, note text NOT NULL DEFAULT '',
 created timestamptz NOT NULL DEFAULT now(), updated timestamptz NOT NULL DEFAULT now(),
 CHECK(phase<>'used' OR oid IS NOT NULL));
CREATE UNIQUE INDEX IF NOT EXISTS qr_current ON qr_stock(oid) WHERE phase<>'void';
CREATE INDEX IF NOT EXISTS qr_available ON qr_stock(phase,id) WHERE oid IS NULL;
CREATE INDEX IF NOT EXISTS qr_batch ON qr_stock(batch,id);
-- Preserve printed links from before the inventory rollout. No new labels are issued here.
INSERT INTO qr_stock(batch,code,phase,oid)
 SELECT -1,s.code,'used',s.id FROM spaces s WHERE s.code IS NOT NULL
 AND NOT EXISTS(SELECT FROM qr_stock q WHERE q.code=s.code) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS jobs(
 id bigserial primary key, oid text references orders, kind text not null, payload jsonb not null, state text default 'queued',
 external_id text default '', credits int default 0, created timestamptz default now(), updated timestamptz default now());
-- A redraw may finish before the preceding design's white comparison.
CREATE UNIQUE INDEX IF NOT EXISTS active_job_per_order ON jobs(oid,kind)
 WHERE kind <> 'mono' AND state IN ('queued','running');
CREATE UNIQUE INDEX IF NOT EXISTS active_white_per_design ON jobs(oid,(payload->>'Preview'))
 WHERE kind='mono' AND state IN ('queued','running');
DROP INDEX IF EXISTS one_active;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS result_key text;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS retry_count integer NOT NULL DEFAULT 0;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS retry_at timestamptz;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS retry_of bigint;
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS model_ready boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS order_job_history ON jobs(oid,kind,id DESC);
CREATE INDEX IF NOT EXISTS mono_for_preview ON jobs(oid,(payload->>'Preview'),id DESC) WHERE kind='mono';
CREATE TABLE IF NOT EXISTS events(id bigserial primary key, oid text, action text, created timestamptz default now());
CREATE TABLE IF NOT EXISTS media(key text primary key, oid text references orders, kind text, created timestamptz default now());
-- A production revision changes whenever a work ticket or its inputs change.
ALTER TABLE orders ADD COLUMN IF NOT EXISTS work_rev bigint NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS workshop(singleton boolean PRIMARY KEY CHECK(singleton),digest text NOT NULL,seen timestamptz);
CREATE TABLE IF NOT EXISTS node_tasks(
 id bigserial PRIMARY KEY, oid text NOT NULL REFERENCES orders ON DELETE CASCADE, revision bigint NOT NULL,
 step text NOT NULL CHECK(step IN ('refine','slice')), source text NOT NULL, instruction text NOT NULL, cut double precision NOT NULL,
 state text NOT NULL DEFAULT 'queued', message text NOT NULL DEFAULT '', result text, updated timestamptz NOT NULL DEFAULT now(), UNIQUE(oid,revision));
-- NULL means automatic pedestal recognition. Preserve measurements on legacy jobs.
ALTER TABLE node_tasks ALTER COLUMN cut DROP NOT NULL;
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS vision_refs jsonb NOT NULL DEFAULT '{}';
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS inspection text NOT NULL DEFAULT '';
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS print_report jsonb;
ALTER TABLE workshop ADD COLUMN IF NOT EXISTS inspection boolean NOT NULL DEFAULT false;
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS continue_refine boolean NOT NULL DEFAULT false;
ALTER TABLE workshop ADD COLUMN IF NOT EXISTS vision boolean NOT NULL DEFAULT false;
-- Browser receipts are tied to one immutable source and order revision.
CREATE TABLE IF NOT EXISTS work_uploads(
 id text PRIMARY KEY,oid text NOT NULL, step text NOT NULL, revision bigint NOT NULL,
 source text NOT NULL, key text NOT NULL UNIQUE, bucket text NOT NULL, object_key text NOT NULL, size bigint NOT NULL,
 session text NOT NULL DEFAULT '',committed boolean NOT NULL DEFAULT false,state text NOT NULL DEFAULT 'pending',
 updated timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS work_uploads_expiry ON work_uploads(updated);
CREATE TABLE IF NOT EXISTS node_uploads(
 task bigint PRIMARY KEY REFERENCES node_tasks ON DELETE CASCADE, key text UNIQUE NOT NULL,
 bucket text NOT NULL, object_key text NOT NULL, size bigint NOT NULL, session text NOT NULL DEFAULT '');
ALTER TABLE workshop ADD COLUMN IF NOT EXISTS external_input boolean NOT NULL DEFAULT false;
ALTER TABLE workshop ADD COLUMN IF NOT EXISTS pinned_version text NOT NULL DEFAULT '';
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS node_version text NOT NULL DEFAULT '';
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS station text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS print_stations(
 device text PRIMARY KEY, seen timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS print_jobs(
 oid text PRIMARY KEY REFERENCES orders ON DELETE CASCADE, slice_key text NOT NULL, device text NOT NULL,
 state text NOT NULL CHECK(state IN ('review','rejected','claimed','returned','assigned','printing')),
 note text NOT NULL DEFAULT '', updated timestamptz NOT NULL DEFAULT now());
CREATE INDEX IF NOT EXISTS print_station_jobs ON print_jobs(device,state);
CREATE TABLE IF NOT EXISTS s3_settings(
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), credential bytea,
 link_seconds int NOT NULL DEFAULT 900 CHECK(link_seconds BETWEEN 60 AND 3600));
INSERT INTO s3_settings DEFAULT VALUES ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS node_releases(
 build int PRIMARY KEY CHECK(build>0), bucket text NOT NULL, manifest_sha text NOT NULL,
 published timestamptz NOT NULL DEFAULT now());
CREATE TABLE IF NOT EXISTS node_installs(
 version text NOT NULL, device text NOT NULL, seen timestamptz NOT NULL DEFAULT now(), PRIMARY KEY(version,device));
ALTER TABLE workshop ADD COLUMN IF NOT EXISTS auto_base boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS node_pending ON node_tasks(id) WHERE state='queued';
ALTER TABLE events ADD COLUMN IF NOT EXISTS obsolete boolean NOT NULL DEFAULT false;
ALTER TABLE media ADD COLUMN IF NOT EXISTS source_key text;
ALTER TABLE media ADD COLUMN IF NOT EXISTS view_side text;
-- Preserve the current tile associations before any further runs replace them.
UPDATE media m SET source_key=o.snapshot->>'grid',view_side=v.side
 FROM orders o CROSS JOIN LATERAL jsonb_each_text(CASE WHEN jsonb_typeof(o.snapshot->'views')='object' THEN o.snapshot->'views' ELSE '{}' END) v(side,k)
 WHERE m.oid=o.id AND m.kind='model_view' AND m.source_key IS NULL AND m.key=v.k AND o.snapshot->>'grid' IS NOT NULL;
UPDATE jobs j SET payload=j.payload||jsonb_build_object('build',jsonb_build_object(
 'grid',o.snapshot->>'grid','directions',o.snapshot->'directions','requirements',o.snapshot->'requirements','revision',o.work_rev))
 FROM orders o WHERE o.id=j.oid AND j.kind IN ('model_grid','model') AND NOT (j.payload ? 'build')
 AND o.snapshot->>'preview'=j.payload->>'Preview';
CREATE TABLE IF NOT EXISTS reservations(email text primary key, created timestamptz default now());
ALTER TABLE reservations ADD COLUMN IF NOT EXISTS products integer[] NOT NULL DEFAULT '{1}';
CREATE UNIQUE INDEX IF NOT EXISTS single_x2d_bed ON orders ((true)) WHERE stage IN ('printing','clear_bed');
ALTER TABLE orders ADD COLUMN IF NOT EXISTS wx_buyer text;
CREATE INDEX IF NOT EXISTS wx_orders ON orders(wx_buyer,created DESC) WHERE wx_buyer IS NOT NULL;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS provider text;
UPDATE orders SET provider=CASE WHEN region='cn' THEN 'wechat' ELSE 'stripe' END WHERE provider IS NULL;
ALTER TABLE orders ADD COLUMN IF NOT EXISTS checkout_id text;
CREATE UNIQUE INDEX IF NOT EXISTS checkout_binding ON orders(checkout_id);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS checkout_until timestamptz;
ALTER TABLE media ADD COLUMN IF NOT EXISTS backend text NOT NULL DEFAULT 'disk';
CREATE TABLE IF NOT EXISTS model_settings(
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), directions text[] NOT NULL DEFAULT '{back,left,right,top,bottom}');
INSERT INTO model_settings DEFAULT VALUES ON CONFLICT DO NOTHING;
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS presets jsonb NOT NULL DEFAULT '{}';
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS engine text NOT NULL DEFAULT 'sd3d-3.0';
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS models3d jsonb NOT NULL DEFAULT '{}';
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS ai_plan jsonb;
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS provider text NOT NULL DEFAULT 'iapi' CHECK(provider IN ('iapi','aiid'));
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS aiid_text text NOT NULL DEFAULT 'gpt-5.6-terra';
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS aiid_image text NOT NULL DEFAULT 'nano-banana-3';
ALTER TABLE model_settings ADD COLUMN IF NOT EXISTS aiid_video text NOT NULL DEFAULT 'omni-flash-1.2';
CREATE TABLE IF NOT EXISTS ai_settings(
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), text_model text NOT NULL,
 image_model text NOT NULL, video_model text NOT NULL, secret bytea);
ALTER TABLE jobs ADD COLUMN IF NOT EXISTS failure text NOT NULL DEFAULT '';
ALTER TABLE spaces ADD COLUMN IF NOT EXISTS view_hash text NOT NULL DEFAULT '';
ALTER TABLE spaces ADD COLUMN IF NOT EXISTS view_version text NOT NULL DEFAULT '';
ALTER TABLE spaces ADD COLUMN IF NOT EXISTS attempts integer NOT NULL DEFAULT 0;
ALTER TABLE spaces ADD COLUMN IF NOT EXISTS attempt_until timestamptz;
ALTER TABLE spaces ADD COLUMN IF NOT EXISTS deleted_at timestamptz;
CREATE TABLE IF NOT EXISTS media_deletions(
 key text PRIMARY KEY, backend text NOT NULL, retry_at timestamptz NOT NULL DEFAULT now());
ALTER TABLE ai_settings ADD COLUMN IF NOT EXISTS base_url text NOT NULL DEFAULT 'https://iapi.si/v1';
ALTER TABLE spaces ADD COLUMN IF NOT EXISTS downloads bigint NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS space_media ON media(oid,kind,created DESC);
ALTER TABLE media ADD COLUMN IF NOT EXISTS bucket text NOT NULL DEFAULT '';
ALTER TABLE media ADD COLUMN IF NOT EXISTS object_key text NOT NULL DEFAULT '';
ALTER TABLE media ADD COLUMN IF NOT EXISTS evicted boolean NOT NULL DEFAULT false;
ALTER TABLE media ADD COLUMN IF NOT EXISTS retry_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE media ADD COLUMN IF NOT EXISTS upload_attempt integer NOT NULL DEFAULT 0;
ALTER TABLE media_deletions ADD COLUMN IF NOT EXISTS bucket text NOT NULL DEFAULT '';
ALTER TABLE media_deletions ADD COLUMN IF NOT EXISTS object_key text NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS ai_calls(
 id bigserial PRIMARY KEY, job_id bigint REFERENCES jobs(id) ON DELETE CASCADE,
 started timestamptz NOT NULL, operation text NOT NULL, model text NOT NULL,
 host text NOT NULL, method text NOT NULL, endpoint text NOT NULL, options text NOT NULL,
 http_status integer NOT NULL, elapsed_ms bigint NOT NULL, request_id text NOT NULL,
 error_code text NOT NULL, failure text NOT NULL);
CREATE INDEX IF NOT EXISTS ai_calls_recent ON ai_calls(started DESC,id DESC);
CREATE INDEX IF NOT EXISTS ai_calls_job ON ai_calls(job_id);

-- Older workers saved media before completing the job, but only recorded
-- result_key for white comparisons. Resolve a legacy match only if unique
-- in both directions. Never infer a pairing from list positions.
CREATE INDEX IF NOT EXISTS preview_results ON jobs(oid,result_key) WHERE kind='preview' AND state='done';
WITH candidates AS (
 SELECT j.id, m.key, count(*) OVER (PARTITION BY j.id) AS media_count,
        count(*) OVER (PARTITION BY m.key) AS job_count
 FROM jobs j JOIN media m ON m.oid=j.oid AND m.kind='preview'
      AND m.created BETWEEN j.created AND j.updated
 WHERE j.kind='preview' AND j.state='done' AND j.result_key IS NULL
   AND NOT EXISTS (SELECT FROM jobs used WHERE used.result_key=m.key AND used.oid=m.oid AND used.kind='preview' AND used.state='done')
)
UPDATE jobs j SET result_key=c.key FROM candidates c
 WHERE j.id=c.id AND c.media_count=1 AND c.job_count=1 AND j.result_key IS NULL;

-- The order is authoritative for the current design, including legacy orders.
CREATE OR REPLACE VIEW preview_versions AS
 SELECT o.id AS oid, m.key, m.created, o.photo, o.style, o.engraving
 FROM orders o JOIN media m ON m.oid=o.id AND m.key=o.preview AND m.kind='preview'
 UNION ALL
 SELECT j.oid, m.key, m.created, j.payload->'Photos'->>0, j.payload->>'Style', coalesce(j.payload->>'Engraving','')
 FROM jobs j JOIN media m ON m.key=j.result_key AND m.oid=j.oid AND m.kind='preview'
 JOIN orders o ON o.id=j.oid AND m.key<>o.preview
 WHERE j.kind='preview' AND j.state='done' AND j.payload->'Photos'->>0 IS NOT NULL;

-- Only the latest failed attempt for the same order, step and design may be
-- restarted. The materials dialog and the locked POST use the same rules.
CREATE OR REPLACE VIEW manual_job_retries AS
 SELECT j.id,j.oid,j.kind,
   (j.external_id<>'' AND j.payload->>'terminal' IS DISTINCT FROM 'true'
     AND j.failure NOT LIKE '%上游任务失败%' AND j.failure NOT LIKE '正面检查未通过%'
     AND j.failure NOT LIKE '白模未保持%' AND j.failure NOT LIKE '白模缺少%') AS resume
 FROM jobs j JOIN orders o ON o.id=j.oid
 WHERE j.state='failed' AND o.stage NOT IN ('pending','expired','refund_review','refunded')
 AND NOT EXISTS (SELECT FROM jobs newer WHERE newer.oid=j.oid AND newer.id>j.id
    AND (newer.kind=j.kind OR (j.kind IN ('model_grid','model') AND newer.kind IN ('model_grid','model')))
    AND (j.kind<>'mono' OR newer.payload->>'Preview'=j.payload->>'Preview'))
 AND CASE j.kind
   WHEN 'preview' THEN o.stage IN ('paid','preview') AND o.draws<3
     AND NOT (coalesce(o.payment_id LIKE 'manual:%',false) AND o.shipping IS NULL)
   WHEN 'mono' THEN o.stage NOT IN ('drawing','paused')
     AND (o.preview=j.payload->>'Preview' OR o.stage='preview')
     AND EXISTS(SELECT FROM preview_versions v WHERE v.oid=o.id AND v.key=j.payload->>'Preview')
   WHEN 'video' THEN EXISTS(SELECT FROM spaces s WHERE s.id=o.id AND s.deleted_at IS NULL)
   ELSE j.kind IN ('model_grid','model') AND o.preview=j.payload->>'Preview' AND o.preview<>''
     AND (j.payload->'build'->>'revision' IS NULL OR j.payload->'build'->>'revision'=o.work_rev::text)
     AND (o.stage='model_failed' OR (o.stage IN ('review','refining','slicing','refine_review','slice_review','queued','quality','packing')
        AND o.stage=j.payload->'build'->>'prior'))
 END;

CREATE TABLE IF NOT EXISTS node_events(
 seq bigserial PRIMARY KEY, event_id text NOT NULL UNIQUE, task bigint REFERENCES node_tasks(id) ON DELETE CASCADE,
 logged_at timestamptz NOT NULL, received_at timestamptz NOT NULL DEFAULT now(),
 kind text NOT NULL, title text NOT NULL, failed boolean NOT NULL, status int NOT NULL, elapsed int NOT NULL,
 request text NOT NULL,result text NOT NULL
);
CREATE INDEX IF NOT EXISTS node_events_task ON node_events(task,seq DESC);
CREATE INDEX IF NOT EXISTS node_events_received ON node_events(received_at);

CREATE TABLE IF NOT EXISTS refine_policy(
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton), rounds int NOT NULL DEFAULT 10 CHECK(rounds BETWEEN 1 AND 30),
 tokens int NOT NULL DEFAULT 0 CHECK(tokens BETWEEN 0 AND 100000000));
INSERT INTO refine_policy DEFAULT VALUES ON CONFLICT DO NOTHING;
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS round_limit integer NOT NULL DEFAULT 10;
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS token_limit integer NOT NULL DEFAULT 0;
ALTER TABLE node_tasks ADD COLUMN IF NOT EXISTS selected_round integer;
CREATE TABLE IF NOT EXISTS refine_samples(
 task bigint NOT NULL REFERENCES node_tasks ON DELETE CASCADE, round_no int NOT NULL, decision text NOT NULL,
 vertices int NOT NULL, strokes jsonb NOT NULL, PRIMARY KEY(task,round_no));

-- Durable per-submission ledger, independent of 30-day diagnostics and space deletions.
CREATE TABLE IF NOT EXISTS order_usage(
 source text PRIMARY KEY, oid text NOT NULL REFERENCES orders ON DELETE CASCADE,
 step text NOT NULL, kind text NOT NULL, job bigint NOT NULL, started timestamptz NOT NULL,
 host text NOT NULL, request_id text NOT NULL DEFAULT '', remote_hash text NOT NULL DEFAULT '',
 tokens bigint, output_count int NOT NULL DEFAULT 0, seconds int NOT NULL DEFAULT 0,
 credits int NOT NULL DEFAULT 0, round_no int NOT NULL DEFAULT 0,
 currency text NOT NULL DEFAULT '', amount numeric(24,10), basis text NOT NULL DEFAULT '',
 failed boolean NOT NULL DEFAULT false, reconciled_at timestamptz);
CREATE INDEX IF NOT EXISTS order_usage_history ON order_usage(oid,started);
CREATE INDEX IF NOT EXISTS order_usage_request ON order_usage(host,request_id);
CREATE INDEX IF NOT EXISTS order_usage_remote ON order_usage(host,remote_hash);
CREATE INDEX IF NOT EXISTS order_usage_sync ON order_usage(host,started);

ALTER TABLE order_usage ADD COLUMN IF NOT EXISTS engine text NOT NULL DEFAULT '';
ALTER TABLE order_usage ADD COLUMN IF NOT EXISTS token_split jsonb;
ALTER TABLE order_usage ADD COLUMN IF NOT EXISTS pc_bill jsonb;
CREATE UNIQUE INDEX IF NOT EXISTS pc_receipt ON order_usage(request_id) WHERE host='pc' AND basis='ledger';
CREATE TABLE IF NOT EXISTS usage_prices(model text PRIMARY KEY,currency text NOT NULL,rates jsonb NOT NULL);
