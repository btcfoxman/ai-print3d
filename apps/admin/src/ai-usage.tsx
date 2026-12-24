import { useEffect, useRef, useState } from "react";
import {
  ChartNoAxesCombined,
  Download,
  X,
  SlidersHorizontal,
} from "lucide-react";
import "./usage.css";

type API = (
  path: string,
  body?: unknown,
  signal?: AbortSignal,
) => Promise<Response>;
export interface Usage {
  id: string;
  step: string;
  job: number;
  kind: "text" | "image" | "video" | "model";
  tokens: number | null;
  output: number;
  seconds: number;
  credits: number;
  amount: number | null;
  currency: string;
  basis: string;
  round: number;
  started: string;
  failed: boolean;
}
export type Round = {
  round: number;
  decision: string;
  vertices: number;
  count: number;
};
const verdicts: Record<string, string> = {
  accept: "满意，结束",
  improve: "保留，继续",
  retry: "撤销重试",
  keep: "沿用上轮",
  review: "待复核",
  remodel: "建议重建",
  geometry: "几何拦截",
  budget: "预算停止",
  duplicate: "重复方案停止",
};
const num = (v: number) =>
  v.toLocaleString("zh-CN", { maximumFractionDigits: 10 });
const names = { text: "文本", image: "生图", video: "视频", model: "建模" };
function cost(rows: Usage[]) {
  const amounts = new Map<string, number>();
  let missing = 0;
  for (const r of rows) {
    if (r.amount == null) missing++;
    else
      amounts.set(
        r.currency,
        (amounts.get(r.currency) || 0) + Math.round(r.amount * 1e10),
      );
  }
  return (
    [
      ...Array.from(amounts, ([c, n]) => c + " " + num(n / 1e10)),
      ...(missing ? [missing + " 笔待核"] : []),
    ].join(" · ") || "无调用"
  );
}
function metrics(rows: Usage[]) {
  const data = (kind: Usage["kind"]) => rows.filter((r) => r.kind === kind);
  const text = data("text"),
    image = data("image"),
    video = data("video"),
    model = data("model");
  const missing = text.filter((r) => r.tokens == null).length;
  const credits = model.reduce((n, r) => n + r.credits, 0);
  return [
    [
      "文字 Token",
      num(text.reduce((n, r) => n + (r.tokens ?? 0), 0)) +
        (missing ? " + " + missing + " 笔未知" : ""),
    ],
    [
      "图像",
      image.length + " 次 / " + image.reduce((n, r) => n + r.output, 0) + " 张",
    ],
    [
      "视频",
      video.filter((r) => r.output).reduce((n, r) => n + r.seconds, 0) + " 秒",
    ],
    [
      "3D 建模",
      model.length +
        " 次" +
        (credits ? " · " + num(credits) + " 积分" : "") +
        (model.length ? " · " + cost(model) : ""),
    ],
    ["上游净额", cost(rows)],
  ];
}
export function StepUsage({ rows }: { rows: Usage[] }) {
  if (!rows.length) return null;
  return (
    <div className="step-usage">
      {metrics(rows)
        .filter(
          (_, i) =>
            i === 4 ||
            rows.some((r) => r.kind === ["text", "image", "video", "model"][i]),
        )
        .map(([title, value]) => (
          <span key={title}>
            {title} <b>{value}</b>
          </span>
        ))}
    </div>
  );
}
export function RoundList({
  rounds,
  best,
  rows,
}: {
  rounds: Round[];
  best?: number;
  rows: Usage[];
}) {
  return (
    <div className="round-list">
      {rounds.map((r) => {
        const calls = rows.filter((v) => v.round === r.round);
        return (
          <div className={r.round === best ? "chosen" : ""} key={r.round}>
            <b>第 {r.round} 轮</b>
            <span>
              {verdicts[r.decision]} {r.round === best ? "· 已选用" : ""}
            </span>
            <span>
              {r.count} 处 · {num(r.vertices)} 个顶点
            </span>
            <small>
              {calls.length} 次调用 · {metrics(calls)[0][1]} Token
            </small>
          </div>
        );
      })}
    </div>
  );
}
export function OrderUsage({
  rows,
  api,
  id,
  reload,
  steps,
}: {
  rows: Usage[];
  api: API;
  id: string;
  reload: () => void;
  steps: { key: string; title: string }[];
}) {
  const pop = useRef<HTMLDialogElement>(null);
  const [editing, set] = useState("");
  const [notice, show] = useState("");
  const [saving, busy] = useState(false);
  const [filter, select] = useState("");
  const list = rows.filter((r) => !filter || r.step === filter);
  const money = cost(list);
  return (
    <>
      <button className="usage-link" onClick={() => pop.current?.showModal()}>
        <ChartNoAxesCombined size={15} />
        AI 用量
      </button>
      <dialog
        ref={pop}
        className="usage-pop"
        aria-label="订单 AI 用量"
        onClose={(e) => e.stopPropagation()}
      >
        <div className="usage-head">
          <h2>订单 AI 用量</h2>
          <select
            aria-label="用量工序"
            value={filter}
            onChange={(e) => {
              select(e.target.value);
              set("");
              show("");
            }}
          >
            <option value="">全部工序</option>
            {steps.map((s) => (
              <option key={s.key} value={s.key}>
                {s.title}
              </option>
            ))}
          </select>
          <button aria-label="关闭用量" onClick={() => pop.current?.close()}>
            <X size={17} />
          </button>
        </div>
        <div className="usage-total">
          <span>
            {list.some((r) => r.amount == null) ? "已知上游净额" : "上游净额"}
          </span>
          <b>{money}</b>
        </div>
        <div className="usage-grid">
          {metrics(list)
            .slice(0, 4)
            .map(([title, value]) => (
              <div key={title}>
                {title}
                <strong>{value}</strong>
              </div>
            ))}
        </div>
        <p>
          按实际提交计次，含失败和重试，轮询及下载不重复计费。视频按生成秒数统计，缺少时长时取成功任务的预设时长。净额扣除已匹配退款，分币种汇总。未返回的费用与历史缺失记录不计入合计。
        </p>
        {notice && <p role="status">{notice}</p>}
        <div className="usage-scroll">
          <table>
            <thead>
              <tr>
                {[
                  "工序 / 任务",
                  "时间",
                  "类型",
                  "消耗",
                  "上游金额",
                  "依据",
                ].map((k) => (
                  <th key={k}>{k}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {list.map((r) => (
                <tr key={r.id}>
                  <td>
                    {steps.find((s) => s.key === r.step)?.title || r.step}
                    <small>
                      {r.job < 0 ? "PC" : "AI"} #{Math.abs(r.job)}{" "}
                      {r.round ? " · 第 " + r.round + " 轮" : ""}
                      <span className="usage-mobile">
                        {" "}
                        · {names[r.kind]}
                        {r.failed ? " · 请求失败" : ""}
                      </span>
                    </small>
                  </td>
                  <td>
                    {new Date(r.started).toLocaleString("zh-CN", {
                      month: "2-digit",
                      day: "2-digit",
                      hour: "2-digit",
                      minute: "2-digit",
                    })}
                  </td>
                  <td>
                    {names[r.kind]}
                    {r.failed ? " · 请求失败" : ""}
                  </td>
                  <td>
                    {r.kind === "text"
                      ? r.tokens == null
                        ? "待核"
                        : num(r.tokens) + " Token"
                      : r.kind === "image"
                        ? r.output + " 张"
                        : r.kind === "video"
                          ? (r.output ? r.seconds : 0) + " 秒"
                          : r.credits
                            ? r.credits + " 积分"
                            : "1 次"}
                  </td>
                  <td>{r.amount == null ? "待核" : cost([r])}</td>
                  <td>
                    {r.basis === "ledger" ? (
                      "账单"
                    ) : r.basis === "response" ? (
                      "响应"
                    ) : r.basis === "manual" ? (
                      "已补录"
                    ) : (
                      <button
                        onClick={() => {
                          set(r.id);
                          show("");
                        }}
                      >
                        补录
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {!list.length && <p>该范围暂无 AI 调用记录</p>}
        </div>
        {editing && (
          <form
            className="usage-edit"
            onSubmit={async (e) => {
              e.preventDefault();
              const d = new FormData(e.currentTarget);
              if (
                !confirm("按已核实的账单补录此笔净额？仅记录成本，不产生扣款。")
              )
                return;
              busy(true);
              try {
                await api("admin/orders/" + encodeURIComponent(id) + "/usage", {
                  id: editing,
                  amount: Number(d.get("amount")),
                  currency: d.get("currency"),
                });
                set("");
                reload();
                show("已补录实际金额");
              } catch {
                show("补录失败，请刷新核对");
              } finally {
                busy(false);
              }
            }}
          >
            <strong>
              补录净额 · {list.findIndex((r) => r.id === editing) + 1} /{" "}
              {list.length}
            </strong>
            <select name="currency" aria-label="币种">
              {["💎", "USD", "CNY", "EUR"].map((x) => (
                <option key={x}>{x}</option>
              ))}
            </select>
            <input
              aria-label="实际金额"
              name="amount"
              required
              type="number"
              min="0"
              max="9999999"
              step="0.0000000001"
            />
            <button disabled={saving} className="primary">
              保存净额
            </button>
            <button type="button" onClick={() => set("")}>
              取消
            </button>
          </form>
        )}
      </dialog>
    </>
  );
}
export function RefinePolicy({ api }: { api: API }) {
  const [policy, set] = useState<{ rounds: number; tokens: number }>();
  const [notice, show] = useState("");
  const [saving, busy] = useState(false);
  useEffect(() => {
    const c = new AbortController();
    api("admin/node/policy", undefined, c.signal)
      .then((r) => r.json())
      .then(set)
      .catch(() => {
        if (!c.signal.aborted) show("策略读取失败");
      });
    return () => c.abort();
  }, [api]);
  return (
    <article className="refine-policy">
      <h2>
        <SlidersHorizontal size={17} />
        智能精修策略
      </h2>
      {policy && (
        <form
          onSubmit={async (e) => {
            e.preventDefault();
            const d = new FormData(e.currentTarget);
            busy(true);
            try {
              set(
                await (
                  await api("admin/node/policy", {
                    rounds: Number(d.get("rounds")),
                    tokens: Number(d.get("tokens")),
                  })
                ).json(),
              );
              show("已保存，新派发的精修任务生效");
            } catch {
              show("保存失败，请核对配置");
            } finally {
              busy(false);
            }
          }}
        >
          <label>
            每次精修最多轮数
            <input
              required
              type="number"
              name="rounds"
              defaultValue={policy.rounds}
              min={1}
              max={30}
            />
          </label>
          <label>
            Token 限额（0 不限）
            <input
              required
              type="number"
              name="tokens"
              defaultValue={policy.tokens}
              min={0}
              max={100000000}
            />
          </label>
          <button className="primary" disabled={saving}>
            保存精修策略
          </button>
          <button
            type="button"
            onClick={async () => {
              try {
                const b = await (await api("admin/node/samples")).blob();
                if (!b.size) {
                  show("尚无精修样本");
                  return;
                }
                const a = document.createElement("a");
                a.href = URL.createObjectURL(b);
                a.download = "refinement.jsonl";
                a.click();
                setTimeout(() => URL.revokeObjectURL(a.href), 30000);
              } catch {
                show("导出失败");
              }
            }}
          >
            <Download size={15} />
            导出脱敏样本
          </button>
        </form>
      )}
      <p>
        使用视觉参考时，每轮调整后由 AI
        复核，满意即停，退步则回退。按整次精修累计输入与输出
        Token，达到限额或用量未知时停止追加调用。最后一次响应可能超额。样本仅含结构化操作和评估结果，不含照片或提示词。
      </p>
      {notice && <span role="status">{notice}</span>}
    </article>
  );
}
