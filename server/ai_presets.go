package main

import (
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type printRequirements struct {
	Quality        string `json:"geometry_quality"`
	TextureQuality string `json:"texture_quality"`
	Smoothness     string `json:"smoothness"`
	Texture        bool   `json:"texture"`
}

func (p printRequirements) valid() bool {
	return slices.Contains([]string{"low", "standard", "detailed"}, p.Quality) && slices.Contains([]string{"smooth", "micro"}, p.Smoothness) && slices.Contains([]string{"standard", "detailed"}, p.TextureQuality)
}

type aiPreset struct {
	Prompt      string   `json:"prompt"`
	System      string   `json:"system"`
	Resolution  string   `json:"resolution,omitempty"`
	Ratio       string   `json:"ratio,omitempty"`
	Edge        int      `json:"edge,omitempty"`
	Duration    int      `json:"duration,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
}
type aiStep struct {
	aiPreset
	Model string `json:"model"`
}

var unsafeInstruction = regexp.MustCompile("(?i)https?://|data:|bearer[[:space:]]|sk-[a-z0-9_-]{12,}|\\x00")

func (p aiPreset) valid(kind string) bool {
	d, ok := defaultPresets[kind]
	if !ok || strings.TrimSpace(p.Prompt) == "" || len(p.Prompt) > 12000 || len(p.System) > 6000 || unsafeInstruction.MatchString(p.Prompt+p.System) {
		return false
	}
	if p.Edge != 0 && (p.Edge < 512 || p.Edge > 3072) || p.Temperature != nil && (*p.Temperature < 0 || *p.Temperature > 2) {
		return false
	}
	switch kind {
	case "text", "front":
		if p.Resolution != "" || p.Ratio != "" || p.Duration != 0 || (kind == "front") != (p.Edge != 0) {
			return false
		}
	case "video":
		if p.Temperature != nil || p.Edge != 0 || p.Duration < 4 || p.Duration > 5 || !slices.Contains([]string{"720p", "1080p"}, p.Resolution) || !slices.Contains([]string{"auto", "9:16", "16:9", "1:1"}, p.Ratio) {
			return false
		}
	default:
		if p.Temperature != nil || p.Duration != 0 || !slices.Contains([]string{"1k", "2k", "4k"}, p.Resolution) {
			return false
		}
		if kind == "preview" {
			if p.Edge == 0 || !slices.Contains([]string{"auto", "3:4", "1:1", "4:3"}, p.Ratio) {
				return false
			}
		} else if p.Ratio != d.Ratio {
			return false
		}
	}
	// Allow only defined placeholders, with no template expressions or evaluation.
	s := p.System + "\n" + p.Prompt
	for _, v := range []string{"people", "style", "composition", "camera", "pose", "printing", "description"} {
		token := "{{" + v + "}}"
		if strings.Contains(d.Prompt, token) {
			s = strings.ReplaceAll(s, token, "")
		}
	}
	return !strings.Contains(s, "{{") && !strings.Contains(s, "}}")
}

func adminPresets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !admin(r) {
		fail(w, 403, "Denied")
		return
	}
	var overrides map[string]aiPreset
	if r.Method == "POST" {
		var change struct {
			Kind       string
			Preset     aiPreset
			Reset      bool
			Preview    bool
			People     int
			Style      string
			Individual bool
		}
		if !input(w, r, &change) {
			return
		}
		if change.Reset {
			change.Preset = defaultPresets[change.Kind]
		}
		if !change.Preset.valid(change.Kind) {
			fail(w, 400, "请核对参数和模板变量，提示词不得包含网址或密钥")
			return
		}
		if change.Preview {
			n := max(1, min(len(products), change.People))
			count := 1
			if change.Individual {
				count = n
			}
			resolved := change.Preset.resolve(change.Kind, actionInput{People: n, Style: change.Style, Photos: make([]string, count)})
			send(w, resolved)
			return
		}
		// Update just this operation so different editors don't overwrite each other.
		if _, err := db.Exec(r.Context(), `UPDATE model_settings SET presets=jsonb_set(presets,ARRAY[$1::text],$2::jsonb) WHERE singleton`, change.Kind, change.Preset); err != nil {
			fail(w, 503, "保存失败")
			return
		}
	}
	if db.QueryRow(r.Context(), "SELECT presets FROM model_settings WHERE singleton").Scan(&overrides) != nil {
		fail(w, 503, "读取失败")
		return
	}
	for k, d := range defaultPresets {
		if _, ok := overrides[k]; !ok {
			overrides[k] = d
		}
	}
	send(w, M{"presets": overrides, "defaults": defaultPresets})
}

func (p aiPreset) resolve(kind string, in actionInput) aiPreset {
	n := max(1, min(len(products), in.People))
	pairs := []string{"{{people}}", strconv.Itoa(n)}
	if kind == "preview" {
		style := "clay"
		if in.Style == "chibi" {
			style = in.Style
		}
		pairs = append(pairs, "{{style}}", style, "{{composition}}", portraitComposition(n, len(in.Photos)), "{{camera}}", frontRules, "{{pose}}", poseRules, "{{printing}}", printBrief(n))
		if p.Ratio == "auto" {
			p.Ratio = "3:4"
			if n == 2 {
				p.Ratio = "1:1"
			} else if n > 2 {
				p.Ratio = "4:3"
			}
		}
	}
	rep := strings.NewReplacer(pairs...)
	p.Prompt = rep.Replace(p.Prompt)
	p.System = rep.Replace(p.System)
	return p
}
func (p aiPreset) instruction() string { return strings.TrimSpace(p.System + "\n" + p.Prompt) }
func (p aiPreset) chat(model string, content any) M {
	messages := []M{}
	if p.System != "" {
		messages = append(messages, M{"role": "system", "content": p.System})
	}
	messages = append(messages, M{"role": "user", "content": content})
	body := M{"model": model, "messages": messages}
	if p.Temperature != nil {
		body["temperature"] = *p.Temperature
	}
	return body
}
func (c modelConfig) step(kind string, in actionInput) aiPreset {
	if s, ok := c.plan[kind]; ok {
		return s.aiPreset
	}
	return defaultPresets[kind].resolve(kind, in)
}

// Freeze the effective inputs on the first attempt. Retries reuse the plan.
// Store only explicit fields, never request bodies, uploaded files or keys.
func (c *modelConfig) prepare(j *job) error {
	c.jobID = j.ID
	var saved map[string]aiPreset
	var plan map[string]aiStep
	unavailable := errors.New("无法读取任务的 AI 设置")
	if err := db.QueryRow(ctx, `SELECT s.presets,j.ai_plan FROM model_settings s,jobs j WHERE s.singleton AND j.id=$1 AND j.oid=$2`, j.ID, j.Oid).Scan(&saved, &plan); err != nil {
		return unavailable
	}
	if plan == nil && j.External == "" {
		plan = map[string]aiStep{}
		add := func(k, model string) {
			p, ok := saved[k]
			if !ok {
				p = defaultPresets[k]
			}
			plan[k] = aiStep{p.resolve(k, j.Input), model}
		}
		switch j.Kind {
		case "preview":
			add("preview", c.Image)
			add("front", c.Text)
		case "mono", "model_grid":
			add(j.Kind, c.Image)
		case "video":
			add("video", c.Video)
			if strings.Contains(plan["video"].instruction(), "{{description}}") {
				add("text", c.Text)
			}
		}
		if err := db.QueryRow(ctx, `UPDATE jobs SET ai_plan=coalesce(ai_plan,$2::jsonb) WHERE id=$1 AND state='running' AND retry_count=$3 RETURNING ai_plan`, j.ID, plan, j.Retries).Scan(&plan); err != nil {
			return unavailable
		}
	}
	c.plan = plan
	for k, s := range plan {
		switch k {
		case "video":
			c.Video = s.Model
		case "front", "text":
			c.Text = s.Model
		default:
			c.Image = s.Model
		}
	}
	return nil
}
