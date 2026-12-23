package main

import (
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

var gridOrder = []string{"front", "back", "left", "right", "top", "bottom"}

func validDirections(directions []string) bool {
	seen := map[string]bool{}
	for _, d := range directions {
		if !slices.Contains(sideViews, d) || seen[d] {
			return false
		}
		seen[d] = true
	}
	return true
}

var modelChoices = []string{model3D, "tripo-p2", "tripo-v3.1", "hyper-rodin-2.5"}
var defaultRequirements = printRequirements{Quality: "detailed", TextureQuality: "detailed", Smoothness: "smooth", Texture: false}

type modelDefaults struct {
	Engine     string
	Directions []string
	Profiles   map[string]printRequirements
}

func (cfg modelDefaults) selected() printRequirements {
	if p, ok := cfg.Profiles[cfg.Engine]; ok {
		return p
	}
	return defaultRequirements
}

const modelDefaultsSQL = "SELECT engine,directions,models3d FROM model_settings WHERE singleton"

func adminModel(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var cfg modelDefaults
	w.Header().Set("Cache-Control", "private, no-store")
	key := env("AIID_KEY")
	if r.Method == "POST" {
		var in struct {
			Model        string
			Directions   []string
			Requirements *printRequirements
		}
		if !input(w, r, &in) {
			return
		}
		if in.Model == "" {
			in.Model = model3D
		}
		cfg.Engine, cfg.Directions = in.Model, in.Directions
		if !slices.Contains(modelChoices, cfg.Engine) || cfg.Engine != model3D && len(cfg.Directions) > 0 {
			fail(w, 400, "仅 sd3d-3.0 支持多视图")
			return
		}
		if in.Requirements != nil && !in.Requirements.valid() {
			fail(w, 400, "无效的模型参数")
			return
		}
		if cfg.Directions == nil || !validDirections(cfg.Directions) {
			fail(w, 400, "请选择有效且不重复的视角")
			return
		}
		if len(cfg.Directions) > 0 && !spaceStorageReady() {
			fail(w, 409, "多视图需要先配置 S3 Center")
			return
		}
		if key == "" {
			fail(w, 409, "请先配置 AIID_KEY")
			return
		}
		c := modelConfig{base: aiidOrigin + "/v1", key: key}
		var list struct{ Data []struct{ ID string } }
		if err := c.json("建模权限", "/models", nil, &list); err != nil {
			fail(w, 502, err.Error())
			return
		}
		found := false
		for _, m := range list.Data {
			if m.ID == cfg.Engine {
				found = true
				break
			}
		}
		if !found {
			fail(w, 409, "当前密钥未开通 "+cfg.Engine)
			return
		}
		if _, err := db.Exec(ctx, `UPDATE model_settings SET engine=$1,directions=$2,
 models3d=CASE WHEN $3::jsonb IS NULL THEN models3d ELSE jsonb_set(models3d,ARRAY[$1::text],$3::jsonb) END WHERE singleton`, cfg.Engine, cfg.Directions, in.Requirements); err != nil {
			fail(w, 503, "保存失败")
			return
		}
	}
	if db.QueryRow(ctx, modelDefaultsSQL).Scan(&cfg.Engine, &cfg.Directions, &cfg.Profiles) != nil {
		fail(w, 503, "读取失败")
		return
	}
	for _, engine := range modelChoices {
		if _, ok := cfg.Profiles[engine]; !ok {
			cfg.Profiles[engine] = defaultRequirements
		}
	}
	send(w, M{"directions": cfg.Directions, "requirements": cfg.selected(), "model": cfg.Engine, "profiles": cfg.Profiles, "base": aiidOrigin, "configured": key != ""})
}

// The approved version and selected directions stay fixed across retries.
func queueModelStep(tx pgx.Tx, id, preview string, people int) error {
	var snapshot struct {
		Directions []string
		Model      string
		Views      map[string]string
	}
	err := tx.QueryRow(ctx, `SELECT coalesce(snapshot,'{}') FROM orders WHERE id=$1 AND preview=$2 FOR UPDATE`, id, preview).Scan(&snapshot)
	if err != nil {
		return err
	}
	if !validDirections(snapshot.Directions) {
		return errors.New("无效的建模视角")
	}
	if snapshot.Model == "" {
		snapshot.Model = model3D
	}
	if !slices.Contains(modelChoices, snapshot.Model) || snapshot.Model != model3D && len(snapshot.Directions) > 0 {
		return errors.New("无效的建模配置")
	}
	b := actionInput{Preview: preview, People: people, CameraConfirmed: true, Engine: snapshot.Model}
	kind := "model"
	if len(snapshot.Directions) > 0 {
		if len(snapshot.Views) == 0 {
			kind = "model_grid"
		} else {
			b.Views = make(map[string]string)
			for _, side := range snapshot.Directions {
				if key := snapshot.Views[side]; key != "" {
					b.Views[side] = key
				}
			}
			if !validViews(b.Views) {
				return errors.New("无效的视图文件")
			}
		}
	}
	if kind == "model_grid" {
		// A previously submitted Responses task belongs to its original account.
		if err := tx.QueryRow(ctx, `SELECT coalesce((
          SELECT CASE WHEN state='failed' AND external_id<>'' AND payload->>'terminal' IS DISTINCT FROM 'true'
            THEN coalesce(payload->>'ai_provider','iapi') END FROM jobs
          WHERE oid=$1 AND kind='model_grid' AND payload->>'Preview'=$2 AND payload->>'engine'=$3
          ORDER BY id DESC LIMIT 1),provider) FROM model_settings WHERE singleton`, id, preview, b.Engine).Scan(&b.AIProvider); err != nil {
			return err
		}
	}
	// Poll a known task after transport or download failure. Only a confirmed
	// terminal failure permits replacing a known ID on explicit admin retry.
	_, err = tx.Exec(ctx, `INSERT INTO jobs(oid,kind,payload,external_id,model_ready,ai_plan)
   SELECT $1,$2,$3,coalesce(prev.external_id,''),coalesce(prev.model_ready,false),prev.ai_plan
   FROM (VALUES (1)) seed(n) LEFT JOIN (
      SELECT state,external_id,model_ready,ai_plan,payload FROM jobs WHERE oid=$1 AND kind=$2 AND payload->>'engine'=$4
      AND payload->>'Preview'=$5 ORDER BY id DESC LIMIT 1
   ) prev ON prev.state='failed' AND prev.external_id<>'' AND prev.payload->>'terminal' IS DISTINCT FROM 'true'`,
		id, kind, b, b.Engine, preview)
	return err
}

// Pin the exact unlettered, full-resolution white image for this version.
// The grid's first tile is for inspection only.
func (j *job) whiteFront() (string, error) {
	var key string
	err := db.QueryRow(ctx, `UPDATE orders o SET snapshot=coalesce(snapshot,'{}')||jsonb_build_object('white',m.key,'model',$3::text)
 FROM jobs j JOIN media m ON m.key=j.result_key AND m.oid=j.oid AND m.kind='mono'
 WHERE o.id=$1 AND o.preview=$2 AND o.stage='modeling' AND j.oid=o.id AND j.kind='mono'
 AND j.payload->>'Preview'=o.preview AND j.state='done'
 AND (o.snapshot->>'white' IS NULL OR o.snapshot->>'white'=m.key)
 RETURNING m.key`, j.Oid, j.Input.Preview, j.Input.Engine).Scan(&key)
	if err != nil || !safeFile.MatchString(key) || !strings.HasSuffix(key, ".jpg") || restore(key) != nil {
		return "", errors.New("所选版本的 AI 白模不可用，请先完成该版白模，再重试建模")
	}
	return key, nil
}

func (c modelConfig) generateGrid(j *job, background bool) (string, error) {
	if !spaceStorageReady() {
		return "", errors.New("请先配置 S3 Center")
	}
	front, err := j.whiteFront()
	if err != nil {
		return "", err
	}
	reference, err := referenceImage([]string{front})
	if err != nil {
		return "", err
	}
	return c.requestImage(j, background, reference, c.step("model_grid", j.Input).instruction(), "白模六宫格 · 2列×3行 · 2:3")
}

func splitGrid(key string) (map[string]string, error) {
	f, err := os.Open(path(key))
	if err != nil {
		return nil, errors.New("六宫格不可用")
	}
	defer f.Close()
	pic, err := jpeg.Decode(f)
	if err != nil {
		return nil, errors.New("无法解码六宫格")
	}
	w, h := pic.Bounds().Dx(), pic.Bounds().Dy()
	// Permit encoder rounding while requiring six approximately square cells.
	if w < 512 || h < 768 || w*3 < h*2*95/100 || w*3 > h*2*105/100 {
		return nil, errors.New("六宫格比例异常，需为 2 列 × 3 行")
	}
	tiles := map[string]string{}
	done := false
	defer func() {
		if !done {
			for _, k := range tiles {
				_ = os.Remove(path(k))
			}
		}
	}()
	for i, side := range gridOrder {
		col, row := i%2, i/2
		rect := image.Rect(col*w/2, row*h/3, (col+1)*w/2, (row+1)*h/3)
		tile := pic.(interface {
			SubImage(image.Rectangle) image.Image
		}).SubImage(rect)
		// Reject empty cells before submitting a paid model request.
		var light, dark int
		for y := rect.Min.Y; y < rect.Max.Y; y += 4 {
			for x := rect.Min.X; x < rect.Max.X; x += 4 {
				r, g, b, _ := tile.At(x, y).RGBA()
				if min(r, g, b) > 140*257 {
					light++
				}
				if max(r, g, b) < 110*257 {
					dark++
				}
			}
		}
		if min(light, dark) < rect.Dx()*rect.Dy()/1600 {
			return nil, errors.New("六宫格缺少清晰的白模或深色背景 · " + side)
		}
		k := token(20) + ".jpg"
		out, e := os.OpenFile(path(k), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return nil, errors.New("无法保存六宫格切图")
		}
		tiles[side] = k
		e = jpeg.Encode(out, tile, &jpeg.Options{Quality: 95})
		if closeErr := out.Close(); e != nil || closeErr != nil {
			return nil, errors.New("六宫格切图写入失败")
		}
	}
	done = true
	return tiles, nil
}

// Register all six outputs atomically in the existing durable S3 upload queue.
func (j *job) saveGrid(tx pgx.Tx, key string) error {
	if len(j.tiles) != 6 {
		return errors.New("六宫格切图不完整")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO media(key,oid,kind) VALUES($1,$2,'model_grid')`, key, j.Oid); err != nil {
		return err
	}
	for side, tile := range j.tiles {
		name := "ai-print3d/models/" + hash(j.Oid)[:32] + "/" + side + "-" + tile
		if _, err := tx.Exec(ctx, `INSERT INTO media(key,oid,kind,backend,bucket,object_key) VALUES($1,$2,'model_view','pending_s3',$3,$4)`, tile, j.Oid, env("S3_CENTER_BUCKET"), name); err != nil {
			return err
		}
	}
	tag, err := tx.Exec(ctx, `UPDATE orders SET snapshot=snapshot||jsonb_build_object('views',$2::jsonb,'grid',$3::text),updated=now()
 WHERE id=$1 AND preview=$4 AND stage='modeling'`, j.Oid, j.tiles, key, j.Input.Preview)
	if err != nil || tag.RowsAffected() != 1 {
		return errors.New("无法锁定六宫格")
	}
	return queueModelStep(tx, j.Oid, j.Input.Preview, j.Input.People)
}
