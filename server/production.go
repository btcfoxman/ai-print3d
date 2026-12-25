package main

import (
	"errors"
	"net/http"
	"slices"

	"github.com/jackc/pgx/v5"
)

// A worker sees immutable inputs even when an administrator changes defaults.
// Prior is set only on a deliberate replacement of a completed production step.
type buildTicket struct {
	Revision     int64              `json:"revision"`
	Prior        string             `json:"prior,omitempty"`
	Directions   []string           `json:"directions"`
	Requirements *printRequirements `json:"requirements,omitempty"`
	Grid         string             `json:"grid,omitempty"`
}
type workSnapshot struct {
	Model, White, Grid, Refined, Slice string
	Directions                         []string
	Requirements                       *printRequirements
	Views                              map[string]string
}

var workStages = []string{"model_failed", "review", "refining", "refine_review", "slicing", "slice_review", "queued", "quality", "packing"}
var errWorkChanged = errors.New("生产进度或版本已变化，请刷新物料重新核对")

// Remove only the live pointers. Historical jobs, materials and events remain
// available for audit. Never detach the customer's memory space or rotate its QR.
func invalidateFrom(tx pgx.Tx, id, step string) error {
	if _, err := tx.Exec(ctx, "DELETE FROM print_jobs WHERE oid=$1", id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE qr_stock SET phase='ready',updated=now() WHERE oid=$1 AND phase='used' AND batch>=0", id); err != nil {
		return err
	}
	actions := []string{"print", "finish", "clear", "reprint", "bind-qr", "dispatch-print", "claim-print", "return-print", "reject-slice"}
	keys := []string{}
	if step != "print" {
		actions = append(actions, "slice", "approve-slice")
		keys = append(keys, "slice")
	}
	if step == "refine" || step == "model" || step == "model_grid" {
		actions = append(actions, "refine", "approve-refine")
		keys = append(keys, "refined")
	}
	if step == "model" || step == "model_grid" {
		actions = append(actions, "approve", "upload_model")
	}
	if _, err := tx.Exec(ctx, `UPDATE events SET obsolete=true WHERE oid=$1 AND action=ANY($2::text[]) AND NOT obsolete`, id, actions); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE orders SET snapshot=snapshot-$2::text[],cost_cents=0 WHERE id=$1`, id, keys)
	return err
}

func redoStep(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var body struct{ Revision *int64 }
	if !input(w, r, &body) {
		return
	}
	id, step := r.PathValue("id"), r.PathValue("step")
	if body.Revision == nil || (step != "model_grid" && step != "model") {
		fail(w, 400, "请选择生产步骤及版本")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		fail(w, 503, "暂时无法创建任务")
		return
	}
	defer tx.Rollback(ctx)
	var stage, preview string
	var rev int64
	var people int
	var snap workSnapshot
	err = tx.QueryRow(ctx, `SELECT stage,preview,work_rev,people,coalesce(snapshot,'{}') FROM orders WHERE id=$1 AND preview<>'' AND snapshot->>'preview'=preview FOR UPDATE`, id).Scan(&stage, &preview, &rev, &people, &snap)
	if err != nil || *body.Revision != rev || !slices.Contains(workStages, stage) || alreadyWorking(tx, id) || printClaimed(tx, id) {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	var ready bool
	if tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM media m JOIN jobs j ON m.key=j.result_key AND m.oid=j.oid
 WHERE m.oid=$1 AND m.kind='mono' AND ($2='' OR m.key=$2) AND j.kind='mono' AND j.state='done' AND j.payload->>'Preview'=$3)
 AND NOT EXISTS(SELECT FROM jobs WHERE oid=$1 AND kind IN ('model','model_grid') AND state IN ('running','queued'))`, id, snap.White, preview).Scan(&ready) != nil || !ready {
		fail(w, 409, "确认版白模不可用或已有建模任务执行中")
		return
	}
	var cfg modelDefaults
	if tx.QueryRow(ctx, modelDefaultsSQL).Scan(&cfg.Engine, &cfg.Directions, &cfg.Profiles) != nil {
		fail(w, 503, "无法读取建模预设")
		return
	}
	if step == "model_grid" {
		if len(cfg.Directions) == 0 || cfg.Engine != model3D || !spaceStorageReady() {
			fail(w, 409, "请先在 AI 设置中启用多视图并配置 S3")
			return
		}
		snap.Views = nil
		snap.Grid = ""
	} else if len(cfg.Directions) > 0 && len(snap.Views) == 0 {
		fail(w, 409, "当前预设需要补充视角，请先重做多视图")
		return
	}
	opts := cfg.selected()
	snap.Model, snap.Directions, snap.Requirements = cfg.Engine, cfg.Directions, &opts
	jid, err := enqueueBuild(tx, id, preview, people, snap, rev+1, stage)
	if err != nil {
		fail(w, 409, "无法重做，请核对所需视角和当前任务")
		return
	}
	if _, err = tx.Exec(ctx, `UPDATE orders SET stage='modeling',work_rev=work_rev+1,updated=now() WHERE id=$1`, id); err != nil || event(tx, id, "redo_"+step) != nil || tx.Commit(ctx) != nil {
		fail(w, 409, errWorkChanged.Error())
		return
	}
	signal(id)
	send(w, M{"id": jid})
}

func enqueueBuild(tx pgx.Tx, id, preview string, people int, snap workSnapshot, revision int64, prior string) (int64, error) {
	if snap.Model == "" {
		snap.Model = model3D
	}
	if !validDirections(snap.Directions) || !slices.Contains(modelChoices, snap.Model) || snap.Model != model3D && len(snap.Directions) > 0 {
		return 0, errors.New("无效的建模配置")
	}
	b := actionInput{Preview: preview, People: people, CameraConfirmed: true, Engine: snap.Model, Build: &buildTicket{Revision: revision, Prior: prior, Directions: snap.Directions, Requirements: snap.Requirements, Grid: snap.Grid}}
	kind := "model"
	if len(snap.Directions) > 0 {
		if len(snap.Views) == 0 {
			kind = "model_grid"
			if err := tx.QueryRow(ctx, "SELECT provider FROM model_settings WHERE singleton").Scan(&b.AIProvider); err != nil {
				return 0, err
			}
		} else {
			b.Views = map[string]string{}
			for _, side := range snap.Directions {
				b.Views[side] = snap.Views[side]
			}
			if !validViews(b.Views) {
				return 0, errors.New("补充视角不全")
			}
		}
	}
	var jobID int64
	err := tx.QueryRow(ctx, `INSERT INTO jobs(oid,kind,payload) VALUES($1,$2,$3) RETURNING id`, id, kind, b).Scan(&jobID)
	return jobID, err
}

// Publish only a complete output for the work revision currently under lock.
func (j *job) publishBuild(tx pgx.Tx, key string, success bool) error {
	var revision int64
	if err := tx.QueryRow(ctx, `SELECT work_rev FROM orders WHERE id=$1 AND stage='modeling' AND preview=$2 FOR UPDATE`, j.Oid, j.Input.Preview).Scan(&revision); err != nil {
		return err
	}
	b := j.Input.Build
	if b != nil && revision != b.Revision {
		return errWorkChanged
	}
	if !success {
		stage := "model_failed"
		if b != nil && slices.Contains(workStages, b.Prior) {
			stage = b.Prior
		}
		_, err := tx.Exec(ctx, `UPDATE orders SET stage=$2,updated=now() WHERE id=$1`, j.Oid, stage)
		return err
	}
	if key == "" {
		return errWorkChanged
	}
	if err := invalidateFrom(tx, j.Oid, j.Kind); err != nil {
		return err
	}
	if b != nil {
		if _, err := tx.Exec(ctx, `UPDATE orders SET snapshot=snapshot||jsonb_build_object('model',$2::text,'directions',$3::text[],'requirements',$4::jsonb) WHERE id=$1`, j.Oid, j.Input.Engine, b.Directions, b.Requirements); err != nil {
			return err
		}
	}
	if j.Kind == "model_grid" {
		return j.saveGrid(tx, key)
	}
	_, err := tx.Exec(ctx, `UPDATE orders SET model=$2,stage='review',work_rev=work_rev+1,updated=now() WHERE id=$1`, j.Oid, key)
	return err
}
