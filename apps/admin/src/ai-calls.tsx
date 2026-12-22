import { useEffect, useRef, useState } from "react";

type Call = {
  id: number;
  job_id: number | null;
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

export function AICalls({
  api,
  trace,
}: {
  api: (path: string) => Promise<Response>;
  trace?: { id: number };
}) {
  const panel = useRef<HTMLDetailsElement>(null);
  const [open, setOpen] = useState(true),
    [job, setJob] = useState(0),
    [page, setPage] = useState(0),
    [query, setQuery] = useState(""),
    [failed, setFailed] = useState(false),
    [rev, reload] = useState(0);
  const [list, setList] = useState<{ total: number; records: Call[] }>(),
    [error, setError] = useState(false);
  const search = useRef<HTMLInputElement>(null);
  useEffect(() => {
    if (!trace || !panel.current) return;
    panel.current.open = true;
    setOpen(true);
    setPage(0);
    setQuery("");
    setFailed(false);
    setJob(trace.id);
    if (search.current) search.current.value = "";
    reload((n) => n + 1);
    panel.current.scrollIntoView({ block: "start" });
  }, [trace]);
  useEffect(() => {
    if (!open) return;
    let active = true;
    setList(undefined);
    setError(false);
    const params = new URLSearchParams({
      page: String(page),
      failed: failed ? "1" : "0",
      q: query,
      job: String(job),
    });
    async function load() {
      try {
        const next = await (await api("admin/ai/logs?" + params)).json();
        if (active) {
          setList(next);
          setError(false);
        }
      } catch {
        if (active) setError(true);
      }
    }
    load();
    const timer = window.setInterval(() => {
      if (!document.hidden) load();
    }, 15000);
    return () => {
      active = false;
      clearInterval(timer);
    };
  }, [open, job, page, query, failed, rev]);
  return (
    <article className="ai-calls">
      <details open ref={panel} onToggle={(e) => setOpen(e.currentTarget.open)}>
        <summary>AI 调用日志</summary>
        <p>按调用开始时间倒序排列，保留 30 天。展开时每 15 秒刷新。</p>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            setPage(0);
            setQuery(search.current?.value.trim() || "");
            reload((n) => n + 1);
          }}
        >
          {job > 0 && (
            <button
              type="button"
              className="filter-job"
              onClick={() => {
                setJob(0);
                setPage(0);
              }}
              aria-label="清除任务筛选"
            >
              任务 #{job} ×
            </button>
          )}
          <input
            type="search"
            ref={search}
            placeholder="订单号、模型、请求 ID 或状态码"
            aria-label="搜索调用日志"
            maxLength={128}
          />
          <label>
            <input
              type="checkbox"
              checked={failed}
              onChange={(e) => {
                setPage(0);
                setFailed(e.target.checked);
              }}
            />
            仅失败
          </label>
          <button>查询</button>
          <button type="button" onClick={() => reload((n) => n + 1)}>
            刷新
          </button>
        </form>
        {error ? (
          <p role="alert" className="warning">
            日志读取失败，请刷新或重新登录。
          </p>
        ) : !list ? (
          <p role="status">正在读取日志…</p>
        ) : (
          <>
            {list.records.map((c) => (
              <div className="call-row" key={c.id}>
                <div className="call-top">
                  <b>
                    {c.operation} {c.model}
                  </b>
                  <span className={c.failure ? "bad" : ""}>
                    {c.failure ? "失败" : "成功"} ·{" "}
                    {c.http_status ? "HTTP " + c.http_status : "无响应"}
                  </span>
                  <time dateTime={c.started}>
                    {new Date(c.started).toLocaleString("zh-CN", {
                      hour12: false,
                    })}
                    {c.elapsed_ms != null && " · " + c.elapsed_ms + " ms"}
                  </time>
                </div>
                <div>
                  {c.job_id ? (
                    <>
                      任务 #{c.job_id} · 订单 {c.oid}
                    </>
                  ) : (
                    "配置检查"
                  )}
                </div>
                {c.endpoint && (
                  <code>
                    {c.method} {c.host}
                    {c.endpoint}
                    {c.options && " · " + c.options}
                  </code>
                )}
                {c.http_status === 400 &&
                  c.model === "nano-banana-3" &&
                  ["api.iapi.si", "iapi.si"].includes(c.host) &&
                  c.endpoint === "/images/edits" &&
                  c.options.includes("b64_json") && (
                    <div>
                      该请求指定了 IAPI 图像插件不支持的返回格式
                      b64_json。新请求已改用 url。
                    </div>
                  )}
                <CallResult
                  failure={c.failure}
                  requestID={c.request_id}
                  legacy={c.legacy}
                />
              </div>
            ))}
            {!list.records.length && <p>没有符合条件的调用记录。</p>}
            <div className="call-pages">
              共 {list.total} 条 · 第 {page + 1} 页
              <button disabled={page === 0} onClick={() => setPage(page - 1)}>
                上一页
              </button>
              <button
                disabled={(page + 1) * 25 >= list.total}
                onClick={() => setPage(page + 1)}
              >
                下一页
              </button>
            </div>
          </>
        )}
      </details>
    </article>
  );
}
