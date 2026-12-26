import {
  external,
  materialLink,
  externalBlob,
  modelBlob,
  ModelReadError,
  type ModelProgress,
  uploadProduction,
} from "./external-media";
import {
  type ReactNode,
  lazy,
  Suspense,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useId,
} from "react";
import {
  ArrowDown,
  ArrowRight,
  Box,
  Check,
  ChevronRight,
  SlidersHorizontal,
  ListChecks,
  Download,
  FolderOpen,
  Images,
  LocateFixed,
  Maximize2,
  Play,
  RefreshCw,
  X,
} from "lucide-react";
import {
  materialFlow,
  spaceMaterials,
  time,
  type History,
  type Job,
  type Item,
  type Row,
  type Material,
} from "./material-flow";
import { OrderUsage, StepUsage, RoundList } from "./ai-usage";
import { InspectionReport } from "./inspection-report";
import { Status } from "./workspace";
import "./materials.css";
import { StickerCheck } from "./qr-stock";

const ModelPreview = lazy(() => import("./model-preview"));
type Props = {
  id: string;
  revision: unknown;
  stepTools: (step: string, d: History) => ReactNode;
  notice: string;
  refresh: () => Promise<void>;
  api: (
    path: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<Response>;
  asset: (path: string, name: string) => Promise<boolean>;
  close: () => void;
};
type Tools = Pick<Props, "id" | "api" | "asset">;
const base = (id: string) =>
  "admin/orders/" + encodeURIComponent(id) + "/materials";
function ModelDownload({ progress }: { progress?: ModelProgress }) {
  const { received = 0, total = 0, seconds } = progress || {};
  const percent = total ? Math.min(99, Math.floor(100 * received / total)) : undefined;
  const mib = (bytes: number) => (bytes / 1048576).toFixed(1);
  const eta = seconds
    ? (seconds >= 60 ? Math.floor(seconds / 60) + " 分 " : "") +
      (seconds % 60 ? seconds % 60 + " 秒" : "")
    : "";
  return (
    <div className="model-download">
      <div>
        <strong>{progress ? "正在下载模型" : "正在获取模型链接…"}</strong>
        {percent !== undefined && <strong>{percent}%</strong>}
      </div>
      <progress aria-label="模型下载进度" max={100} value={percent} />
      <div>
        <small>
          {progress && (mib(received) + (total ? " / " + mib(total) : "") + " MiB")}
        </small>
        <small>{eta ? "预计剩余 " + eta : total ? "正在估算剩余时间…" : ""}</small>
      </div>
    </div>
  );
}

function Media({
  item,
  tools,
}: {
  item: Item & { file: Material };
  tools: Tools;
}) {
  const { id, api, asset } = tools;
  const { key, kind, created } = item.file;
  const pop = useId();
  const card = useRef<HTMLDivElement>(null);
  const [load, start] = useState(false);
  const [attempt, retry] = useState(0);
  const [failed, fail] = useState(false);
  const [modelError, setModelError] = useState<ModelReadError>();
  const [progress, setProgress] = useState<ModelProgress>();
  const [downloading, busy] = useState(false);
  const [downloadError, warn] = useState(false);
  const [data, set] = useState<{ url?: string; text?: string; model?: Blob }>();
  const qr = kind === "qr",
    model = kind === "model" || kind === "refine",
    audio = /\.(ogg|mp3|wav|m4a)$/.test(key),
    video = /\.(mp4|webm)$/.test(key),
    text = /\.(html|txt|json)$/.test(key);
  const image = kind !== "slice" && !model && !audio && !video && !text;
  const source = qr ? "qr/" + id : base(id) + "/" + key;
  const path = source + (item.composed ? "?view=color&art=1" : "");
  useEffect(() => {
    if (!image || load) return;
    const node = card.current!;
    const observer = new IntersectionObserver(
      ([entry]) => {
        if (entry.isIntersecting) start(true);
      },
      { root: node.closest(".mat-scroll"), rootMargin: "180px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [load, image]);
  useEffect(() => {
    if (!load) return;
    const c = new AbortController();
    let url = "";
    fail(false);
    set(undefined);
    setProgress(undefined);
    setModelError(undefined);
    warn(false);
    api(external(path), undefined, c.signal)
      .then(async (r) => {
        if (model) {
          const blob = await modelBlob(r, c.signal, setProgress);
          if (!c.signal.aborted) set({ model: blob });
          return;
        }
        const link = await materialLink(r);
        if (c.signal.aborted) return;
        if (link && !text) {
          set({ url: link });
          return;
        }
        const blob = link ? await externalBlob(link, c.signal) : await r.blob();
        if (text)
          return blob
            .slice(0, 65536)
            .text()
            .then((t) => {
              if (!c.signal.aborted)
                set({
                  text: t + (blob.size > 65536 ? "\n…仅预览前 64 KB" : ""),
                });
            });
        if (c.signal.aborted) return;
        url = URL.createObjectURL(blob);
        set({ url });
      })
      .catch((error) => {
        if (c.signal.aborted) return;
        if (model) {
          const status = error?.status;
          setModelError(
            error instanceof ModelReadError
              ? error
              : new ModelReadError("获取模型外链失败" +
                  (typeof status === "number" ? "（HTTP " + status + "）" : "") +
                  "，请检查访问权限和 S3C 存储配置。"),
          );
        }
        fail(true);
      });
    return () => {
      c.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [load, api, path, attempt, model, text, item.file.storage]);
  async function save() {
    busy(true);
    const count = ["memory", "video", "html"].includes(kind);
    const ok = await asset(
      count ? "downloads/" + key : source,
      qr ? id + ".png" : kind + "-" + key,
    );
    warn(!ok);
    busy(false);
  }
  const playProps = {
    src: data?.url,
    controls: true,
    controlsList: "nodownload",
    onError: () => fail(true),
    "aria-label": item.label,
  };
  return (
    <div ref={card} className={"mat-file " + (!image ? "wide" : "")}>
      <div className="mat-frame">
        {kind === "slice" ? (
          <span>
            {key.split(".").pop()?.toUpperCase()} · 下载后在工作站检查
          </span>
        ) : modelError ? (
          <div className="model-error">
            <span role="alert">{modelError.message}</span>
            <button onClick={() => retry((n) => n + 1)}>重新获取并预览</button>
            <button
              disabled={downloading}
              onClick={() => {
                if (!modelError.openOriginal?.()) void save();
              }}
            >
              <Download size={15} />直接下载原件
            </button>
          </div>
        ) : failed ? (
          <>
            <button onClick={() => retry((n) => n + 1)}>加载失败 · 重试</button>
            {text && (
              <button onClick={save} disabled={downloading}>
                打开外链或下载
              </button>
            )}
          </>
        ) : !load && !image ? (
          <button onClick={() => start(true)}>
            {model ? (
              <Box size={17} />
            ) : text ? (
              <FolderOpen size={16} />
            ) : (
              <Play size={16} />
            )}
            {model
              ? "查看 " + key.split(".").pop()?.toUpperCase()
              : text
                ? "查看文本"
                : audio
                  ? "播放音频"
                  : "播放视频"}
          </button>
        ) : !data && model ? (
          <ModelDownload progress={progress} />
        ) : !data ? (
          <small>加载中…</small>
        ) : data.model ? (
          <Suspense fallback="加载查看器…">
            <ModelPreview
              file={data.model}
              glb={key.endsWith(".glb")}
              report={item.report}
            />
          </Suspense>
        ) : text ? (
          <pre>{data.text || "空文件"}</pre>
        ) : video ? (
          <video playsInline {...playProps} />
        ) : audio ? (
          <audio {...playProps} />
        ) : (
          <>
            <button
              className="mat-thumb"
              popoverTarget={pop}
              aria-label={"放大" + item.label}
            >
              <img src={data.url} alt={item.label} onError={() => fail(true)} />
              <Maximize2 size={15} />
            </button>
            <div className="mat-zoom" popover="auto" id={pop}>
              <button
                popoverTarget={pop}
                popoverTargetAction="hide"
                aria-label="收起大图"
              >
                <X />
              </button>
              <img alt={item.label} src={data.url} />
            </div>
          </>
        )}
      </div>
      <div className="mat-caption">
        <div>
          {item.label}
          {item.file.storage === "pending_s3" && <small>正在转存 S3C</small>}
          {created && <small>{time(created)}</small>}
        </div>
        <button
          className="link"
          disabled={downloading}
          aria-label={"下载" + item.label}
          title="下载原件"
          onClick={save}
        >
          <Download size={15} />
        </button>
      </div>
      {downloadError && <span role="alert">下载失败，请重试</span>}
    </div>
  );
}

function Items({
  items,
  tools,
  empty,
}: {
  items: Item[];
  tools: Tools;
  empty: string;
}) {
  return (
    <div className="mat-gallery">
      {!items.length ? (
        <small>{empty}</small>
      ) : (
        items.map((it, n) =>
          it.file ? (
            <Media
              key={it.file.key + n}
              tools={tools}
              item={{ ...it, file: it.file }}
            />
          ) : (
            <div className="mat-text" key={n}>
              <small>{it.label}</small>
              {it.value}
            </div>
          ),
        )
      )}
    </div>
  );
}
const kinds: Record<string, string> = {
  preview: "生成彩图",
  mono: "生成白模",
  model_grid: "生成六宫格",
  model: "生成模型",
  video: "短片合成",
};
function JobRetry({
  job,
  tools,
  refresh,
}: {
  job: Job;
  tools: Tools;
  refresh: Props["refresh"];
}) {
  const [busy, submit] = useState(false);
  const [message, report] = useState("");
  async function retry() {
    if (busy || !job.retryMode) return;
    const note =
      job.retryMode === "resume"
        ? "继续查询已保存的上游任务，复用原任务编号。"
        : "将按原素材和设置重新提交一次，可能产生费用。请先确认上游未在处理该任务。";
    if (!confirm("手动重试" + kinds[job.kind] + " #" + job.id + "？\n" + note))
      return;
    submit(true);
    report("");
    try {
      const res = await tools.api(
        "admin/orders/" +
          encodeURIComponent(tools.id) +
          "/jobs/" +
          job.id +
          "/retry",
        {},
      );
      const next = await res.json();
      report("已创建手动重试 #" + next.id);
      await refresh();
    } catch (err) {
      report(err instanceof Error ? err.message : "提交失败，请刷新后重试");
      submit(false);
    }
  }
  return (
    <>
      {job.retryOf && (
        <span className="mat-retry-info">手动重试自 #{job.retryOf}</span>
      )}
      {job.retries > 0 && (
        <span className="mat-retry-info">
          {job.state === "failed" && job.retries === 3
            ? "自动重试已用完 · "
            : "自动重试 "}
          {job.retries}/3
          {job.retryAt && " · 预计 " + time(job.retryAt)}
        </span>
      )}
      {job.retryMode && (
        <button disabled={busy} className="primary" onClick={retry}>
          <RefreshCw size={14} />
          {busy
            ? "已提交"
            : job.retryMode === "resume"
              ? "手动重试 · 续查原任务"
              : "手动重试"}
        </button>
      )}
      {message && <span role={busy ? "status" : "alert"}>{message}</span>}
    </>
  );
}
function MaterialPair({
  input,
  output,
  job,
  tools,
}: Pick<Row, "input" | "output" | "job"> & { tools: Tools }) {
  return (
    <div className="mat-pair">
      <div>
        <div className="mat-label">输入</div>
        <Items items={input} tools={tools} empty="暂无输入记录" />
      </div>
      <ArrowRight size={17} />
      <ArrowDown size={17} />
      <div>
        <div className="mat-label">输出</div>
        <Items
          items={output}
          tools={tools}
          empty={
            job?.state === "failed"
              ? job.modelReady
                ? "模型已生成，文件未保存"
                : "生成失败，未产出文件"
              : job?.state === "done"
                ? "未记录对应文件"
                : "暂无输出记录"
          }
        />
      </div>
    </div>
  );
}
export function TaskMaterials({
  id,
  jobID,
  api,
  asset,
}: Tools & { jobID: number }) {
  const [row, set] = useState<Row | null>();
  useEffect(() => {
    const c = new AbortController();
    set(undefined);
    api(base(id), undefined, c.signal)
      .then((r) => r.json())
      .then((history) => {
        const found = [...materialFlow(history).flatMap((s) => s.rows), ...spaceMaterials(history).jobs]
          .find((row) => row.job?.id === jobID);
        if (!c.signal.aborted) set(found ?? null);
      })
      .catch(() => {
        if (!c.signal.aborted) set(null);
      });
    return () => c.abort();
  }, [id, jobID, api]);
  return row ? (
    <MaterialPair {...row} tools={{ id, api, asset }} />
  ) : (
    <p>{row === null ? "该任务暂无可访问的物料。" : "正在读取任务物料…"}</p>
  );
}
function StepRow({
  row,
  tools,
  refresh,
}: {
  row: Row;
  tools: Tools;
  refresh: Props["refresh"];
}) {
  const { title, job, input, output } = row;
  const [open, toggle] = useState(false);
  const failed = job?.state === "failed";
  const controls = job && (
    <div className="mat-links">
      <a href={"#jobs/" + job.id} aria-label={"AI 任务 #" + job.id}>
        <ListChecks size={15} />
        <span>AI 任务</span>
      </a>
      <a
        href={"#settings/" + job.kind + "/" + job.id}
        aria-label={"AI 设置 #" + job.id}
      >
        <SlidersHorizontal size={14} />
        <span>AI 设置</span>
      </a>
    </div>
  );
  return (
    <div className={"mat-row" + (failed ? " mat-failed" : "")}>
      {job ? (
        <div className="mat-job">
          {failed ? (
            <button
              className="mat-toggle"
              aria-expanded={open}
              onClick={() => toggle(!open)}
            >
              <ChevronRight size={15} />
              <b>
                {kinds[job.kind]} #{job.id}
              </b>
              <span>第{(job.retries || 0) + 1}次失败</span>
              <small>{time(job.updated)}</small>
            </button>
          ) : (
            <>
              <b>
                {kinds[job.kind]} #{job.id}
              </b>
              <Status
                transfer={job.modelReady ? job.state : undefined}
                stage={
                  job.retryAt
                    ? "retry_wait"
                    : job.state === "queued"
                      ? "queued_job"
                      : job.state
                }
              />
              <small>{time(job.updated)}</small>
              <JobRetry job={job} tools={tools} refresh={refresh} />
            </>
          )}
          {controls}
        </div>
      ) : (
        title && <b>{title}</b>
      )}
      {(!failed || open) && (
        <>
          {failed && (
            <>
              <div className="mat-job">
                <Status
                  stage="failed"
                  transfer={job.modelReady ? job.state : undefined}
                />
                <JobRetry job={job} tools={tools} refresh={refresh} />
              </div>
              <p className="warning">{job.failure || "该任务执行失败"}</p>
            </>
          )}
          {job?.failure && !failed && job.retries > 0 && (
            <p>上次失败 · {job.failure}</p>
          )}
          <MaterialPair input={input} output={output} job={job} tools={tools} />
        </>
      )}
    </div>
  );
}
type WorkAction =
  | "model_grid"
  | "model"
  | "approve-refine"
  | "approve-slice"
  | "approve"
  | "refine"
  | "slice"
  | "print"
  | "reprint"
  | "finish"
  | "clear";
const workMessages: Record<WorkAction, string> = {
  model_grid:
    "按当前 AI 预设重新生成六宫格，成功后自动重新建模。原模型、审核及后续生产结果将失效。两项任务可能产生费用。",
  model:
    "按当前 AI 预设重新建模，可能产生费用。成功后需重新审核、精修、切片、打印和质检。",
  "approve-refine":
    "已核对模型闭合、尺寸、字样和二维码槽，确认将当前版本交付切片？",
  "approve-slice":
    "已在 Studio 核实当前切片、耗材、支撑和打印机配置，允许现场打印？",
  approve: "已检查当前模型，确认通过审核并交付精修？",
  refine: "确认精修文件来自当前审核通过的模型？保存后需重新切片、打印和质检。",
  slice: "确认切片文件来自当前精修模型？保存后需重新打印和质检。",
  print: "已核对当前切片并在现场开始打印？此操作只登记进度。",
  reprint:
    "确认设备已停机且已人工清床？当前打印及质检结果将失效，订单将回到待打印。此操作不会控制设备。",
  finish: "现场打印已完成，准备清床？",
  clear: "已取下成品并完成人工清床？",
};
const referenceNames: Record<string, string> = {
  preview: "确认彩图",
  mono: "白模图",
  model_grid: "六视图",
  photo: "真人原图",
};
function Timeline({
  data,
  tools,
  refresh,
}: {
  data: History;
  tools: Props;
  refresh: Props["refresh"];
}) {
  const flow = useMemo(() => materialFlow(data), [data]);
  const current = flow.find((s) => s.active)!;
  const model = data.jobs.filter((j) => j.kind === "model").at(-1);
  const transfer = model?.modelReady ? model.state : undefined;
  const [visible, show] = useState<string>(current.key);
  const [working, setWorking] = useState("");
  const [problem, setProblem] = useState("");
  const { stage, revision, printJob } = data;
  const [station, setStation] = useState("");
  useEffect(() => setStation(""), [tools.id, revision]);
  const stations = (data.stations || []).filter(
    (name) => name !== printJob?.station || printJob?.state === "returned",
  );
  async function assignStation() {
    if (!station || working || !confirm(
      "确认现场尚未开打、原节点已停止操作？将当前切片派给 PC-" +
        station + "，原节点不能再操作此任务。"
    )) return;
    setWorking("正在派单…");
    setProblem("");
    try {
      await tools.api("admin/orders/" + encodeURIComponent(tools.id) + "/print-station", {
        revision, key: data.slice, station, confirmed: true,
      });
      await refresh();
    } catch (error) {
      setProblem(error instanceof Error ? error.message : "派单失败");
    } finally {
      setWorking("");
    }
  }
  async function run(action: WorkAction, file?: File) {
    const message =
      file && action === "model"
        ? "将此文件作为建模输出并重新审核？保存成功后，原模型和后续精修、切片、打印及质检结果仅供追溯。"
        : workMessages[action];
    if (working || !confirm((file ? file.name + "\n" : "") + message)) return;
    const path = "orders/" + encodeURIComponent(tools.id) + "/";
    setProblem("");
    setWorking("正在提交…");
    try {
      if (file) {
        await uploadProduction(
          tools.api,
          "admin/" + path + "production/" + action,
          revision,
          file,
          setWorking,
        );
      } else if (action === "model_grid" || action === "model") {
        await tools.api("admin/" + path + "redo/" + action, { revision });
      } else {
        await tools.api(path + action, {
          revision,
          bedCleared: action === "reprint",
        });
      }
      await refresh();
    } catch (e) {
      setProblem(e instanceof Error ? e.message : "提交失败，请刷新后重试");
    } finally {
      setWorking("");
    }
  }
  const task = data.tasks?.find(
    (t) => t.revision === revision && ["queued", "running"].includes(t.state),
  );
  const [notes, setNotes] = useState<Record<string, string>>({});
  const note = (step: string) =>
    notes[step] ?? data.tasks?.find((t) => t.step === step)?.instruction ?? "";
  const [selection, setSelection] = useState<Record<string, boolean>>({});
  const [input, chooseInput] = useState<"model" | "refined">();
  const [keepBase, setKeepBase] = useState(true);
  useEffect(() => {
    setSelection({});
    chooseInput(undefined);
    setKeepBase(true);
  }, [tools.id, revision]);
  const available = Object.entries({
    preview: data.preview,
    mono: data.white,
    model_grid: data.grid,
    photo: data.original,
  })
    .filter(
      ([role, key]) =>
        data.confirmed &&
        key &&
        data.files.some(
          (f) => f.key === key && (role === "photo" || f.storage === "s3"),
        ),
    )
    .map(([role]) => role);
  const refs = available.filter(
    (role) => selection[role] ?? ["preview", "mono"].includes(role),
  );
  const fromPC = data.refinedByNode ?? data.tasks?.some(
    (t) => t.step === "refine" && t.state === "done" && t.result === data.refined,
  );
  const refinedLabel = "当前精修成果（" + (fromPC ? "PC 回传" : "手动上传") +
    " · " + data.refined?.split(".").pop()?.toUpperCase() + "）";
  const useRefined = !!data.refined && (input ? input === "refined" : !fromPC);
  const canKeepBase = useRefined && !!fromPC && refs.length > 0;
  const continuing = canKeepBase && keepBase;
  const blocked =
    !!data.refined &&
    !!data.tasks?.find(
      (t) =>
        t.report &&
        (t.inspection === "refine"
          ? t.result === data.refined
          : t.source === data.refined),
    )?.report?.blocked;
  async function dispatch(step: string, checkOnly = false) {
    const refine = !checkOnly && step === "refine";
    const visual = refine && refs.length > 0;
    const sourceNotice = refine
      ? "精修输入为" + (useRefined ? refinedLabel : "建模结果") +
        (continuing ? "，保留底座外形和刻字，旧圆槽将补切为方槽。" : "，将自动识别并重做底座。") + "\n"
      : "";
    const instruction = step === "cancel" || checkOnly ? "" : note(step).trim();
    if (step === "cancel") {
      if (
        !confirm("取消任务？PC 正在执行的操作可能继续，但返回结果将不再接收。")
      )
        return;
    } else {
      if (
        !confirm(
          sourceNotice + (checkOnly
            ? "由 PC 复查当前精修件的壁厚、水密性、非流形边和底面接触等？只生成检测报告，不调用 AI，不改动模型或重置后续工序。若发现阻断问题，需处理后才能通过审核或开打。"
            : visual
              ? "确认将" +
                refs.map((r) => referenceNames[r]).join("、") +
                "和模型渲染图发送给 PC 配置的视觉 AI？" +
                (refs.includes("photo") ? "请确认已获真人照片使用授权。" : "") +
                "最多调整 " +
                (data.policy?.rounds || 10) +
                " 轮，每轮可能多次调用 AI，按实际使用计费。成果回传后需重新审核并重做后续步骤。"
              : "确认交给 PC 处理？将调用节点 AI，新文件保存后需重新审核并重做后续步骤。"),
        )
      )
        return;
    }
    setWorking("正在提交…");
    setProblem("");
    try {
      await tools.api(
        "admin/orders/" + encodeURIComponent(tools.id) + "/node/" + step,
        {
          revision,
          instruction,
          inspection: checkOnly ? "check" : step === "cancel" ? "" : step,
          ...(refine ? { input: useRefined ? "refined" : "model" } : {}),
          ...(visual ? { refs, continuing } : {}),
        },
      );
      await refresh();
    } catch (e) {
      setProblem(e instanceof Error ? e.message : "派单失败");
    } finally {
      setWorking("");
    }
  }
  function upload(step: "model" | "refine" | "slice", existing: string | null) {
    const refine = step === "refine";
    const accept = step === "slice" ? ".3mf,.gcode" : ".glb,.stl";
    const inputId = "work-" + step;
    return (
      <>
        <input
          hidden
          key={revision}
          id={inputId}
          type="file"
          accept={accept}
          disabled={!!working}
          onChange={(e) => {
            const file = e.target.files?.[0];
            e.target.value = "";
            if (file) void run(step, file);
          }}
        />
        <button
          className={
            existing || (step !== "model" && data.nodeConfigured)
              ? ""
              : "primary"
          }
          disabled={!!working}
          onClick={() => document.getElementById(inputId)?.click()}
        >
          {step === "model"
            ? "上传模型"
            : refine
              ? existing
                ? "重新精修"
                : "上传精修模型"
              : existing
                ? "重新切片"
                : "上传切片"}
        </button>
        <small>
          {step !== "slice" ? "GLB / STL" : "已切片的 3MF / G-code"} · 最大 256
          MiB
        </small>
      </>
    );
  }
  function workButtons(step: string) {
    if (printJob?.state === "claimed" && stage === "queued") return null;
    if (task)
      return task.step === step ? (
        <button disabled={!!working} onClick={() => dispatch("cancel")}>
          取消任务
        </button>
      ) : null;
    const button = (action: WorkAction, label: string, primary = false) => (
      <button
        type="button"
        disabled={
          !!working ||
          (blocked &&
            ["approve-refine", "approve-slice", "print"].includes(action))
        }
        className={primary ? "primary" : ""}
        onClick={() => run(action)}
      >
        {label}
      </button>
    );
    const activeBed = stage === "printing" || stage === "clear_bed";
    if (step === "print") {
      if (stage === "queued") return printJob ? null : button("print", "登记开打", true);
      if (activeBed || ["quality", "packing"].includes(stage))
        return (
          <>
            {stage === "printing" && button("finish", "打印完成", true)}
            {stage === "clear_bed" && button("clear", "已人工清床", true)}
            {button("reprint", "重新打印")}
            {activeBed && (
              <small>如需回到前序，先现场停机清床，再点重新打印。</small>
            )}
          </>
        );
    }
    if (
      ![
        "model_failed",
        "review",
        "refine_review",
        "slice_review",
        "refining",
        "slicing",
        "queued",
        "quality",
        "packing",
      ].includes(stage)
    )
      return null;
    if (step === "model_grid" && data.confirmed && data.white)
      return button("model_grid", "重做多视图");
    if (step === "model")
      return (
        <>
          {stage === "review" &&
            data.model &&
            button("approve", "审核通过", true)}
          {data.confirmed && data.white && button("model", "重新建模")}
          {data.confirmed && upload("model", data.model)}
        </>
      );
    if (!data.model || stage === "model_failed" || stage === "review")
      return null;
    if (step !== "refine" && step !== "slice") return null;
    const refine = step === "refine";
    if (!refine && stage === "refine_review")
      return <small>等待精修审核通过</small>;
    if (!refine && !data.refined)
      return stage !== "refining" ? (
        <small>旧订单需先上传精修模型，才能重新切片。</small>
      ) : null;
    const existing = refine ? data.refined : data.slice;
    return (
      <>
        {refine &&
          stage === "refine_review" &&
          button("approve-refine", "精修审核通过", true)}
        {!refine && !printJob &&
          stage === "slice_review" &&
          button("approve-slice", "切片审核通过", true)}
        {refine && existing && data.nodeConfigured && (
          <button
            title="用 PC 复查壁厚、水密性、非流形边和底面接触等。只生成报告，不调用 AI，不改模型。"
            disabled={!!working}
            onClick={() => dispatch("refine", true)}
          >
            仅检测当前模型
          </button>
        )}
        {upload(step, existing)}
      </>
    );
  }
  const scroll = useRef<HTMLDivElement>(null);
  const rail = useRef<HTMLElement>(null);
  function jump(key: string, animate = true) {
    const root = scroll.current!;
    const node = root.querySelector<HTMLElement>("#mat-" + key)!;
    const smooth =
      animate && !matchMedia("(prefers-reduced-motion: reduce)").matches;
    root.scrollTo({
      top: node.offsetTop - 12,
      behavior: smooth ? "smooth" : "instant",
    });
    show(key);
  }
  useLayoutEffect(() => {
    jump(current.key, false);
  }, [current.key]);
  useEffect(() => {
    const button = rail.current?.querySelector<HTMLElement>(
      '[aria-current="location"]',
    );
    button?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }, [visible]);
  function sync() {
    const root = scroll.current!;
    const section = [...root.querySelectorAll<HTMLElement>("section")]
      .reverse()
      .find((n) => n.offsetTop <= root.scrollTop + 36);
    if (section) show(section.id.slice(4));
  }
  return (
    <>
      <div className="mat-summary">
        <Status stage={data.stage} transfer={transfer} />
        <strong>{data.needsAddress ? "待补地址" : current.title}</strong>
        <span>
          {data.people} 人款{data.engraving ? " · " + data.engraving : ""}
        </span>
        {task && (
          <button className="link" onClick={() => jump(task.step)}>
            PC {task.step === "refine" ? "精修" : "切片"} ·{" "}
            {task.state === "queued" ? "待领取" : "处理中"}
          </button>
        )}
        {tools.notice && <span role="status">{tools.notice}</span>}
        {working && <strong role="status">{working}</strong>}
        {problem && (
          <button
            role="alert"
            className="warning"
            onClick={() => setProblem("")}
          >
            {problem} ×
          </button>
        )}
        <OrderUsage rows={data.usage || []} steps={[...flow, {key: "video", title: "短片合成"}]} />
        <button className="link" onClick={() => jump(current.key)}>
          <LocateFixed size={15} />
          定位当前
        </button>
      </div>
      <div className="mat-body">
        <nav ref={rail} aria-label="订单工序">
          {flow.map((s, i) => (
            <button
              key={s.key}
              className={
                (s.active ? "current " : "") +
                (s.complete ? "done " : "") +
                (s.hold ? "hold" : "")
              }
              aria-current={visible === s.key ? "location" : undefined}
              aria-controls={"mat-" + s.key}
              onClick={() => jump(s.key)}
            >
              <i>
                {s.complete ? (
                  <Check size={15} />
                ) : (
                  String(i + 1).padStart(2, "0")
                )}
              </i>
              <b>{s.title}</b>
              <small>{s.state}</small>
              <ChevronRight size={14} />
            </button>
          ))}
        </nav>
        <div ref={scroll} tabIndex={0} className="mat-scroll" onScroll={sync}>
          {flow.map((s, i) => (
            <section
              key={s.key}
              id={"mat-" + s.key}
              className={s.active ? "active" : ""}
            >
              <div className="mat-heading">
                <span>
                  {String(i + 1).padStart(2, "0")}
                </span>
                <h3>{s.title}</h3>
                {s.active ? (
                  <Status stage={data.stage} transfer={transfer} />
                ) : (
                  <small>{s.state}</small>
                )}
                {s.key === "model_grid" && data.directions?.length > 0 && (
                  <small>补充 {data.directions.length} 个视角</small>
                )}
                <div className="work-actions">
                  {tools.stepTools(s.key, data)}
                  {workButtons(s.key)}
                </div>
              </div>
              {((s.key === "quality" && stage === "quality") || (s.key === "ship" && stage === "packing")) && (
                <StickerCheck key={stage + "-" + data.sticker?.id} id={tools.id} stage={stage}
                  revision={revision} item={data.sticker} api={tools.api} refresh={refresh} />
              )}
              <StepUsage
                rows={(data.usage || []).filter((r) => r.step === s.key)}
              />
              {!task && data.slice &&
                ((s.key === "slice" && stage === "slice_review") ||
                  (s.key === "print" && stage === "queued")) &&
                (printJob || stations.length > 0) && (
                  <div className="station-plan">
                    <div>
                      <strong>
                        {printJob ? "PC-" + printJob.station + " · " + ({
                          review: "待现场审核",
                          rejected: "切片驳回，请重新切片",
                          assigned: "已指派，待现场核对领取",
                          claimed: "已领取，等待现场开打",
                          returned: "已退回，等待重新分派",
                          printing: "打印中",
                        })[printJob.state] : "可指定现场节点"}
                      </strong>
                      <small>
                        {printJob && (printJob.online ? "在线" : "离线") + " · " + time(printJob.updated)}
                        {printJob?.note && " · 原因：" + printJob.note}
                        {!printJob && "指定后由该节点在拓竹 Studio 打开当前切片并核对。"}
                        {printJob?.state === "claimed" && " · 需换机时请先在现场退回任务。"}
                      </small>
                    </div>
                    {printJob?.state !== "rejected" &&
                      !(printJob?.state === "claimed" && printJob.online) &&
                      (stations.length ? (
                        <>
                          <select aria-label="现场节点" disabled={!!working}
                            value={station} onChange={(e) => setStation(e.target.value)}>
                            <option value="">选择在线节点</option>
                            {stations.map((id) => <option key={id} value={id}>PC-{id}</option>)}
                          </select>
                          <button disabled={!!working || blocked || !stations.includes(station)}
                            onClick={assignStation}>
                            {printJob ? "重新分派" : stage === "slice_review" ? "派给节点审核" : "分派打印"}
                          </button>
                        </>
                      ) : printJob?.state === "returned" || !printJob?.online ? (
                        <small>暂无可用节点，请启动桌面节点并刷新。</small>
                      ) : null)}
                  </div>
                )}
              {s.key === "refine" && blocked && (
                <p role="alert">
                  当前模型未通过检测，请重新精修或上传修正文件后再审核。
                </p>
              )}
              {s.key === "refine" &&
                data.inspectionReady === false &&
                data.nodeConfigured && (
                  <p role="status">
                    等待支持打印检测的 PC 节点连接。新版任务会保留在队列中。
                  </p>
                )}
              {s.key === "refine" &&
                data.refined &&
                data.tasks
                  ?.filter(
                    (t) =>
                      t.result === data.refined &&
                      t.message?.includes("底座已加大"),
                  )
                  .map((t) => (
                    <p key={t.id} className="pc-size" role="status">
                      {
                        t.message
                          .slice(t.message.indexOf("底座已加大"))
                          .split(" · ")[0]
                      }
                    </p>
                  ))}
              {data.nodeConfigured &&
                printJob?.state !== "claimed" &&
                !task &&
                data.model &&
                [
                  "refining",
                  "refine_review",
                  "slicing",
                  "slice_review",
                  "queued",
                  "quality",
                  "packing",
                ].includes(stage) &&
                (s.key === "refine" ||
                  (s.key === "slice" &&
                    data.refined &&
                    stage !== "refine_review")) && (
                  <div className="pc-plan">
                    {s.key === "refine" && data.refined && (
                      <fieldset className="pc-refs" disabled={!!working}>
                        <legend>精修输入</legend>
                        <label>
                          <input
                            type="radio"
                            name="refine-input"
                            checked={!useRefined}
                            onChange={() => chooseInput("model")}
                          />
                          建模结果
                        </label>
                        <label>
                          <input
                            type="radio"
                            name="refine-input"
                            checked={useRefined}
                            onChange={() => chooseInput("refined")}
                          />
                          {refinedLabel}
                        </label>
                        {canKeepBase && (
                          <label>
                            <input
                              type="checkbox"
                              checked={keepBase}
                              onChange={(e) => setKeepBase(e.target.checked)}
                            />
                            保留当前底座
                          </label>
                        )}
                        <small>
                          {continuing ? "保留底座外形和刻字，旧圆槽将补切为方槽。" : "自动识别并重做底座、刻字及底面二维码方槽。"}
                          新成果回传后，原文件保留在历史版本中。
                        </small>
                      </fieldset>
                    )}
                    <div>
                      <strong>
                        {s.key === "refine"
                          ? refs.length
                            ? "五官局部精修"
                            : "自动识别底座"
                          : "自动调整切片参数"}
                      </strong>
                      <small>
                        {s.key === "refine"
                          ? refs.length
                            ? "AI 逐轮调整、换角度复核，最多 " +
                              (data.policy?.rounds || 10) +
                              " 轮 · " +
                              (data.policy?.tokens
                                ? data.policy.tokens + " Token"
                                : "Token 不限额") +
                              "。PC「精修预览」可查看过程，无需手动选区。严重变形建议重新建模。"
                            : "仅修补网格、合并刻字底座和二维码槽，不调整五官。"
                          : "切片回传后，桌面节点将打开拓竹 Studio，等待现场审核并领取打印任务。"}
                      </small>
                    </div>
                    <input
                      maxLength={600}
                      disabled={!!working}
                      aria-label={s.title + "调整要求"}
                      placeholder={
                        s.key === "refine"
                          ? refs.length
                            ? "例如左侧男生鼻尖略抬高，保留其他五官"
                            : "选填，例如保留头发细节"
                          : "选填，例如改善表面细节"
                      }
                      value={note(s.key)}
                      onChange={(e) =>
                        setNotes({ ...notes, [s.key]: e.target.value })
                      }
                    />
                    <button
                      className="primary"
                      disabled={!!working}
                      onClick={() => dispatch(s.key)}
                    >
                      {s.key === "refine" ? "PC 智能精修" : "PC 自动切片"}
                    </button>
                    {s.key === "refine" && (
                      <fieldset className="pc-refs" disabled={!!working}>
                        <legend>视觉参考</legend>
                        {available.map((role) => (
                          <label key={role}>
                            <input
                              type="checkbox"
                              checked={refs.includes(role)}
                              onChange={(e) =>
                                setSelection({
                                  ...selection,
                                  [role]: e.target.checked,
                                })
                              }
                            />
                            {referenceNames[role]}
                          </label>
                        ))}
                        <small>
                          {!available.length
                            ? "当前没有已转存的确认参考图，仅可基础精修。"
                            : !refs.length
                              ? "勾选参考图后开启视觉精修。"
                              : "所选图片及模型渲染图会发给节点 AI，需支持多图，另计调用费用。全部取消可仅做基础精修。"}
                        </small>
                        {data.vision === false && !!refs.length && (
                          <small>
                            等待支持视觉精修的节点上线，旧版不会领取此任务。
                          </small>
                        )}
                      </fieldset>
                    )}
                  </div>
                )}
              {(s.key === "refine" || s.key === "slice") &&
                data.nodeConfigured &&
                (data.externalInput === false ||
                  (s.key === "refine" && data.autoBase === false)) &&
                (!task || task.step === s.key) && (
                  <p role="status">
                    请更新并启动支持 S3 外链的 PC
                    节点。连接前，任务将保留在队列中。
                  </p>
                )}
              {data.tasks
                ?.filter((t) => t.step === s.key)
                .map((t, i) => (
                  <details
                    key={t.id}
                    open={!i && t.state !== "cancelled"}
                    className="work-history"
                  >
                    <summary>
                      PC #{t.id} ·{" "}
                      {
                        (
                          {
                            queued: "待领取",
                            running:
                              t.message?.startsWith("PC 已生成") ||
                              t.message?.startsWith("正在上传")
                                ? "回传中"
                                : "处理中",
                            failed: "失败",
                            cancelled: "已取消",
                            done:
                              t.inspection === "check" ? "已检测" : "已回传",
                          } as Record<string, string>
                        )[t.state]
                      }{" "}
                      · {time(t.updated)}
                      {(t.inspection === "check" &&
                        t.source !== data.refined) ||
                      (t.result &&
                        t.result !== data.refined &&
                        t.result !== data.slice)
                        ? " · 历史版本"
                        : ""}
                    </summary>
                    {t.inspection !== "check" && (
                      <p>
                        {s.key === "refine" && t.source &&
                          (data.files.some((f) => f.key === t.source && f.kind === "refine")
                            ? "基于精修成果 · "
                            : "基于建模结果 · ")}
                        {t.instruction || "自动处理"}
                        {s.key === "refine" &&
                          (t.continuing
                            ? " · 沿用精修底座"
                            : t.cut == null
                              ? " · 自动识别底座"
                              : " · 历史指定切除 " + t.cut + "%")}
                      </p>
                    )}
                    {t.refs?.length && t.roundLimit ? (
                      <p>
                        最多 {t.roundLimit} 轮 ·{" "}
                        {t.tokenLimit
                          ? t.tokenLimit + " Token"
                          : "Token 不限额"}
                      </p>
                    ) : null}
                    {(!!t.rounds?.length ||
                      data.usage?.some((r) => r.job === -t.id && r.round > 0)) && (
                      <RoundList
                        rounds={t.rounds || []}
                        running={t.state === "running"}
                        legacyReview={t.state === "failed" && t.message?.startsWith("需人工复核")}
                        best={t.bestRound}
                        rows={(data.usage || []).filter((r) => r.job === -t.id)}
                      />
                    )}
                    {t.report && (
                      <InspectionReport report={t.report} mode={t.inspection} />
                    )}
                    {!!t.refs?.length && (
                      <p>
                        视觉参考 ·{" "}
                        {t.refs.map((r) => referenceNames[r]).join("、")}
                      </p>
                    )}
                    {t.message && (
                      <p
                        className={
                          t.state === "failed"
                            ? "warning"
                            : t.state === "done"
                              ? "pc-success"
                              : "notice"
                        }
                      >
                        {t.state === "failed" && !t.result && t.message.startsWith("需人工复核")
                          ? "旧版节点无法确认修改效果，未生成新精修件，原件已保留。可用新版节点重新精修，自动补充视角并由 AI 复核。"
                          : t.message}
                      </p>
                    )}
                    {t.state === "running" &&
                      t.message?.startsWith("PC 已生成") && (
                        <p role="status">
                          正在确认最后一段文件。请保持节点运行，待显示「已回传」后审核。
                        </p>
                      )}
                    {t.state === "failed" &&
                      !t.result &&
                      t.message?.includes("上传未确认") && (
                        <p className="warning">
                          本次未登记新文件。
                          {t.message.includes("待补传")
                            ? "请在节点打开「待补传」，核对任务和订单版本后从本步骤上传。"
                            : "若节点没有完整副本，请升级节点后重新派单。"}
                        </p>
                      )}
                    <a className="node-log-link" href={"#node-logs/" + t.id}>
                      查看 PC #{t.id} 日志与 AI 输入输出
                    </a>
                  </details>
                ))}
              {!s.rows.length ? (
                <p>
                  {s.skip ? "该订单使用单图建模" : "暂无输入或输出物料"}
                </p>
              ) : (
                s.rows.map((row, index) => {
                  const old =
                    row.title?.startsWith("历史版本") ||
                    (row.job?.result &&
                      ((s.key === "model" && row.job.result !== data.model) ||
                        (s.key === "model_grid" &&
                          row.job.result !== data.grid)));
                  const content = (
                    <StepRow
                      key={row.job?.id ?? "record" + index}
                      row={
                        old && row.title ? { ...row, title: undefined } : row
                      }
                      tools={tools}
                      refresh={refresh}
                    />
                  );
                  return old ? (
                    <details
                      className="work-history"
                      key={row.job?.id ?? index}
                    >
                      <summary>
                        {row.title ||
                          "历史版本 · #" +
                            row.job?.id +
                            " · " +
                            time(row.job!.updated)}
                      </summary>
                      {content}
                    </details>
                  ) : (
                    content
                  );
                })
              )}
            </section>
          ))}
        </div>
      </div>
    </>
  );
}
type DialogProps = Tools & Pick<Props, "revision" | "close" | "refresh">;

function SpaceContent({ data, tools, refresh }: {
  data: History; tools: Tools; refresh: Props["refresh"];
}) {
  const [tab, select] = useState<"files" | "jobs">("files");
  const { sources, outputs, jobs } = useMemo(() => spaceMaterials(data), [data]);
  if (data.space === "deleted" || data.space === "missing") {
    return <p className="mat-placeholder">{data.space === "deleted"
      ? "空间已注销，内容已永久删除。" : "订单付款后将自动开通回忆空间。"}</p>;
  }
  const usage = data.usage?.filter((row) => row.step === "video") || [];
  const status = {open: "未发布", draft: "有草稿", published: "已发布"}[data.space];
  const retry = jobs.some((row) => row.job?.retryMode);
  return (
    <>
      <div className="space-summary">
        <strong>{status}</strong>
        <span>{data.spaceLocked ? "已设查看密码" : "未设查看密码"}</span>
        <span>累计下载 {data.spaceDownloads} 次</span>
        <div role="group" aria-label="空间内容">
          <button aria-pressed={tab === "files"} onClick={() => select("files")}>空间文件 · {sources.length + outputs.length}</button>
          <button aria-pressed={tab === "jobs"} onClick={() => select("jobs")}>
            合成任务 · {jobs.length}{retry && " · 可重试"}
          </button>
        </div>
      </div>
      <div key={tab} className="mat-scroll space-scroll" tabIndex={0}>
        {tab === "files" ? (
          <>
            <section>
              <div className="mat-heading"><h3>成片与网页</h3>
                <small>将同一版本的 HTML 与 MP4 放入同一文件夹，即可离线播放。</small>
              </div>
              <Items items={outputs} tools={tools} empty="尚未生成成片或网页" />
            </section>
            <section>
              <div className="mat-heading"><h3>回忆素材</h3><small>{sources.length} 份</small></div>
              <Items items={sources} tools={tools} empty="尚未上传回忆素材" />
            </section>
          </>
        ) : (
          <section>
            <div className="mat-heading"><h3>短片合成记录</h3></div>
            <StepUsage rows={usage} />
            {!jobs.length && <p>暂无短片合成任务</p>}
            {jobs.map((row) => <StepRow key={row.job!.id} row={row} tools={tools} refresh={refresh} />)}
          </section>
        )}
      </div>
    </>
  );
}

export function SpaceManagement(props: DialogProps) {
  return <MaterialsDialog {...props} title="空间管理" icon={<Images size={20} />}>
    {(data, refresh) => <SpaceContent data={data} tools={props} refresh={refresh} />}
  </MaterialsDialog>;
}

export function OrderMaterials(props: Props) {
  return <MaterialsDialog {...props} title="订单步骤" icon={<FolderOpen size={20} />}>
    {(data, refresh) => <Timeline data={data} tools={props} refresh={refresh} />}
  </MaterialsDialog>;
}

function MaterialsDialog(props: DialogProps & {
  title: string;
  icon: ReactNode;
  children: (data: History, refresh: Props["refresh"]) => ReactNode;
}) {
  const modal = useRef<HTMLDialogElement>(null);
  const [data, set] = useState<History>();
  const [attempt, reload] = useState(0);
  const [error, fail] = useState(false);
  const [loading, busy] = useState(true);
  useEffect(() => {
    const node = modal.current!;
    node.showModal();
    return () => node.close();
  }, []);
  useEffect(() => {
    const c = new AbortController();
    busy(true);
    props
      .api(base(props.id), undefined, c.signal)
      .then((r) => r.json())
      .then((d) => {
        if (!c.signal.aborted) {
          set(d);
          fail(false);
        }
      })
      .catch(() => {
        if (!c.signal.aborted) {
          fail(true);
          set(undefined);
        }
      })
      .finally(() => {
        if (!c.signal.aborted) busy(false);
      });
    return () => c.abort();
  }, [props.id, props.api, props.revision, attempt]);
  return (
    <dialog
      className="mat-modal"
      ref={modal}
      onClose={props.close}
      aria-labelledby="mat-title"
    >
      <div className="mat-bar">
        {props.icon}
        <h2 id="mat-title">{props.title}</h2>
        <code>{props.id}</code>
        <button
          disabled={loading}
          onClick={() => reload((n) => n + 1)}
          aria-label={"刷新" + props.title}
        >
          <RefreshCw size={16} />
        </button>
        <button
          aria-label={"关闭" + props.title}
          onClick={() => modal.current?.close()}
        >
          <X size={19} />
        </button>
      </div>
      {data ? (
        props.children(data, async () => {
          reload((n) => n + 1);
          await props.refresh();
        })
      ) : (
        <div className="mat-placeholder" role="status">
          {error ? (
            <button onClick={() => reload((n) => n + 1)}>
              读取失败，点击重试
            </button>
          ) : (
            "正在加载" + props.title + "…"
          )}
        </div>
      )}
    </dialog>
  );
}
