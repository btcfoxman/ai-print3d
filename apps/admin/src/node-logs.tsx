import { useEffect, useRef, useState } from "react";
import {
  ChevronLeft,
  ChevronRight,
  RefreshCw,
  X,
  Monitor,
  ArrowUpRight,
} from "lucide-react";
import "./node-logs.css";

const types = {
  runtime: "运行",
  ai: "AI 调用",
  request: "请求",
  poll: "空闲轮询",
};
type Entry = {
  seq: number;
  task?: number;
  oid?: string;
  step?: string;
  logged_at: string;
  received_at: string;
  kind: keyof typeof types;
  title: string;
  status: number;
  elapsed: number;
  failed: boolean;
  request: string;
  result: string;
};
const stamp = (s: string) =>
  new Date(s).toLocaleString("zh-CN", { hour12: false });
const stepName = (e: Entry) =>
  e.step === "refine" ? "精修" : e.step === "slice" ? "切片" : "";
const format = (value: string) => {
  try {
    const parsed = JSON.parse(value, (key, field) => {
      if (key === "content" && typeof field === "string" && field.trim().startsWith("{")) {
        try {
          return JSON.parse(field);
        } catch {
          return field;
        }
      }
      return field;
    });
    return JSON.stringify(parsed, null, 2);
  } catch {
    return value;
  }
};
function Payload({ label, value }: { label: string; value: string }) {
  if (!value) return null;
  return (
    <section>
      <h3>{label}</h3>
      <pre>{format(value)}</pre>
    </section>
  );
}
function Detail({ entry: e, close }: { entry: Entry; close: () => void }) {
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    dialog.current?.showModal();
  }, []);
  return (
    <dialog
      className="node-detail"
      ref={dialog}
      onClose={close}
      aria-label="节点日志详情"
    >
      <div className="node-detail-top">
        <Monitor size={18} />
        <strong>
          {types[e.kind]} · {e.title}
        </strong>
        <button
          aria-label="关闭日志详情"
          onClick={() => dialog.current?.close()}
        >
          <X size={17} />
        </button>
      </div>
      <div className="node-facts">
        {e.task && (
          <span>
            {stepName(e)} #{e.task} · {e.oid}
          </span>
        )}
        <span>发生于 {stamp(e.logged_at)}</span>
        <span>接收于 {stamp(e.received_at)}</span>
        <span>
          {e.failed ? "异常" : "正常"} {e.status ? "· HTTP " + e.status : ""}{" "}
          {e.elapsed ? "· " + e.elapsed + " ms" : ""}
        </span>
      </div>
      <Payload label={e.kind === "ai" ? "AI 输入" : "请求"} value={e.request} />
      <Payload
        label={
          e.kind === "ai"
            ? "AI 输出"
            : e.kind === "runtime"
              ? "运行信息"
              : "响应"
        }
        value={e.result}
      />
      {!e.request && !e.result && <p>这条记录仅包含状态和耗时。</p>}
    </dialog>
  );
}

export function NodeLogs({
  api,
  task,
}: {
  api: (p: string, body?: unknown, s?: AbortSignal) => Promise<Response>;
  task: number;
}) {
  const [kind, filter] = useState("");
  const [records, set] = useState<Entry[]>([]);
  const [cursors, move] = useState<number[]>([]);
  const [loading, wait] = useState(false);
  const [failed, error] = useState(false);
  const [tick, refresh] = useState(0);
  const [entry, inspect] = useState<Entry>();
  const before = cursors.at(-1);
  useEffect(() => {
    const c = new AbortController();
    const params = new URLSearchParams();
    if (kind) params.set("kind", kind);
    if (task) params.set("task", String(task));
    if (before) params.set("before", String(before));
    error(false);
    wait(true);
    api("admin/node/logs?" + params, undefined, c.signal)
      .then((r) => r.json())
      .then((data) => {
        if (!c.signal.aborted) set(data);
      })
      .catch(() => {
        if (!c.signal.aborted) error(true);
      })
      .finally(() => {
        if (!c.signal.aborted) wait(false);
      });
    return () => c.abort();
  }, [api, kind, task, before, tick]);
  return (
    <article className="node-logs">
      <div className="node-bar">
        <h1>PC 节点日志</h1>
        {task > 0 && (
          <a href="#node-logs" aria-label="清除任务筛选">
            任务 #{task} ×
          </a>
        )}
        <select
          aria-label="日志类型"
          value={kind}
          onChange={(e) => {
            move([]);
            filter(e.target.value);
          }}
        >
          <option value="">全部业务日志</option>
          <option value="failed">仅异常</option>
          {Object.entries(types).map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
        <button disabled={loading} onClick={() => refresh((n) => n + 1)}>
          <RefreshCw size={14} />
          刷新
        </button>
      </div>
      <p>
        服务器保留 30 天，工作站保留 24 小时。点击记录可查看脱敏后的输入与输出。
      </p>
      {failed ? (
        <p role="alert">日志读取失败，请刷新重试。</p>
      ) : (
        <div className="node-table">
          <table aria-label="PC 节点日志">
            <thead>
              <tr>
                {["时间", "任务", "类型", "操作", "状态", "耗时", ""].map(
                  (h) => (
                    <th key={h}>{h}</th>
                  ),
                )}
              </tr>
            </thead>
            <tbody>
              {records.map((e) => (
                <tr key={e.seq} onClick={() => inspect(e)}>
                  <td>{stamp(e.logged_at)}</td>
                  <td>
                    {e.task ? (
                      <a
                        href={"#node-logs/" + e.task}
                        onClick={(ev) => ev.stopPropagation()}
                      >
                        {stepName(e)} #{e.task}
                      </a>
                    ) : (
                      "—"
                    )}
                  </td>
                  <td>{types[e.kind]}</td>
                  <td>{e.title}</td>
                  <td>
                    <span className={e.failed ? "bad" : "ok"}>
                      {e.failed ? "异常" : "正常"} {e.status || ""}
                    </span>
                  </td>
                  <td>{e.elapsed ? e.elapsed + " ms" : "—"}</td>
                  <td>
                    <button className="link" aria-label={"查看记录 " + e.seq}>
                      详情
                      <ArrowUpRight size={13} />
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {!records.length && (
            <p>
              {loading
                ? "读取中…"
                : "暂无记录，支持日志同步的节点开始接单后会自动上传。"}
            </p>
          )}
        </div>
      )}
      <div className="node-pager">
        <button
          aria-label="上一页"
          disabled={!before || loading}
          onClick={() => move(cursors.slice(0, -1))}
        >
          <ChevronLeft size={15} />
        </button>
        第 {cursors.length + 1} 页
        <button
          aria-label="下一页"
          disabled={records.length < 40 || loading}
          onClick={() => move([...cursors, records[records.length - 1].seq])}
        >
          <ChevronRight size={15} />
        </button>
      </div>
      {entry && <Detail entry={entry} close={() => inspect(undefined)} />}
    </article>
  );
}
