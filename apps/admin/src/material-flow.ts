type Kind = "preview" | "mono" | "model_grid" | "model" | "video";
export interface Material {
  key: string;
  kind: string;
  created: string;
  side?: string;
  source?: string;
  storage?: string;
  published?: boolean;
  draft?: boolean;
}
export interface Job {
  modelReady: boolean;
  retries: number;
  retryAt: string | null;
  retryOf: number | null;
  retryMode: "resume" | "restart" | null;
  id: number;
  kind: Kind;
  state: string;
  updated: string;
  failure: string;
  result: string | null;
  preview: string | null;
  photos: string[];
  views: string[];
  intro: boolean;
  style: string | null;
  engraving: string | null;
}
export interface PrintReport {
  limit: number;
  dimensions: number[];
  watertight: boolean;
  solid: boolean;
  opened: number;
  nonmanifold: number;
  bodies: number;
  crossings: number | null;
  flat: boolean;
  contact: number;
  overhang: number;
  blocked: boolean;
  samples: number;
  valid: number;
  thin: number;
  minimum: number | null;
  percent: number | null;
  markers: number[][];
  changed: number;
  before?: number;
}
export interface History {
  sticker?: import("./qr-stock").Sticker | null;
  usage?: import("./ai-usage").Usage[];
  policy?: { rounds: number; tokens: number };
  inspectionReady?: boolean;
  nodeConfigured?: boolean;
  stations?: string[];
  printJob?: {
    station: string;
    online: boolean;
    state: "review" | "rejected" | "assigned" | "claimed" | "returned" | "printing";
    note: string;
    updated: string;
  };
  vision?: boolean;
  original?: string | null;
  autoBase?: boolean;
  externalInput?: boolean;
  tasks?: {
    id: number;
    step: string;
    state: string;
    message: string;
    instruction: string;
    cut: number | null;
    refs?: string[];
    continuing?: boolean;
    rounds?: import("./ai-usage").Round[];
    bestRound?: number;
    tokenLimit?: number;
    roundLimit?: number;
    inspection?: "refine" | "check" | "slice" | "";
    report?: PrintReport;
    source?: string;
    updated: string;
    result: string;
    revision: number;
  }[];
  revision: number;
  grid: string | null;
  refined: string | null;
  refinedByNode?: boolean;
  slice: string | null;
  stage: string;
  people: number;
  created: string;
  style: string;
  engraving: string;
  paid: boolean;
  needsAddress: boolean;
  tracking: string;
  qr: boolean;
  space: "missing" | "deleted" | "open" | "draft" | "published";
  spaceDownloads: number;
  spaceLocked: boolean;
  confirmed: boolean;
  preview: string | null;
  model: string | null;
  white: string | null;
  directions: string[];
  size: (number | null)[];
  files: Material[];
  jobs: Job[];
  events: { action: string; created: string }[];
}
export type Item = {
  label: string;
  file?: Material;
  value?: string;
  composed?: boolean;
  report?: PrintReport;
};
export type Row = { title?: string; job?: Job; input: Item[]; output: Item[] };
export const sides: Record<string, string> = {
  front: "正面小图 · 仅核对",
  back: "背面",
  left: "左侧",
  right: "右侧",
  top: "顶部",
  bottom: "底部",
};
const labels: Record<string, string> = {
  photo: "定制原图",
  preview: "彩图",
  mono: "白模",
  model_grid: "六宫格",
  model_view: "切图",
  model: "模型",
  refine: "精修模型",
  slice: "切片文件",
  memory: "回忆素材",
  intro: "AI 片头",
  video: "回忆短片",
  html: "离线网页源码",
  audio: "音频",
  text: "文本",
};
const steps = [
  ["order", "下单与付款"],
  ["preview", "照片与造型"],
  ["mono", "白模生成"],
  ["model_grid", "多视图"],
  ["model", "建模与审核"],
  ["refine", "精修"],
  ["slice", "切片"],
  ["print", "打印"],
  ["quality", "质检与核码"],
  ["ship", "打包与发货"],
  ["receive", "收货与完成"],
] as const;
type Step = (typeof steps)[number][0];
const events: Record<string, string> = {
  confirm: "确认造型",
  approve: "审核通过",
  "approve-refine": "精修通过",
  "approve-slice": "切片通过",
  "reject-slice": "切片驳回",
  "dispatch-print": "节点派单",
  "return-print": "退回待分派",
  "claim-print": "现场已领取",
  print: "开打",
  finish: "打印完成",
  clear: "清床",
  reprint: "重打",
  "bind-qr": "质检通过并核码",
  ship: "已发货",
  receive: "已收货",
  complete: "已完成",
};
export const time = (v: string) =>
  new Date(v).toLocaleString("zh-CN", {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
const text = (label: string, value: string): Item => ({ label, value });
const style = (s: string | null) =>
  s === "clay" ? "黏土" : s === "chibi" ? "Q 版" : "未选择";

export function materialFlow(d: History) {
  const files = new Map(d.files.map((f) => [f.key, f]));
  const byKind = (...kinds: string[]) =>
    d.files.filter((f) => kinds.includes(f.kind));
  const jobs = (kind: Kind) => d.jobs.filter((j) => j.kind === kind);
  const versions = byKind("preview");
  function name(f: Material) {
    if (f.side)
      return sides[f.side] + (f.storage === "pending_s3" ? " · 待同步" : "");
    if (f.kind === "preview")
      return (
        "彩图 V" +
        (versions.indexOf(f) + 1) +
        (f.key === d.preview ? (d.confirmed ? " · 已确认" : " · 当前") : "")
      );
    const active: Record<string, string | null> = {
      model: d.model,
      model_grid: d.grid,
      refine: d.refined,
      slice: d.slice,
    };
    if (f.kind in active)
      return (f.key === active[f.kind] ? "当前" : "历史") + labels[f.kind];
    return labels[f.kind] || f.kind;
  }
  function pick(key: string | null, label?: string, composed = false): Item[] {
    const f = key && files.get(key);
    const report =
      f && f.kind === "refine"
        ? d.tasks?.find(
            (t) =>
              t.report &&
              (t.inspection === "refine" ? t.result === key : t.source === key),
          )?.report
        : undefined;
    return f ? [{ file: f, label: label || name(f), composed, report }] : [];
  }
  const gallery = (list: Material[]) => list.flatMap((f) => pick(f.key));
  const log = (...actions: string[]) =>
    d.events
      .filter((e) => actions.includes(e.action))
      .map((e) => text(events[e.action], time(e.created)));
  const mono = jobs("mono")
    .filter((j) => j.preview === d.preview)
    .at(-1);
  const white = d.white || mono?.result || null;
  const latestBuild = d.jobs
    .filter((j) => j.kind === "model_grid" || j.kind === "model")
    .at(-1);
  const multi =
    !!d.directions?.length ||
    (d.stage === "modeling" && latestBuild?.kind === "model_grid");
  const modeling: Step =
    !white && mono && mono.state !== "done"
      ? "mono"
      : latestBuild?.kind === "model_grid" || (multi && !latestBuild)
        ? "model_grid"
        : "model";
  const stages: Record<string, Step> = {
    pending: "order",
    paid: d.needsAddress ? "order" : "preview",
    paused: d.needsAddress ? "order" : "preview",
    drawing: "preview",
    preview: "preview",
    modeling,
    model_failed: modeling,
    review: "model",
    refine_review: "refine",
    slice_review: "slice",
    refining: "refine",
    slicing: "slice",
    queued: "print",
    printing: "print",
    clear_bed: "quality",
    quality: "quality",
    packing: "ship",
    shipped: "receive",
    received: "receive",
    completed: "receive",
    expired: "order",
    refunded: "order",
    refund_review: "order",
  };
  const stopped = ["expired", "refunded", "refund_review"].includes(d.stage);
  const current = stages[d.stage] || "order";
  const at = steps.findIndex(([key]) => key === current);
  const done = d.stage === "completed";
  const hold =
    stopped ||
    d.needsAddress ||
    d.stage === "model_failed" ||
    d.stage === "paused";
  const rows: Record<Step, Row[]> = {
    order: [],
    preview: [],
    mono: [],
    model_grid: [],
    model: [],
    refine: [],
    slice: [],
    print: [],
    quality: [],
    ship: [],
    receive: [],
  };
  const spec =
    d.people +
    " 人款" +
    (d.size.every(Boolean)
      ? " · 高 " +
        d.size[0] +
        " mm · 底座 " +
        d.size[1] +
        " × " +
        d.size[2] +
        " mm"
      : "");
  rows.order.push({
    input: [text("商品规格", spec), text("下单", time(d.created))],
    output: [
      text(
        "付款",
        d.stage === "refunded"
          ? "已退款"
          : d.stage === "refund_review"
            ? "退款审核中"
            : d.paid
              ? "已入账"
              : d.stage === "expired"
                ? "订单已关闭"
                : "等待付款",
      ),
      ...(d.needsAddress ? [text("收件地址", "待补填")] : []),
    ],
  });
  const linked = new Set<string>();
  const tiles = byKind("model_view").sort(
    (a, b) =>
      Object.keys(sides).indexOf(a.side || "") -
      Object.keys(sides).indexOf(b.side || ""),
  );
  for (const j of d.jobs) {
    if (j.kind === "video") continue;
    const row: Row = {
      job: j,
      input: [],
      output: pick(j.result, undefined, j.kind === "preview"),
    };
    if (j.result) linked.add(j.result);
    switch (j.kind) {
      case "preview":
        row.input = [
          text("风格", style(j.style)),
          text("刻字", j.engraving || "无"),
          ...j.photos.flatMap((k, i) => pick(k, "原图 " + (i + 1))),
        ];
        break;
      case "mono":
        row.input = pick(j.preview, undefined, true);
        if (j.result === white && white)
          row.output = pick(
            white,
            d.confirmed ? "正面白模 · 已选版本" : "正面白模",
          );
        break;
      case "model_grid":
      case "model":
        row.input = [
          ...pick(white, "正面 · 原尺寸白模"),
          ...j.views.flatMap((k) => pick(k)),
        ];
        if (j.kind === "model_grid" && j.result)
          row.output.push(
            ...gallery(
              tiles.filter((f) =>
                f.source ? f.source === j.result : j.result === d.grid,
              ),
            ),
          );
        break;
    }
    j.photos.forEach((k) => linked.add(k));
    rows[j.kind].push(row);
  }
  // Keep legacy outputs and unused uploads visible without inventing job links.
  function remaining(step: Step, inputs: string[], outputs: string[]) {
    const unused = (names: string[]) =>
      byKind(...names).filter((f) => !linked.has(f.key));
    const input = gallery(unused(inputs)),
      output = gallery(unused(outputs));
    if (input.length || output.length)
      rows[step].push({ title: "其他已存物料", input, output });
  }
  remaining("preview", ["photo"], ["preview"]);
  remaining("mono", [], ["mono"]);
  remaining(
    "model_grid",
    [],
    jobs("model_grid").some((j) => j.result)
      ? ["model_grid"]
      : ["model_grid", "model_view"],
  );
  for (const f of byKind("model")) {
    if (linked.has(f.key)) continue;
    const origin = f.source ? "手动上传" : "已存模型";
    const row = {
      title:
        (f.key === d.model ? "" : "历史版本 · ") +
        origin +
        " · " +
        time(f.created),
      input: pick(f.source || null),
      output: pick(f.key),
    };
    if (f.key === d.model) rows.model.unshift(row);
    else rows.model.push(row);
  }
  if (d.confirmed)
    rows.preview.push({
      input: [text("定稿", style(d.style) + " · " + (d.engraving || "无刻字"))],
      output: [...pick(d.preview, undefined, true), ...log("confirm")],
    });
  const approved = log("approve");
  if (approved.length)
    rows.model.push({ input: pick(d.model), output: approved });
  rows.refine.push({
    input: pick(d.files.find((f) => f.key === d.refined)?.source || d.model),
    output: [...pick(d.refined), ...log("approve-refine")],
  });
  rows.slice.push({
    input: pick(d.refined),
    output: [...pick(d.slice), ...log("approve-slice", "reject-slice")],
  });
  for (const f of byKind("refine", "slice")) {
    if (f.key === d.refined || f.key === d.slice) continue;
    rows[f.kind === "slice" ? "slice" : "refine"].push({
      title: "历史版本 · " + time(f.created),
      input: pick(f.source || null),
      output: pick(f.key),
    });
  }
  rows.print.push({
    input: [
      ...pick(d.slice),
      ...(d.confirmed
        ? [text("打印规格", spec), text("底座刻字", d.engraving || "无")]
        : []),
    ],
    output: log("dispatch-print", "claim-print", "return-print", "print", "finish", "reprint"),
  });
  const qr: Item[] = d.qr && (!d.sticker || d.sticker.batch < 0 || ["shipped","received","completed"].includes(d.stage))
    ? [{ label: "底座二维码", file: { key: "qr", kind: "qr", created: "" } }]
    : [];
  rows.quality.push({
    input: [...log("clear"), ...(d.sticker ? [text("贴片编号", "A" + String(d.sticker.id).padStart(6,"0") + " · " + (d.sticker.location || d.sticker.eta || (d.sticker.batch < 0 ? "历史码" : "待入库")))] : [])],
    output: [...log("bind-qr"), ...qr],
  });
  rows.ship.push({
    input: qr,
    output: [
      ...(d.tracking ? [text("物流单号", d.tracking)] : []),
      ...log("ship"),
    ],
  });
  rows.receive.push({
    input: d.tracking ? [text("物流单号", d.tracking)] : [],
    output: log("receive", "complete"),
  });
  return steps.map(([key, title], i) => {
    const skip = key === "model_grid" && !multi && d.confirmed;
    const active = key === current;
    const complete = !skip && !stopped && (i < at || done);
    const whiteStatus =
      key === "mono" && !stopped && !active && !complete && mono
        ? (
            {
              done: "已生成",
              failed: "生成失败",
              running: "生成中",
              queued: "排队中",
            } as Record<string, string>
          )[mono.state]
        : "";
    const waiting = rows[key].some(
      (row) => row.job?.state === "queued" && row.job.retryAt,
    );
    const actionable = rows[key].some((row) => row.job?.retryMode);
    const state = waiting
      ? "待重试"
      : actionable
        ? "可重试"
        : skip
            ? "单图跳过"
            : complete
              ? "已完成"
              : active
                ? hold
                  ? "需关注"
                  : "当前"
                : stopped
                  ? "已停止"
                  : whiteStatus || "待进行";
    return {
      key,
      title,
      active,
      complete,
      state,
      rows: rows[key],
      hold: actionable || (active && hold),
      skip,
    };
  });
}

export function spaceMaterials(data: History) {
  const files = data.files.filter((f) =>
    ["memory", "intro", "audio", "text", "video", "html"].includes(f.kind),
  );
  const clips = files.filter((file) => file.kind === "video");
  const clipLabels = new Map(clips.map((file, index) => [
    file.key,
    (file.published ? "已发布短片" : file.draft ? "当前草稿" : "历史短片") + " V" + (index + 1),
  ]));
  const items = new Map<string, Item>();
  for (const file of files) {
    const clip = file.kind === "html" && clipLabels.get(file.key.replace(/\.html$/, ".mp4"));
    const label = clip ? clip + " · HTML" : clipLabels.get(file.key) || labels[file.kind];
    items.set(file.key, {file, label});
  }
  const group = (...kinds: string[]) =>
    files.filter((file) => kinds.includes(file.kind)).map((file) => items.get(file.key)!);
  const outputs = group("video", "html").reverse();
  const sources = group("memory", "audio", "text", "intro");
  const jobs: Row[] = data.jobs.filter((job) => job.kind === "video").reverse().map((job) => {
    const input: Item[] = job.photos.flatMap((key, i) => {
      const item = items.get(key);
      return item ? [{ ...item, label: "照片 " + (i + 1) }] : [];
    });
    if (job.intro) input.push(...group("intro"));
    const output = job.result ? [job.result, job.result.replace(/\.mp4$/, ".html")]
      .flatMap((key) => items.get(key) || []) : [];
    return { job, input, output };
  });
  return { outputs, sources, jobs };
}
