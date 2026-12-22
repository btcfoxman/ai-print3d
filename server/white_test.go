package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWhiteComparison(t *testing.T) {
	checkoutDatabase(t)
	t.Setenv("MEDIA_DIR", t.TempDir())
	t.Setenv("COS_URL", "")
	t.Setenv("IAPI_BASE_URL", "https://iapi.si/v1")
	cookie, owner := loginFixture(t)
	id, source := token(14), token(20)+".jpg"
	family, err := os.ReadFile("testdata/family.jpg")
	if err != nil || !normalize(family, source) {
		t.Fatal("sample", err)
	}
	if _, err = db.Exec(ctx, `INSERT INTO orders(id,region,owner_hash,people,stage,currency,price) VALUES($1,'cn',$2,3,'drawing','cny',15900)`, id, owner); err != nil || !storeMedia(id, "preview", source) {
		t.Fatal("order", err)
	}
	start := func(kind string) job {
		t.Helper()
		var j job
		if err := db.QueryRow(ctx, `UPDATE jobs SET state='running' WHERE oid=$1 AND kind=$2 AND state='queued' RETURNING id,oid,kind,payload`, id, kind).Scan(&j.ID, &j.Oid, &j.Kind, &j.Input); err != nil {
			t.Fatal(err)
		}
		return j
	}
	publish := func(key string) {
		t.Helper()
		if _, err := db.Exec(ctx, `INSERT INTO jobs(oid,kind,payload) VALUES($1,'preview',$2)`, id, actionInput{People: 3, Photos: []string{"private.jpg"}}); err != nil {
			t.Fatal(err)
		}
		j := start("preview")
		if !j.complete(key, true) {
			t.Fatal("could not complete preview")
		}
	}
	publish(source)
	h := routes()
	call := func(user, path, key string, status int) []byte {
		t.Helper()
		method := "GET"
		if key != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(`{"preview":"`+key+`"}`))
		if user == "owner" {
			r.AddCookie(cookie)
		} else if user == "admin" {
			r.Header.Set("Authorization", "Bearer "+env("ADMIN_TOKEN"))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s got %d want %d", path, w.Code, status)
		}
		return w.Body.Bytes()
	}
	order := "/orders/" + id
	post := order + "/white-preview"
	mono := "/files/" + source + "?view=mono"
	call("owner", mono, "", 404)
	call("owner", post, source, 409)
	j := start("mono")
	reference, err := j.whiteReference()
	if err != nil || j.Input.Preview != source || len(j.Input.Photos) != 0 {
		t.Fatal("wrong reference", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(reference))
	if err != nil || cfg.Width != 1000 || cfg.Height != 1000 {
		t.Fatal("input isn't the square slider view")
	}
	if validateWhite(source) == nil {
		t.Fatal("accepted non-square color source")
	}
	old, assets := aiClient, assetClient
	defer func() { aiClient, assetClient = old, assets }()
	posted := 0
	aiClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/responses":
			posted++
			var body struct {
				Metadata map[string]string
				Input    []struct{ Content []map[string]string }
			}
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Metadata["aspect_ratio"] != "1:1" || len(body.Input) != 1 || len(body.Input[0].Content) != 2 {
				t.Fatal("bad request")
			}
			parts := body.Input[0].Content
			if !strings.Contains(parts[0]["text"], "Exactly 3 people") || parts[1]["image_url"] != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(reference) {
				t.Fatal("bad prompt or image")
			}
			send(w, M{"id": "resp_white"})
		case "GET /v1/responses/resp_white":
			send(w, M{"status": "completed", "output": []M{{"url": "https://assets.example.org/white.jpg"}}})
		default:
			t.Fatal("unexpected request")
		}
		return w.Result(), nil
	})}
	assetClient = &http.Client{Transport: checkoutTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		pic := image.NewRGBA(image.Rect(0, 0, 640, 640))
		draw.Draw(pic, image.Rect(180, 100, 460, 565), image.White, image.Point{}, draw.Src)
		jpeg.Encode(w, pic, nil)
		return w.Result(), nil
	})}
	result, err := j.process()
	if err != nil || j.External != "resp_white" || !storeMedia(id, "mono", result) || !j.complete(result, true) {
		t.Fatal("white job", err, j.Failure)
	}
	if _, err = j.process(); err != nil || posted != 1 {
		t.Fatal("resubmitted", err)
	}
	call("other", mono, "", 403)
	call("owner", post, source, 409)
	call("admin", post, source, 409)
	saved, _ := os.ReadFile(path(result))
	for range 2 {
		if !bytes.Equal(call("owner", mono, "", 200), saved) {
			t.Fatal("wrong file")
		}
	}
	if _, err := db.Exec(ctx, "UPDATE orders SET engraving='时光有你' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	colorViewURL := "/files/" + source + "?view=color"
	if bytes.Equal(call("owner", mono+"&art=1", "", 200), saved) ||
		bytes.Equal(call("owner", colorViewURL+"&art=1", "", 200), call("owner", colorViewURL, "", 200)) {
		t.Fatal("missing lettering on comparison")
	}
	if plain, err := j.whiteReference(); err != nil || !bytes.Equal(plain, reference) {
		t.Fatal("engraving leaked to AI input", err)
	}
	var info struct {
		MonoState, Stage string
		Draws            int
	}
	if json.Unmarshal(call("owner", order, "", 200), &info) != nil || info.MonoState != "done" || info.Draws != 1 || info.Stage != "preview" {
		t.Fatal(info)
	}
	var count int
	if db.QueryRow(ctx, "SELECT count(*) FROM ai_calls WHERE job_id=$1 AND operation='白模' AND model='nano-banana-3'", j.ID).Scan(&count) != nil || count != 1 {
		t.Fatal("white call log")
	}
	// Legacy or redrawn preview must never show the previous white image.
	next := token(20) + ".jpg"
	if _, err = db.Exec(ctx, `UPDATE orders SET preview=$2 WHERE id=$1`, id, next); err != nil || !normalize(family, next) || !storeMedia(id, "preview", next) {
		t.Fatal(err)
	}
	call("owner", "/files/"+next+"?view=mono", "", 404)
	call("other", post, next, 403)
	call("owner", post, source, 409)
	call("owner", post, next, 200)
	call("owner", post, next, 409)
	failed := start("mono")
	if !failed.complete("", false) {
		t.Fatal("independent failure")
	}
	call("owner", post, next, 409)
	call("admin", post, next, 200)
	stale := start("mono")
	if _, err = db.Exec(ctx, `UPDATE orders SET stage='drawing' WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	latest := token(20) + ".jpg"
	if !normalize(family, latest) || !storeMedia(id, "preview", latest) {
		t.Fatal("latest color")
	}
	publish(latest)
	// A delayed white image stays attached to its original color version.
	if !stale.complete(result, true) {
		t.Fatal("lost previous white comparison")
	}
	call("owner", "/files/"+latest+"?view=mono", "", 404)
	if !bytes.Equal(call("owner", "/files/"+next+"?view=mono", "", 200), saved) {
		t.Fatal("white comparison assigned to the wrong version")
	}
}

func TestGroupGapsAndMounting(t *testing.T) {
	pic := image.NewRGBA(image.Rect(0, 0, 400, 400))
	paint := func(x0, y0, x1, y1 int, c color.Color) {
		draw.Draw(pic, image.Rect(x0, y0, x1, y1), image.NewUniform(c), image.Point{}, draw.Src)
	}
	paint(0, 0, 400, 400, color.White)
	paint(80, 30, 320, 360, color.Black)
	paint(185, 110, 215, 145, color.White)
	paint(160, 90, 164, 94, color.White)
	paint(180, 320, 220, 360, color.White)
	_, mask, crop := portraitMask(pic)
	if !mask[120*400+195] || mask[91*400+161] || crop.Max.Y != 360 {
		t.Fatal("gap, highlight or feet")
	}
	paint(50, 360, 350, 380, color.Gray{Y: 200})
	_, _, crop = portraitMask(pic)
	if crop.Max.Y >= 380 || crop.Max.Y < 360 {
		t.Fatal("mounting disc", crop)
	}
}
