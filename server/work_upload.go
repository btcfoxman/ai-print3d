package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const workChunk = 8 << 20

var uploadID = regexp.MustCompile("^[0-9a-f]{32}$")
var workPart = regexp.MustCompile("^[0-9a-f]{40}[.]part$")
var motionLine = regexp.MustCompile("(?im)^[[:blank:]]*(N[0-9]+[[:blank:]]+)?G0?[01][[:blank:]]+[XYZEF][-+.0-9]")

// Check container/structure only. All machine instructions still require
// inspection on the workstation. The service never executes uploaded G-code.
func checkWorkFile(input io.ReaderAt, size int64, ext string) error {
	f := io.NewSectionReader(input, 0, size)
	switch ext {
	case "glb":
		return validateGLB(f, size)
	case "stl":
		var h [84]byte
		if _, err := io.ReadFull(f, h[:]); err == nil {
			faces := int64(binary.LittleEndian.Uint32(h[80:]))
			if faces > 0 && 84+50*faces == size {
				return nil
			}
			if bytes.HasPrefix(bytes.TrimSpace(h[:]), []byte("solid")) {
				sample := make([]byte, min(size, 4096))
				if _, err := f.ReadAt(sample, 0); err != nil {
					return err
				}
				tail := make([]byte, min(size, 512))
				if _, err := f.ReadAt(tail, size-int64(len(tail))); err != nil {
					return err
				}
				if bytes.Contains(sample, []byte("facet normal")) && bytes.Contains(sample, []byte("vertex")) && bytes.Contains(tail, []byte("endsolid")) {
					return nil
				}
			}
		}
	case "3mf":
		z, err := zip.NewReader(f, size)
		if err == nil {
			for _, entry := range z.File {
				if strings.HasSuffix(strings.ToLower(entry.Name), ".gcode") && entry.UncompressedSize64 > 0 {
					return nil
				}
			}
		}
		return errors.New("请导出含打印指令的切片 3MF，不能使用未切片的工程文件")
	case "gcode":
		sample := make([]byte, min(size, 2<<20))
		_, err := f.ReadAt(sample, 0)
		if err == nil && !bytes.ContainsRune(sample, 0) && motionLine.Match(sample) {
			return nil
		}
	}
	return errors.New("文件格式不符或内容不完整，请重新导出")
}

func workSource(tx pgx.Tx, id, step string, rev, task int64) (string, error) {
	var stage, model, preview string
	var snap workSnapshot
	if tx.QueryRow(ctx, `SELECT stage,model,coalesce(snapshot,'{}'),CASE WHEN snapshot->>'preview'=preview THEN preview ELSE '' END FROM orders WHERE id=$1 AND work_rev=$2 FOR UPDATE`, id, rev).Scan(&stage, &model, &snap, &preview) != nil ||
		(task == 0 && (alreadyWorking(tx, id) || printClaimed(tx, id))) {
		return "", errWorkChanged
	}
	source, kind := model, "model"
	if step == "model" {
		// A manual output can recover a failed build without a prior model.
		// Keep the configured engine in snapshot.model for future AI rebuilds.
		var busy bool
		if preview == "" || !slices.Contains(workStages, stage) ||
			tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM jobs WHERE oid=$1 AND kind IN ('model_grid','model') AND state IN ('queued','running'))`, id).Scan(&busy) != nil || busy {
			return "", errWorkChanged
		}
		source, kind = preview, "preview"
		if snap.White != "" {
			source, kind = snap.White, "mono"
		}
	} else if !allowWork(step, stage, snap) || model == "" {
		return "", errWorkChanged
	} else if step == "slice" {
		source, kind = snap.Refined, "refine"
	} else if task != 0 {
		var pinned string
		if tx.QueryRow(ctx, `SELECT source FROM node_tasks WHERE id=$1 AND oid=$2 AND revision=$3 AND state='running' AND step='refine'`, task, id, rev).Scan(&pinned) != nil || pinned == "" {
			return "", errWorkChanged
		}
		if pinned == snap.Refined {
			source, kind = snap.Refined, "refine"
		} else if pinned != model {
			return "", errWorkChanged
		}
	}
	var exists bool
	if tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM media WHERE oid=$1 AND key=$2 AND kind=$3)`, id, source, kind).Scan(&exists) != nil || !exists {
		return "", errors.New("上一步产物缺失，请先重做上一步")
	}
	return source, nil
}

func publishWork(tx pgx.Tx, id, step, source, key, backend, bucket, name string, rev, task int64) error {
	field, next := "refined", "refine_review"
	if step == "slice" {
		field, next = "slice", "slice_review"
	}
	_, err := tx.Exec(ctx, `INSERT INTO media(oid,key,kind,source_key,backend,bucket,object_key,evicted) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, id, key, step, source, backend, bucket, name, backend == "s3")
	if err == nil {
		err = invalidateFrom(tx, id, step)
	}
	if err == nil && step == "model" {
		_, err = tx.Exec(ctx, `UPDATE orders SET model=$2,stage='review',work_rev=work_rev+1,updated=now() WHERE id=$1`, id, key)
	} else if err == nil {
		_, err = tx.Exec(ctx, `UPDATE orders SET snapshot=coalesce(snapshot,'{}')||jsonb_build_object($2::text,$3::text),stage=$4,work_rev=work_rev+1,updated=now() WHERE id=$1`, id, field, key, next)
	}
	if err == nil && task != 0 {
		tag, e := tx.Exec(ctx, `UPDATE node_tasks SET state='done',updated=now(),result=$2 WHERE id=$1 AND source=$3 AND revision=$4 AND state='running'`, task, key, source, rev)
		if e != nil || tag.RowsAffected() != 1 {
			err = errWorkChanged
		}
	}
	if err == nil && step == "slice" && task != 0 {
		_, err = tx.Exec(ctx, `INSERT INTO print_jobs(oid,slice_key,device,state)
 SELECT oid,result,station,'review' FROM node_tasks WHERE id=$1 AND oid=$2 AND station<>''`, task, id)
	}
	action := step
	if step == "model" {
		action = "upload_model"
	}
	if err != nil {
		return err
	}
	return event(tx, id, action)
}

func validWorkType(step, ext string) bool {
	return (step == "refine" || step == "model") && (ext == "stl" || ext == "glb") || step == "slice" && (ext == "3mf" || ext == "gcode")
}

// The reverse proxy limits individual requests to 24 MiB. Only the last
// chunk publishes a file. The order lock serializes offsets and version checks.
func workUpload(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	if env("REQUIRE_S3_CENTER") == "1" {
		fail(w, 409, "请刷新管理端后使用 S3C 直传")
		return
	}
	saveProduction(w, r, 0)
}
func saveProduction(w http.ResponseWriter, r *http.Request, task int64) {
	id, step := r.PathValue("id"), r.PathValue("step")
	q := r.URL.Query()
	ext, session := q.Get("ext"), q.Get("upload")
	rev, e1 := strconv.ParseInt(q.Get("revision"), 10, 64)
	size, e2 := strconv.ParseInt(q.Get("size"), 10, 64)
	offset, e3 := strconv.ParseInt(q.Get("offset"), 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || rev < 0 || offset < 0 || offset >= size || size > maxGLBSize ||
		!validWorkType(step, ext) || (step == "model" && task != 0) ||
		(offset > 0 && !uploadID.MatchString(session)) {
		fail(w, 400, "请检查生产版本、文件类型和大小（最多 256 MiB）")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, workChunk))
	if err != nil || len(data) == 0 || offset+int64(len(data)) > size {
		fail(w, 400, "上传分块无效")
		return
	}
	tx, err := db.Begin(r.Context())
	if err != nil {
		fail(w, 503, "暂时无法上传")
		return
	}
	defer tx.Rollback(ctx)
	source, err := workSource(tx, id, step, rev, task)
	if err != nil {
		fail(w, 409, err.Error())
		return
	}
	flags := os.O_RDWR
	if offset == 0 {
		session = token(16)
		flags |= os.O_CREATE | os.O_EXCL
	}
	part := path(hash(strings.Join([]string{id, step, ext, q.Get("revision"), q.Get("size"), session}, "/"))[:40] + ".part")
	f, err := os.OpenFile(part, flags, 0600)
	if err != nil {
		fail(w, 409, "无法继续上传，请重新选择文件")
		return
	}
	defer f.Close()
	end, err := f.Seek(0, io.SeekEnd)
	if err == nil && task != 0 && offset > 0 && end == offset+int64(len(data)) && end < size {
		// The PC may have missed the acknowledgement. Verify the exact bytes
		// under the order lock before acknowledging without appending twice.
		existing := make([]byte, len(data))
		if _, err := f.ReadAt(existing, offset); err == nil && bytes.Equal(existing, data) {
			send(w, M{"upload": session, "offset": end})
			return
		}
	}
	if err != nil || end != offset {
		fail(w, 409, "上传位置已变化，请重新上传")
		return
	}
	if _, err = f.Write(data); err != nil {
		fail(w, 503, "写入失败")
		return
	}
	offset += int64(len(data))
	if offset < size {
		if f.Close() != nil || tx.Commit(ctx) != nil {
			fail(w, 503, "无法保存分块")
			return
		}
		send(w, M{"upload": session, "offset": offset})
		return
	}
	defer os.Remove(part)
	if err = checkWorkFile(f, size, ext); err != nil {
		fail(w, 422, "文件不完整或格式不匹配，请核对导出格式。3MF 必须含切片指令。")
		return
	}
	key := token(20) + "." + ext
	if f.Close() != nil || os.Rename(part, path(key)) != nil {
		fail(w, 503, "无法保存生产文件")
		return
	}
	backend, bucket := "disk", ""
	if spaceStorageReady() {
		backend, bucket = "pending_s3", env("S3_CENTER_BUCKET")
	}
	name := "ai-print3d/models/" + hash(id)[:32] + "/" + step + "-" + key
	if publishWork(tx, id, step, source, key, backend, bucket, name, rev, task) != nil {
		os.Remove(path(key))
		fail(w, 503, "无法登记生产文件")
		return
	}
	if tx.Commit(ctx) != nil {
		fail(w, 503, "请刷新查看最新物料")
		return
	}
	signal(id)
	send(w, M{"offset": offset, "key": key})
}

func expireWorkParts() {
	entries, _ := os.ReadDir(env("MEDIA_DIR"))
	for _, e := range entries {
		if workPart.MatchString(e.Name()) {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 24*time.Hour {
				_ = os.Remove(path(e.Name()))
			}
		}
	}
}
