import {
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
  time,
  type History,
  type Job,
  type Item,
  type Row,
  type Material,
} from "./material-flow";
import { Status } from "./workspace";
import "./materials.css";

const ModelPreview = lazy(() => import("./model-preview"));
type Props = {
  id: string;
  revision: unknown;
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
  const [downloading, busy] = useState(false);
  const [downloadError, warn] = useState(false);
  const [data, set] = useState<{ url?: string; text?: string; model?: Blob }>();
  const qr = kind === "qr",
    model = kind === "model",
    audio = /\.(ogg|mp3|wav|m4a)$/.test(key),
    video = /\.(mp4|webm)$/.test(key),
    text = /\.(html|txt|json)$/.test(key);
  const image = !model && !audio && !video && !text;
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
    api(path, undefined, c.signal)
      .then((r) => r.blob())
      .then((blob) => {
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
        if (model) set({ model: blob });
        else {
          url = URL.createObjectURL(blob);
          set({ url });
        }
      })
      .catch(() => {
        if (!c.signal.aborted) fail(true);
      });
    return () => {
      c.abort();
      if (url) URL.revokeObjectURL(url);
    };
  }, [load, api, path, attempt, model, text]);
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
        {failed ? (
          <button onClick={() => retry((n) => n + 1)}>加载失败 · 重试</button>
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
        ) : !data ? (
          <small>加载中…</small>
        ) : data.model ? (
          <Suspense fallback="加载查看器…">
            <ModelPreview file={data.model} glb={key.endsWith(".glb")} />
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
      report(err instanceof Error ? err.message : "提交失败，请刷新物料");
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
      {message && <span role="status">{message}</span>}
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
        const found = materialFlow(history)
          .flatMap((s) => s.rows)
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
function Timeline({
  data,
  tools,
  refresh,
}: {
  data: History;
  tools: Tools;
  refresh: Props["refresh"];
}) {
  const flow = useMemo(() => materialFlow(data), [data]);
  const current = flow.find((s) => s.active)!;
  const model = data.jobs.filter((j) => j.kind === "model").at(-1);
  const transfer = model?.modelReady ? model.state : undefined;
  const [visible, show] = useState<string>(current.key);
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
  }, []);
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
                (s.hold ? "hold " : "") +
                (s.parallel ? "parallel" : "")
              }
              aria-current={visible === s.key ? "location" : undefined}
              aria-controls={"mat-" + s.key}
              onClick={() => jump(s.key)}
            >
              <i>
                {s.complete ? (
                  <Check size={15} />
                ) : s.parallel ? (
                  <Images size={15} />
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
                  {s.parallel ? "＋" : String(i + 1).padStart(2, "0")}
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
              </div>
              {!s.rows.length ? (
                <p>
                  {s.skip
                    ? "该订单使用单图建模"
                    : s.parallel && data.space === "deleted"
                      ? "空间已注销，物料已清除"
                      : s.parallel
                        ? "暂无空间物料"
                        : "暂无输入或输出物料"}
                </p>
              ) : (
                s.rows.map((row, index) => (
                  <StepRow
                    key={row.job?.id ?? "record" + index}
                    row={row}
                    tools={tools}
                    refresh={refresh}
                  />
                ))
              )}
            </section>
          ))}
        </div>
      </div>
    </>
  );
}
export function OrderMaterials(props: Props) {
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
        <FolderOpen size={20} />
        <h2 id="mat-title">订单物料</h2>
        <code>{props.id}</code>
        <button
          disabled={loading}
          onClick={() => reload((n) => n + 1)}
          aria-label="刷新物料"
        >
          <RefreshCw size={16} />
        </button>
        <button aria-label="关闭物料" onClick={() => modal.current?.close()}>
          <X size={19} />
        </button>
      </div>
      {data ? (
        <Timeline
          data={data}
          tools={props}
          refresh={async () => {
            reload((n) => n + 1);
            await props.refresh();
          }}
        />
      ) : (
        <div className="mat-placeholder" role="status">
          {error ? (
            <button onClick={() => reload((n) => n + 1)}>
              读取失败，点击重试
            </button>
          ) : (
            "正在加载物料…"
          )}
        </div>
      )}
    </dialog>
  );
}
