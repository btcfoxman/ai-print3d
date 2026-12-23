package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func fixtureGLB() []byte {
	meta := []byte(`{"asset":{"version":"2.0"},"meshes":[{}],"buffers":[{"byteLength":4}]}`)
	for len(meta)%4 != 0 {
		meta = append(meta, ' ')
	}
	var b bytes.Buffer
	b.WriteString("glTF")
	for _, v := range []int{2, len(meta) + 32, len(meta)} {
		_ = binary.Write(&b, binary.LittleEndian, uint32(v))
	}
	b.WriteString("JSON")
	b.Write(meta)
	b.WriteString("\x04\x00\x00\x00BIN\x00abcd")
	return b.Bytes()
}

func TestModelDownloadRecovery(t *testing.T) {
	original := assetClient
	defer func() { assetClient = original }()
	blob := fixtureGLB()
	for _, mode := range []string{"resume", "weak etag", "ignore range", "different etag", "wrong offset", "short body", "request limit"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("MEDIA_DIR", dir)
			attempts := 0
			assetClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
				attempts++
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Fatal("unexpected asset request")
				}
				w := httptest.NewRecorder()
				w.Header().Set("ETag", `"v1"`)
				offset := 24 * (attempts - 1)
				if attempts == 1 {
					if mode == "weak etag" {
						w.Header().Set("ETag", `W/"v1"`)
					}
					if mode != "short body" {
						w.Header().Set("Content-Length", fmt.Sprint(len(blob)))
					}
					w.Write(blob[:24])
				} else {
					if attempts > 3 || r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", offset) || r.Header.Get("If-Range") != `"v1"` {
						t.Fatal("invalid continuation", attempts)
					}
					if mode == "ignore range" {
						w.Write(blob)
						return w.Result(), nil
					}
					if mode == "different etag" {
						w.Header().Set("ETag", `"v2"`)
					}
					from := offset
					if mode == "wrong offset" {
						from--
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, len(blob)-1, len(blob)))
					w.Header().Set("Content-Length", fmt.Sprint(len(blob)-offset))
					w.WriteHeader(http.StatusPartialContent)
					if mode == "request limit" {
						w.Write(blob[offset : offset+24])
					} else {
						w.Write(blob[offset:])
					}
				}
				return w.Result(), nil
			})}
			key, err := downloadGLB(0, "https://files.example/result?sig=private", model3D)
			if mode == "resume" {
				got, readErr := os.ReadFile(path(key))
				if err != nil || readErr != nil || attempts != 2 || !bytes.Equal(got, blob) {
					t.Fatal("incomplete resumed file", attempts, err, readErr)
				}
				return
			}
			want := 2
			if mode == "weak etag" || mode == "short body" {
				want = 1
			} else if mode == "request limit" {
				want = 3
			}
			files, readErr := os.ReadDir(dir)
			if err == nil || strings.Contains(err.Error(), "private") || key != "" || readErr != nil || len(files) != 0 || attempts != want {
				t.Fatal("unsafe download or leaked fragment", attempts, err, readErr)
			}
			j := job{External: "task_abc"}
			j.recordFailure(err)
			if !j.retryable || j.terminal {
				t.Fatal("must resume the same task")
			}
		})
	}
}

func TestWhiteModelViews(t *testing.T) {
	for _, directions := range [][]string{{}, {"back", "right"}, sideViews} {
		t.Run("views-"+strings.Join(directions, "-"), func(t *testing.T) {
			checkoutDatabase(t)
			t.Setenv("PUBLIC_ORIGIN", "https://shop.example.org")
			t.Setenv("MEDIA_DIR", t.TempDir())
			t.Setenv("IAPI_BASE_URL", "https://api.iapi.si/v1")
			t.Setenv("COS_URL", "")
			t.Setenv("S3_CENTER_API", "https://center.example")
			t.Setenv("S3_CENTER_TOKEN", "storage-key")
			t.Setenv("S3_CENTER_BUCKET", "assets")
			original, assets, storage := aiClient, assetClient, slow
			defer func() { aiClient, assetClient, slow = original, assets, storage }()
			cookie, owner := loginFixture(t)
			id, preview, white := token(14), token(20)+".jpg", token(20)+".jpg"
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO orders(id,owner_hash,stage,region,currency,price,preview) VALUES($1,$2,'preview','cn','cny',8900,$3)", id, owner, preview)
			exec("INSERT INTO media(oid,key,kind) VALUES($1,$2,'mono')", id, white)
			exec("INSERT INTO jobs(oid,kind,state,payload) VALUES($1,'mono','running',$2)", id, actionInput{Preview: preview})
			var ref, grid bytes.Buffer
			if jpeg.Encode(&ref, image.NewGray(image.Rect(0, 0, 512, 512)), nil) != nil || os.WriteFile(path(white), ref.Bytes(), 0600) != nil {
				t.Fatal("white fixture")
			}
			sheet := image.NewGray(image.Rect(0, 0, 602, 903))
			for i := range gridOrder {
				x, y := i%2*301, i/2*301
				draw.Draw(sheet, image.Rect(x+50, y+50, x+251, y+251), image.NewUniform(color.Gray{Y: uint8(160 + i*16)}), image.Point{}, draw.Src)
			}
			if jpeg.Encode(&grid, sheet, nil) != nil {
				t.Fatal("sheet fixture")
			}
			h := routes()
			post := func(uri string, body M, asAdmin bool, want int) {
				t.Helper()
				data, _ := json.Marshal(body)
				r := httptest.NewRequest("POST", uri, bytes.NewReader(data))
				if asAdmin {
					r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
				} else {
					r.AddCookie(cookie)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != want {
					t.Fatalf("%s status=%d %s", uri, w.Code, w.Body.String())
				}
			}
			checkProgress := func(phase, text string) {
				t.Helper()
				r := httptest.NewRequest("GET", "/orders/"+id, nil)
				r.AddCookie(cookie)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				var body struct {
					ModelTransfer string
					Progress      orderProgress
				}
				if json.Unmarshal(w.Body.Bytes(), &body) != nil || w.Code != 200 || body.ModelTransfer != phase || !strings.Contains(body.Progress.Title, text) {
					t.Fatalf("unexpected model status %d %+v", w.Code, body)
				}
			}
			blobs := map[string][]byte{}
			var current string
			slow = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if r.URL.Host == "center.example" {
					if r.Header.Get("Authorization") != "Bearer storage-key" {
						t.Fatal("S3 auth")
					}
					b := M{}
					if r.ContentLength != 0 {
						b = decodePay(r.Body)
					}
					switch r.URL.Path {
					case "/v1/uploads":
						current = field(b, "key")
						if !strings.HasPrefix(current, "ai-print3d/models/") || r.Header.Get("Idempotency-Key") == "" {
							t.Fatal("S3 key")
						}
						send(w, M{"id": "session", "declared_bytes": b["size"], "upload": M{"method": "PUT", "url": "https://store.example/upload", "expires_at": time.Now().Add(time.Hour), "headers": http.Header{"X-Signed": {"yes"}}}})
					case "/v1/uploads/session/complete":
						send(w, M{"status": "committed", "logical_key": "assets/" + current, "declared_bytes": len(blobs[current])})
					case "/v1/objects/presign":
						name := field(b, "key")
						send(w, M{"bucket": "assets", "key": name, "size_bytes": len(blobs[name]), "request": M{"method": "GET", "url": "https://store.example/" + name + "?sig=private", "expires_at": time.Now().Add(time.Hour)}})
					default:
						t.Fatal("unexpected storage route")
					}
				} else {
					if r.URL.Host != "store.example" || r.Method != "PUT" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Signed") != "yes" {
						t.Fatal("S3 upload")
					}
					blobs[current], _ = io.ReadAll(r.Body)
				}
				return w.Result(), nil
			})}
			grids, modelsSubmitted, downloads := 0, 0, 0
			assetClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "" || r.URL.Host != "files.example" {
					t.Fatal("asset auth")
				}
				w := httptest.NewRecorder()
				if r.URL.Path == "/grid" {
					w.Write(grid.Bytes())
				} else {
					downloads++
					checkProgress("running", "正在下载并校验")
					if downloads == 1 {
						w.Write(fixtureGLB()[:24])
					} else {
						w.Write(fixtureGLB())
					}
				}
				return w.Result(), nil
			})}
			aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if r.URL.Host == "api.iapi.si" {
					if r.Header.Get("Authorization") != "Bearer mock" {
						t.Fatal("image credential")
					}
					switch r.URL.Path {
					case "/v1/responses":
						grids++
						raw, _ := io.ReadAll(r.Body)
						if !bytes.Contains(raw, []byte(`"aspect_ratio":"2:3"`)) || !bytes.Contains(raw, []byte("TWO equal columns")) {
							t.Fatal("grid parameters")
						}
						send(w, M{"id": "resp_grid"})
					case "/v1/responses/resp_grid":
						send(w, M{"status": "completed", "output": []M{{"url": "https://files.example/grid"}}})
					default:
						t.Fatal("unexpected image call")
					}
				} else {
					if r.URL.Path == multiviewEndpoint && r.Header.Get("Authorization") == "" {
						body, _ := io.ReadAll(r.Body)
						if string(body) != "{}" {
							t.Fatal("unexpected probe payload")
						}
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusUnauthorized)
						return w.Result(), nil
					}
					if r.URL.Host != "api.aiid.edu.kg" || r.Header.Get("Authorization") != "Bearer mock-3d" {
						t.Fatal("model credential")
					}
					switch r.URL.Path {
					case "/v1/models":
						send(w, M{"data": []M{{"id": "sd3d-3.0"}}})
					case modelEndpoint, multiviewEndpoint:
						modelsSubmitted++
						b := decodePay(r.Body)
						if r.Method != "POST" || len(b) != 6 || b["model"] != model3D || b["geometry_quality"] != "detailed" || b["texture_quality"] != "detailed" || b["texture"] != (len(directions) == 2) || b["smoothness"] != map[bool]string{true: "micro", false: "smooth"}[len(directions) == 2] {
							t.Fatal("model body")
						}
						front, _ := b["input"].(string)
						if len(directions) > 0 {
							views, ok := b["inputs"].([]any)
							if !ok || r.URL.Path != multiviewEndpoint || len(views) != len(directions)+1 {
								t.Fatal("view count or endpoint")
							}
							front = field(views[0].(map[string]any), "front")
							for i, d := range directions {
								if !strings.Contains(field(views[i+1].(map[string]any), d), "/"+d+"-") {
									t.Fatal("wrong side", d)
								}
							}
						}
						if !strings.HasPrefix(front, "https://shop.example.org/api/v1/files/"+white+"?") {
							t.Fatal("must use original white, never grid front")
						}
						f := httptest.NewRecorder()
						h.ServeHTTP(f, httptest.NewRequest("GET", strings.TrimPrefix(front, "https://shop.example.org/api/v1"), nil))
						if f.Code != 200 || !bytes.Equal(f.Body.Bytes(), ref.Bytes()) {
							t.Fatal("original white not accessible")
						}
						send(w, M{"code": 0, "data": M{"task_id": "task_abc"}})
					case "/v3/tasks/task_abc":
						var stored string
						if r.Method != "GET" || db.QueryRow(ctx, "SELECT external_id FROM jobs WHERE kind='model' AND state='running'").Scan(&stored) != nil || stored != "task_abc" {
							t.Fatal("missing checkpoint")
						}
						send(w, M{"code": 0, "data": M{"task_id": "task_abc", "status": "success", "output": M{"model_url": "https://files.example/result?sig=private"}}})
					default:
						t.Fatal("wrong API path")
					}
				}
				return w.Result(), nil
			})}
			post("/admin/model", M{"directions": directions}, false, 403)
			post("/admin/model", M{"directions": []string{"front"}}, true, 400)
			post("/admin/model", M{"model": "tripo-p2", "directions": []string{"left"}}, true, 400)
			post("/admin/model", M{"directions": directions, "requirements": M{"geometry_quality": "bad"}}, true, 400)
			settings := M{"directions": directions}
			if len(directions) == 2 {
				settings["requirements"] = M{"geometry_quality": "detailed", "texture_quality": "detailed", "smoothness": "micro", "texture": true}
			}
			post("/admin/model", settings, true, 200)
			post("/orders/"+id+"/confirm", M{"preview": preview, "cameraConfirmed": true, "views": M{"front": "https://foreign.example"}}, false, 200)
			var j job
			if !errors.Is(j.claim(false), pgx.ErrNoRows) {
				t.Fatal("started before white ready")
			}
			exec("UPDATE jobs SET state='done',result_key=$1 WHERE kind='mono'", white)
			exec("UPDATE model_settings SET directions='{}',models3d='{}',engine='tripo-p2'")
			claim := func(kind string) job {
				t.Helper()
				var next job
				if err := next.claim(false); err != nil || next.Kind != kind {
					t.Fatal("claim", kind, err, next.Kind)
				}
				return next
			}
			if len(directions) > 0 {
				j = claim("model_grid")
				key, err := j.process()
				if err != nil || !j.complete(key, true) {
					t.Fatal("grid failed", err)
				}
				if !errors.Is(j.claim(false), pgx.ErrNoRows) {
					t.Fatal("started before storage ready")
				}
				for i, side := range gridOrder {
					data, err := os.ReadFile(path(j.tiles[side]))
					img, e := jpeg.Decode(bytes.NewReader(data))
					if err != nil || e != nil || img.Bounds().Dx() != 301 {
						t.Fatal("bad crop", side)
					}
					v, _, _, _ := img.At(150, 150).RGBA()
					if delta := int(v>>8) - (160 + i*16); delta < -3 || delta > 3 {
						t.Fatal("wrong tile", side)
					}
					if !syncSpaceFile() {
						t.Fatal("S3 transfer missing")
					}
				}
				if len(blobs) != 6 || grids != 1 {
					t.Fatal("need one sheet and six uploads", grids, len(blobs))
				}
			} else if grids != 0 {
				t.Fatal("unexpected extra cost")
			}
			j = claim("model")
			_, transferErr := j.process()
			if transferErr == nil {
				t.Fatal("accepted truncated model")
			}
			j.recordFailure(transferErr)
			if !j.retryable || j.terminal || !j.complete("", false) {
				t.Fatal("download failure did not schedule recovery")
			}
			checkProgress("queued", "等待重新下载")
			exec("UPDATE jobs SET retry_at=now() WHERE id=$1", j.ID)
			j = claim("model")
			if len(directions) > 0 {
				j.Retries = len(retryDelays)
				exec("UPDATE jobs SET retry_count=$2 WHERE id=$1", j.ID, j.Retries)
				if !j.complete("", false) {
					t.Fatal("cannot simulate exhausted retries")
				}
				checkProgress("failed", "文件接收异常")
				post("/orders/"+id+"/retry", M{"preview": "wrong"}, true, 200)
				checkProgress("queued", "等待重新下载")
				j = claim("model")
			}
			key, err := j.process()
			if err != nil || modelsSubmitted != 1 || !strings.HasSuffix(key, ".glb") || !storeMedia(id, "model", key) || !j.complete(key, true) {
				t.Fatal("model recovery", err, modelsSubmitted)
			}
			checkProgress("done", "正在审核模型")
			var ok bool
			if db.QueryRow(ctx, `SELECT count(*)=2 AND count(*) FILTER (WHERE failure='')=1 AND bool_and(endpoint='/{model_url}' AND options LIKE 'GLB%') FROM ai_calls WHERE operation='模型下载'`).Scan(&ok) != nil || !ok {
				t.Fatal("missing or sensitive model download logs")
			}
			if db.QueryRow(ctx, `SELECT stage='review' AND model=$1 AND snapshot->>'white'=$2 AND NOT EXISTS(SELECT FROM ai_calls WHERE endpoint LIKE '%task_abc%' OR failure LIKE '%sig=%') FROM orders WHERE id=$3`, key, white, id).Scan(&ok) != nil || !ok {
				t.Fatal("review or log redaction")
			}
		})
	}
}

func TestModelParameters(t *testing.T) {
	for _, engine := range modelChoices {
		b := modelBody(engine, defaultRequirements, map[string]string{"front": "url"})
		if b["model"] != engine || b["input"] != "url" || b["inputs"] != nil || b["texture"] != false || b["geometry_quality"] != "detailed" || b["smoothness"] != "smooth" {
			t.Fatal(b)
		}
	}
	orig := aiClient
	defer func() { aiClient = orig }()
	for _, status := range []int{200, 404, 502} {
		aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
			w := httptest.NewRecorder()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			return w.Result(), nil
		})}
		if ok, err := supportsModelOptions(); ok || (err != nil) != (status == 502) {
			t.Fatal("wrong capability", status, err)
		}
	}
}

func TestModelFailure(t *testing.T) {
	checkoutDatabase(t)
	old := aiClient
	defer func() { aiClient = old }()
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		send(w, M{"code": 0, "data": M{"task_id": "task_bad", "status": "failed", "error_message": "invalid input https://private.example/key?sig=hide"}})
		return w.Result(), nil
	})}
	c := modelConfig{key: "test-model-key"}
	if _, err := c.modelCall("task_bad", nil, 6); !errors.Is(err, errTaskFailed) || strings.Contains(err.Error(), "private.example") {
		t.Fatal("terminal error or redaction")
	}
	if validDirections([]string{"back", "back"}) || validViews(map[string]string{"front": token(20) + ".jpg"}) {
		t.Fatal("duplicate or injected view")
	}
}
