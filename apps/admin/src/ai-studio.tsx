import { useState, useEffect, type ReactNode } from "react";
import {
  Boxes,
  Camera,
  ScanFace,
  Image,
  Grid2X2,
  Film,
  TextQuote,
  Settings2,
  ChevronRight,
  Save,
  RotateCcw,
  ArrowLeft,
} from "lucide-react";
import { TaskMaterials } from "./order-materials";
import { sides } from "./material-flow";

export type Tools = {
  api: (
    path: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<Response>;
  asset: (p: string, name: string) => Promise<boolean>;
};
export type Requirements = {
  geometry_quality: string;
  texture_quality: string;
  smoothness: string;
  texture: boolean;
};
export const labels: Record<string, string> = {
  preview: "彩图预览",
  front: "构图检查",
  mono: "白模生成",
  model_grid: "六宫格",
  model: "3D 建模",
  text: "片头文案",
  video: "回忆视频",
  provider: "服务商与模型",
};
const icons = [
  Camera,
  ScanFace,
  Image,
  Grid2X2,
  Boxes,
  TextQuote,
  Film,
  Settings2,
];
const inputs: Record<string, string> = {
  preview:
    "买家上传的照片。多张照片按上传顺序合成一张参照图，构图随商品人数调整。",
  front: "生成后的彩图。请保留 PASS、COUNT、ANGLE、UNSURE 四种判定结果。",
  mono: "同版彩图与底座合成的正方形参考图，保留构图方便滑杆切换。",
  model_grid: "确认版本的白模原图。固定两列三行，依次为正背、左右、顶底。",
  text: "仅使用下方提示词生成片头文案，不发送买家的照片。",
  video:
    "仅在需要新 AI 片头时生成。删除 {{description}} 可跳过文案模型，直接使用固定提示词。回忆照片在本地合成。",
};
type Preset = {
  system: string;
  prompt: string;
  ratio?: string;
  resolution?: string;
  edge?: number;
  duration?: number;
  temperature?: number;
};
type Presets = {
  presets: Record<string, Preset>;
  defaults: Record<string, Preset>;
};
export type Task = {
  id: number;
  oid: string;
  kind: string;
  state: string;
  failure: string;
  model_ready: boolean;
  model?: string;
  provider?: string;
  updated: string;
  created: string;
  count: number;
  request_id?: string;
  retry_count: number;
  retry_at?: string;
  retry_of?: number;
  credits: number;
  plan?: Record<string, Preset & { model: string; rendered?: string }>;
  requirements?: Requirements;
  directions?: string[];
};

export function useTask(api: Tools["api"], id: number) {
  const [task, set] = useState<Task | null>();
  useEffect(() => {
    set(undefined);
    if (!id) return;
    const c = new AbortController();
    async function read() {
      try {
        const r = await api("admin/ai/jobs?id=" + id, undefined, c.signal);
        const { records } = await r.json();
        if (!c.signal.aborted) set(records[0] ?? null);
      } catch {
        if (!c.signal.aborted) set(null);
      }
    }
    read();
    const timer = setInterval(() => {
      if (!document.hidden) read();
    }, 15000);
    return () => {
      c.abort();
      clearInterval(timer);
    };
  }, [api, id]);
  return task?.id === id ? task : task === null ? null : undefined;
}

export function Snapshot({
  task,
  api,
  asset,
  editing = false,
}: { task: Task; editing?: boolean } & Tools) {
  const req = task.requirements;
  return (
    <>
      {task.kind === "model" ? (
        <>
          {task.directions && (
            <p>
              建模输入 · 正面白模原图
              {task.directions.map((s) => " / " + sides[s])} → GLB
            </p>
          )}
          {req ? (
            <p>
              确认版参数 · 精度
              {
                { low: "低", standard: "标准", detailed: "超高" }[
                  req.geometry_quality
                ]
              }{" "}
              · {req.smoothness === "smooth" ? "平滑" : "微细节"} · 纹理
              {req.texture
                ? req.texture_quality === "detailed"
                  ? "精细"
                  : "标准"
                : "关闭"}
            </p>
          ) : (
            <p>未记录精度、平滑及纹理要求。</p>
          )}
        </>
      ) : task.plan ? (
        Object.entries(task.plan).map(([k, p]) => (
          <details key={k} className="ai-step">
            <summary>
              {labels[k]} <code>{p.model}</code>
            </summary>
            <div className="ai-chips">
              {[
                p.resolution,
                p.ratio && "画幅 " + (p.ratio === "auto" ? "自动" : p.ratio),
                p.edge && "参考图长边 ≤ " + p.edge + " px",
                p.duration && p.duration + " 秒",
                p.temperature != null && "温度 " + p.temperature,
              ]
                .filter(Boolean)
                .map((t) => (
                  <span key={String(t)}>{t}</span>
                ))}
              <a href={"#settings/" + k + "/" + task.id}>
                编辑默认值 <ChevronRight size={13} />
              </a>
            </div>
            {p.system && (
              <>
                <small>系统提示词</small>
                <pre>{p.system}</pre>
              </>
            )}
            <small>{p.rendered ? "提交的完整提示词" : "任务提示词"}</small>
            <pre>{p.rendered || p.prompt}</pre>
          </details>
        ))
      ) : (
        <p>此任务没有保存提示词快照。已有调用参数可在日志中查看。</p>
      )}
      {task.oid && (
        <details className="ai-step" open={!editing}>
          <summary>输入与输出物料</summary>
          <TaskMaterials
            api={api}
            asset={asset}
            id={task.oid}
            jobID={task.id}
          />
        </details>
      )}
    </>
  );
}

function Editor({
  kind,
  api,
  config,
  saved,
}: {
  kind: string;
  api: Tools["api"];
  config: Presets;
  saved: (value: Presets) => void;
}) {
  const original = config.presets[kind],
    initial = config.defaults[kind];
  const [p, set] = useState(original),
    [status, report] = useState(""),
    [failed, setFailed] = useState(false),
    [busy, lock] = useState(false);
  const [example, display] = useState<Preset>();
  const [people, peopleFor] = useState(1),
    [style, styleFor] = useState("clay"),
    [individual, separate] = useState(false);
  async function preview() {
    lock(true);
    setFailed(false);
    report("");
    display(undefined);
    try {
      display(
        await (
          await api("admin/ai/presets", {
            kind,
            preset: p,
            preview: true,
            people,
            style,
            individual,
          })
        ).json(),
      );
    } catch (e) {
      setFailed(true);
      report((e as Error).message);
    } finally {
      lock(false);
    }
  }
  const update = (next: Partial<Preset>) => {
    display(undefined);
    set({ ...p, ...next });
    setFailed(false);
    report("");
  };
  const text = kind === "text" || kind === "front",
    video = kind === "video";
  const tokens = Array.from(
    new Set(initial.prompt.match(/\{\{\w+\}\}/g) ?? []),
  );
  async function save() {
    lock(true);
    setFailed(false);
    report("");
    try {
      const next = await (
        await api("admin/ai/presets", { kind, preset: p })
      ).json();
      set(next.presets[kind]);
      saved(next);
      report("已保存。仅影响之后首次执行的新任务。");
    } catch (e) {
      setFailed(true);
      report((e as Error).message);
    } finally {
      lock(false);
    }
  }
  return (
    <article className="ai-editor">
      <div className="ai-head">
        <h2>{labels[kind]}</h2>
        <span className="tag green">
          {text ? "文本" : video ? "视频" : "图像"}
        </span>
        <a href="#settings/provider">
          服务商与模型 <ChevronRight size={14} />
        </a>
      </div>
      <h3>输入素材</h3>
      <p>{inputs[kind]}</p>
      <fieldset className="ai-params" disabled={busy}>
        {!text && (
          <label>
            分辨率
            <select
              value={p.resolution}
              onChange={(e) => update({ resolution: e.target.value })}
            >
              {(video ? ["720p", "1080p"] : ["1k", "2k", "4k"]).map((s) => (
                <option key={s}>{s}</option>
              ))}
            </select>
          </label>
        )}
        {!text && (
          <label>
            画幅比例
            <select
              value={p.ratio}
              disabled={!video && kind !== "preview"}
              onChange={(e) => update({ ratio: e.target.value })}
            >
              {(video
                ? ["auto", "9:16", "16:9", "1:1"]
                : ["auto", "3:4", "1:1", "4:3", "2:3"]
              ).map((s) => (
                <option key={s} value={s}>
                  {s === "auto" ? "自动" : s}
                </option>
              ))}
            </select>
          </label>
        )}
        {video && (
          <label>
            片头时长
            <select
              value={p.duration}
              onChange={(e) => update({ duration: +e.target.value })}
            >
              <option value="4">4 秒</option>
              <option value="5">5 秒</option>
            </select>
          </label>
        )}
        {!video && kind !== "text" && (
          <label>
            参考图长边上限
            <select
              value={p.edge || 0}
              onChange={(e) => update({ edge: +e.target.value || undefined })}
            >
              {["mono", "model_grid"].includes(kind) && (
                <option value="0">原图</option>
              )}
              {[512, 900, 1024, 1536, 1792, 2048, 3072].map((n) => (
                <option key={n} value={n}>
                  {n} px
                </option>
              ))}
            </select>
          </label>
        )}
        {text && (
          <label>
            采样温度
            <input
              type="number"
              min={0}
              max={2}
              step={0.1}
              placeholder="模型默认"
              value={p.temperature ?? ""}
              onChange={(e) =>
                update({
                  temperature:
                    e.target.value === "" ? undefined : +e.target.value,
                })
              }
            />
          </label>
        )}
      </fieldset>
      <label>
        系统提示词{" "}
        <small>
          {text ? "独立 system 消息" : "作为指令前缀与提示词一起发送"}
        </small>
        <textarea
          disabled={busy}
          value={p.system}
          rows={2}
          placeholder="可选，例如统一的输出风格或约束"
          onChange={(e) => update({ system: e.target.value })}
        />
      </label>
      <label>
        预设提示词
        <textarea
          disabled={busy}
          rows={video ? 3 : 8}
          value={p.prompt}
          onChange={(e) => update({ prompt: e.target.value })}
        />
      </label>
      {!!tokens.length && (
        <div className="ai-chips">
          可用变量{" "}
          {tokens.map((t) => (
            <code key={t}>{t}</code>
          ))}
        </div>
      )}
      {tokens.length > 0 && !video && (
        <details className="ai-step">
          <summary>预览变量替换效果</summary>
          <fieldset className="ai-params" disabled={busy}>
            <label>
              商品人数
              <select
                value={people}
                onChange={(e) => {
                  peopleFor(+e.target.value);
                  display(undefined);
                }}
              >
                {[1, 2, 3, 4, 5, 6].map((n) => (
                  <option key={n} value={n}>
                    {n} 人
                  </option>
                ))}
              </select>
            </label>
            {kind === "preview" && (
              <>
                <label>
                  造型风格
                  <select
                    value={style}
                    onChange={(e) => {
                      styleFor(e.target.value);
                      display(undefined);
                    }}
                  >
                    <option value="clay">黏土</option>
                    <option value="chibi">Q 版</option>
                  </select>
                </label>
                {people > 1 && (
                  <label>
                    参考素材
                    <select
                      value={String(individual)}
                      onChange={(e) => {
                        separate(e.target.value === "true");
                        display(undefined);
                      }}
                    >
                      <option value="false">一张合照</option>
                      <option value="true">每人一张单人照</option>
                    </select>
                  </label>
                )}
              </>
            )}
          </fieldset>
          <button disabled={busy} onClick={preview}>
            预览提示词
          </button>{" "}
          <small>不保存，不调用模型</small>
          {example && (
            <pre>
              {[example.system, example.prompt].filter(Boolean).join("\n")}
            </pre>
          )}
        </details>
      )}
      <p>
        设置对所有订单生效。不要填入顾客资料、密钥或临时链接。更高分辨率可能增加费用。
      </p>
      <div className="ai-actions">
        <button
          className="primary"
          disabled={busy || !p.prompt.trim()}
          onClick={save}
        >
          <Save size={15} />
          保存预设
        </button>
        <button
          disabled={busy}
          onClick={() => {
            set(initial);
            display(undefined);
            setFailed(false);
            report("已载入内置值，保存后生效。");
          }}
        >
          <RotateCcw size={14} />
          恢复默认
        </button>
        <span role={failed ? "alert" : "status"}>{status}</span>
      </div>
    </article>
  );
}

export function AIStudio({
  api,
  asset,
  section,
  id,
  provider,
  model,
}: Tools & {
  section: string;
  id: number;
  provider: ReactNode;
  model: ReactNode;
}) {
  const kind = Object.hasOwn(labels, section) ? section : "preview";
  const [config, set] = useState<Presets | null>();
  const task = useTask(api, id);
  useEffect(() => {
    document
      .querySelector(".ai-side [aria-current]")
      ?.scrollIntoView({ block: "nearest", inline: "center" });
  }, [kind]);
  useEffect(() => {
    const c = new AbortController();
    api("admin/ai/presets", undefined, c.signal)
      .then((r) => r.json())
      .then(set)
      .catch(() => {
        if (!c.signal.aborted) set(null);
      });
    return () => c.abort();
  }, [api]);
  return (
    <div className="ai-studio">
      <article className="ai-side">
        <h2>AI 设置</h2>
        <nav aria-label="生成环节">
          {Object.keys(labels).map((k, i) => {
            const Icon = icons[i];
            return (
              <a
                href={"#settings/" + k + (id ? "/" + id : "")}
                aria-current={kind === k ? "page" : undefined}
                key={k}
              >
                <Icon size={16} />
                {labels[k]}
              </a>
            );
          })}
        </nav>
      </article>
      <div className="ai-config">
        {id > 0 && (
          <article>
            <div className="ai-head">
              <h2>关联任务 #{id}</h2>
              <span className="tag gray">只读</span>
              <a href={"#jobs/" + id}>
                <ArrowLeft size={14} />
                任务详情
              </a>
            </div>
            {task ? (
              <Snapshot task={task} api={api} asset={asset} editing />
            ) : (
              <p>{task === null ? "任务不可用" : "正在读取…"}</p>
            )}
          </article>
        )}
        {kind === "provider" ? (
          provider
        ) : kind === "model" ? (
          model
        ) : config ? (
          <Editor
            key={kind}
            kind={kind}
            api={api}
            config={config}
            saved={set}
          />
        ) : (
          <p>
            {config === null ? "无法读取 AI 预设，请刷新。" : "正在读取预设…"}
          </p>
        )}
      </div>
    </div>
  );
}
