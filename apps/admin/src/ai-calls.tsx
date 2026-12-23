import { useEffect, useRef, useState, type ReactNode } from "react";

import {
  Search,
  RefreshCw,
  X,
  ChevronRight,
  SlidersHorizontal,
  ScrollText,
  ChevronLeft,
} from "lucide-react";
import { time } from "./material-flow";
import { Status } from "./workspace";
import { useTask, Snapshot, labels, type Task, type Tools } from "./ai-studio";
type Call = {
  id: number;
  job_id: number | null;
  kind?: string;
  oid: string | null;
  started: string;
  operation: string;
  model: string;
  host: string;
  method: string;
  endpoint: string;
  options: string;
  http_status: number;
  elapsed_ms: number | null;
  request_id: string;
  error_code: string;
  failure: string;
  legacy: boolean;
};

export function CallResult({
  failure,
  requestID,
  legacy,
}: {
  failure: string;
  requestID?: string;
  legacy?: boolean;
}) {
  const message = failure?.replace(/\s*\(request id: \[已隐藏\]\)$/i, "");
  return (
    <>
      {message && (
        <div className="warning">
          {message}
          {message.includes("content_blocked") ? (
            <p>请先核查参考图、提示词和上游审核记录。不要原样重复提交。</p>
          ) : (
            message.includes("The task failed.") && (
              <p>
                进度查询已返回，生成任务失败。具体原因需查看同一任务的“任务原因”记录，或在最近任务中查询。
              </p>
            )
          )}
          {message.startsWith("图像接口 HTTP 502") && (
            <p>
              提交阶段网关响应异常。请按订单核对是否已有后续成功或运行中的任务，避免重复生图。请求
              ID 可能仅为边缘节点追踪号。
            </p>
          )}
          {legacy && "。旧版未保存上游错误详情，无法仅凭状态码判断具体原因。"}
        </div>
      )}
      {requestID && (
        <code>
          请求 ID　<span style={{ userSelect: "all" }}>{requestID}</span>
        </code>
      )}
    </>
  );
}

const stamp = (v: string) =>
  new Date(v).toLocaleString("zh-CN", { hour12: false });
function Modal({
  title,
  close,
  children,
}: {
  title: string;
  close: () => void;
  children: ReactNode;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const el = ref.current!;
    el.showModal();
    return () => el.close();
  }, []);
  return (
    <dialog
      ref={ref}
      aria-label={title}
      className="ai-modal"
      onCancel={(e) => {
        e.preventDefault();
        close();
      }}
    >
      <div className="ai-head">
        <h2>{title}</h2>
        <button onClick={close} aria-label="关闭详情">
          <X size={18} />
        </button>
      </div>
      <div className="ai-body">{children}</div>
    </dialog>
  );
}

function Ledger<T>({
  api,
  job,
  children,
  logs = false,
}: {
  api: Tools["api"];
  job?: number;
  children: (rows: T[]) => ReactNode;
  logs?: boolean;
}) {
  const [filters, filter] = useState({
    q: "",
    kind: "",
    state: "",
    failed: "0",
    page: 0,
  });
  const [result, set] = useState<{ total: number; records: T[] }>();
  const [error, fail] = useState(false),
    [revision, reload] = useState(0);
  const update = (change: Partial<typeof filters>) =>
    filter({ ...filters, page: 0, ...change });
  useEffect(() => {
    const c = new AbortController();
    const params = new URLSearchParams({
      ...filters,
      page: String(filters.page),
      job: String(job || 0),
    });
    set(undefined);
    fail(false);
    async function load() {
      try {
        const next = await (
          await api(
            "admin/ai/" + (logs ? "logs" : "jobs") + "?" + params,
            undefined,
            c.signal,
          )
        ).json();
        if (!c.signal.aborted) {
          set(next);
          fail(false);
        }
      } catch {
        if (!c.signal.aborted) fail(true);
      }
    }
    load();
    const timer = setInterval(() => {
      if (!document.hidden) load();
    }, 15000);
    return () => {
      clearInterval(timer);
      c.abort();
    };
  }, [api, filters, job, logs, revision]);
  const title = logs ? "AI 调用日志" : "AI 任务";
  return (
    <article className="ai-ledger">
      <div className="ai-head">
        <h1>{title}</h1>
        <span>{result?.total ?? "–"} 条</span>
        {job ? (
          <a className="ai-pill" href="#logs">
            任务 #{job} <X size={13} />
          </a>
        ) : null}
        <small>{logs ? "保留 30 天 · " : ""}每 15 秒刷新</small>
        <button onClick={() => reload((n) => n + 1)} aria-label="刷新列表">
          <RefreshCw size={15} />
        </button>
      </div>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          update({
            q: String(new FormData(e.currentTarget).get("q") || "").trim(),
          });
        }}
      >
        <label className="search">
          <Search size={15} />
          <input
            name="q"
            type="search"
            maxLength={128}
            placeholder={
              logs
                ? "订单、模型、请求 ID 或状态码"
                : "任务号、订单、模型或请求 ID"
            }
            aria-label={"搜索" + title}
            onChange={(e) => {
              if (!e.target.value && filters.q) update({ q: "" });
            }}
          />
        </label>
        {logs ? (
          <label>
            <input
              type="checkbox"
              checked={filters.failed === "1"}
              onChange={(e) => update({ failed: e.target.checked ? "1" : "0" })}
            />
            仅失败
          </label>
        ) : (
          <>
            <select
              aria-label="任务类型"
              value={filters.kind}
              onChange={(e) => update({ kind: e.target.value })}
            >
              <option value="">全部类型</option>
              {["preview", "mono", "model_grid", "model", "video"].map((k) => (
                <option key={k} value={k}>
                  {labels[k]}
                </option>
              ))}
            </select>
            <select
              aria-label="任务状态"
              value={filters.state}
              onChange={(e) => update({ state: e.target.value })}
            >
              <option value="">全部状态</option>
              {Object.entries({
                queued: "排队中",
                running: "执行中",
                failed: "失败",
                done: "已完成",
                superseded: "已替换",
              }).map(([k, v]) => (
                <option key={k} value={k}>
                  {v}
                </option>
              ))}
            </select>
          </>
        )}
        <button className="primary">查询</button>
      </form>
      {error ? (
        <p className="warning" role="alert">
          列表读取失败，请刷新或重新登录。
        </p>
      ) : !result ? (
        <p role="status">正在读取…</p>
      ) : (
        <>
          {result.records.length ? (
            <div className="table-scroll">{children(result.records)}</div>
          ) : (
            <p className="empty">没有符合条件的记录</p>
          )}
          <div className="ai-pages">
            <span>
              第 {filters.page + 1} /{" "}
              {Math.max(Math.ceil(result.total / 25), 1)} 页
            </span>
            <button
              disabled={!filters.page}
              onClick={() => filter({ ...filters, page: filters.page - 1 })}
            >
              <ChevronLeft size={14} />
              上一页
            </button>
            <button
              disabled={(filters.page + 1) * 25 >= result.total}
              onClick={() => filter({ ...filters, page: filters.page + 1 })}
            >
              下一页
              <ChevronRight size={14} />
            </button>
          </div>
        </>
      )}
    </article>
  );
}

function JobStatus({ task: j }: { task: Task }) {
  return (
    <Status
      transfer={j.model_ready ? j.state : undefined}
      stage={
        j.retry_at
          ? "retry_wait"
          : j.state === "queued"
            ? "queued_job"
            : j.state
      }
    />
  );
}
export function AIJobs({
  api,
  asset,
  id,
  checkReason,
}: Tools & { id: number; checkReason: (id: number) => void }) {
  const j = useTask(api, id);
  return (
    <>
      <Ledger<Task> api={api}>
        {(rows) => (
          <table aria-label="AI 任务">
            <thead>
              <tr>
                {[
                  "任务",
                  "模型",
                  "状态",
                  "订单号",
                  "重试",
                  "更新时间",
                  "调用",
                  "操作",
                ].map((t) => (
                  <th key={t}>{t}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id}>
                  <td>
                    <a href={"#jobs/" + r.id}>
                      #{r.id}　{labels[r.kind] || r.kind}
                    </a>
                  </td>
                  <td>
                    {r.model || "—"}
                    <small>{r.provider?.toUpperCase()}</small>
                  </td>
                  <td>
                    <JobStatus task={r} />
                    {r.failure && (
                      <small className="ai-ellipsis" title={r.failure}>
                        {r.failure}
                      </small>
                    )}
                  </td>
                  <td>
                    <code>{r.oid || "—"}</code>
                  </td>
                  <td>
                    {r.retry_of ? (
                      <a href={"#jobs/" + r.retry_of}>手动 · #{r.retry_of}</a>
                    ) : r.retry_count ? (
                      r.retry_count + "/3"
                    ) : (
                      "—"
                    )}
                  </td>
                  <td>{time(r.updated)}</td>
                  <td>
                    <a href={"#logs/" + r.id}>{r.count} 条</a>
                  </td>
                  <td>
                    <a href={"#jobs/" + r.id}>详情</a>
                    <a href={"#settings/" + r.kind + "/" + r.id}>设置</a>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Ledger>
      {!!id && (
        <Modal
          key={id}
          title={"AI 任务 #" + id}
          close={() => (location.hash = "jobs")}
        >
          {j ? (
            <>
              <div className="ai-head">
                <h2>{labels[j.kind]}</h2>
                <JobStatus task={j} />
              </div>
              <dl>
                <dt>订单</dt>
                <dd>
                  <code>{j.oid || "—"}</code>
                </dd>
                <dt>模型</dt>
                <dd>
                  {j.provider?.toUpperCase()} {j.model || "未记录"}{" "}
                  {j.credits > 0 && " · " + j.credits + " 积分"}
                </dd>
                <dt>创建 / 更新</dt>
                <dd>
                  {stamp(j.created)}　/　{stamp(j.updated)}
                </dd>
                <dt>重试</dt>
                <dd>
                  {j.retry_of ? (
                    <a href={"#jobs/" + j.retry_of}>手动重试自 #{j.retry_of}</a>
                  ) : (
                    "自动重试 " + j.retry_count + "/3"
                  )}
                  {j.retry_at && " · 预计 " + stamp(j.retry_at)}
                </dd>
              </dl>
              <CallResult failure={j.failure} requestID={j.request_id} />
              <div className="ai-actions">
                <a href={"#logs/" + j.id}>
                  <ScrollText size={15} />
                  调用日志 ({j.count})
                </a>
                <a href={"#settings/" + j.kind + "/" + j.id}>
                  <SlidersHorizontal size={15} />
                  AI 设置
                </a>
                {["mono", "preview", "model_grid"].includes(j.kind) &&
                  j.state === "failed" &&
                  j.failure?.includes("The task failed.") &&
                  !j.failure.includes("content_blocked") && (
                    <button onClick={() => checkReason(id)}>
                      查询上游原因
                    </button>
                  )}
              </div>
              <h3>任务配置与物料</h3>
              <Snapshot api={api} asset={asset} task={j} />
            </>
          ) : (
            <p>{j === null ? "任务不存在或不可用。" : "正在读取任务…"}</p>
          )}
        </Modal>
      )}
    </>
  );
}

const callStatus = (c: Call) => (
  <span className={"tag " + (c.failure ? "red" : "green")}>
    {c.failure ? "失败" : "成功"} · {c.http_status || "无响应"}
  </span>
);
const elapsed = (c: Call) =>
  c.elapsed_ms == null
    ? "—"
    : c.elapsed_ms >= 1000
      ? (c.elapsed_ms / 1000).toFixed(2) + " s"
      : c.elapsed_ms + " ms";
export function AICalls({ api, job }: { api: Tools["api"]; job: number }) {
  const [c, show] = useState<Call>();
  return (
    <>
      <Ledger<Call> api={api} job={job} logs>
        {(rows) => (
          <table aria-label="AI 调用日志">
            <thead>
              <tr>
                {[
                  "调用时间",
                  "操作",
                  "模型 / 主机",
                  "状态 · HTTP",
                  "耗时",
                  "关联任务",
                  "请求 ID",
                  "操作详情",
                ].map((t) => (
                  <th key={t}>{t}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.map((r) => (
                <tr key={r.id}>
                  <td title={stamp(r.started)}>{time(r.started)}</td>
                  <td>
                    <button className="link" onClick={() => show(r)}>
                      {r.operation}
                    </button>
                  </td>
                  <td>
                    {r.model || "—"}
                    <small>{r.host}</small>
                  </td>
                  <td>
                    {callStatus(r)}
                    {r.failure && (
                      <small title={r.failure} className="ai-ellipsis">
                        {r.error_code || r.failure}
                      </small>
                    )}
                  </td>
                  <td>{elapsed(r)}</td>
                  <td>
                    {r.job_id ? (
                      <a href={"#jobs/" + r.job_id}>#{r.job_id}</a>
                    ) : (
                      "配置检查"
                    )}
                  </td>
                  <td>
                    <code className="ai-ellipsis" title={r.request_id}>
                      {r.request_id || "—"}
                    </code>
                  </td>
                  <td>
                    <button className="link" onClick={() => show(r)}>
                      详情 <ChevronRight size={14} />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Ledger>
      {c && (
        <Modal
          title={"调用详情 · " + c.operation}
          close={() => show(undefined)}
        >
          <div className="ai-head">
            {callStatus(c)}
            <strong>{c.model}</strong>
            <span>{elapsed(c)}</span>
          </div>
          <dl>
            <dt>开始时间</dt>
            <dd>{stamp(c.started)}</dd>
            <dt>关联任务</dt>
            <dd>
              {c.job_id ? (
                <a href={"#jobs/" + c.job_id}>AI 任务 #{c.job_id}</a>
              ) : (
                "配置检查"
              )}
            </dd>
            <dt>订单号</dt>
            <dd>{c.oid || "—"}</dd>
            <dt>请求端点</dt>
            <dd>
              <code>
                {c.method} {c.host}
                {c.endpoint}
              </code>
            </dd>
            <dt>参数摘要</dt>
            <dd>{c.options || "—"}</dd>
            <dt>错误码</dt>
            <dd>{c.error_code || "—"}</dd>
          </dl>
          <CallResult
            failure={c.failure}
            requestID={c.request_id}
            legacy={c.legacy}
          />
          {c.http_status === 400 &&
            c.model === "nano-banana-3" &&
            c.endpoint === "/images/edits" &&
            c.options.includes("b64_json") && (
              <p>此请求使用了不支持的 b64_json，新请求已改用 url。</p>
            )}
          <div className="ai-actions">
            {c.kind && c.job_id && (
              <a
                href={
                  "#settings/" +
                  (c.operation === "文本"
                    ? "text"
                    : c.operation === "正面检查"
                      ? "front"
                      : c.kind) +
                  "/" +
                  c.job_id
                }
              >
                <SlidersHorizontal size={15} />
                AI 设置
              </a>
            )}
            <a href={c.job_id ? "#jobs/" + c.job_id : "#settings/provider"}>
              {c.job_id ? "任务配置与物料" : "服务商与模型"}
              <ChevronRight size={14} />
            </a>
          </div>
        </Modal>
      )}
    </>
  );
}
