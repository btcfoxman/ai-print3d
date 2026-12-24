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
  engine?: string;
  split?: { input: number; output: number; read: number; write: number };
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
  review: "AI 判断不确定，未采用",
  error: "分析未完成",
  remodel: "建议重建",
  geometry: "几何检查未通过",
  budget: "预算停止",
  duplicate: "重复方案停止",
};
const num = (v: number) =>
  v.toLocaleString("zh-CN", { maximumFractionDigits: 10 });
const names = { text: "文本", image: "生图", video: "视频", model: "建模" };
const currencyCode = (unit: string) => (unit === "💎" ? "CNY" : unit);
// Accumulate at the ledger's ten-decimal precision, round only the displayed sum.
function displayAmount(value: bigint) {
  const cents = (value + 99999999n) / 100000000n;
  return String(cents / 100n) + "." + String(cents % 100n).padStart(2, "0");
}
function cost(rows: Usage[], label = true) {
  const amounts = new Map<string, bigint>();
  let missing = 0;
  for (const r of rows) {
    if (r.amount == null) {
      missing++;
      continue;
    }
    const unit = currencyCode(r.currency);
    const key =
      (label ? (r.basis === "estimate" ? "估耗 " : "实耗 ") : "") +
      (unit === "CNY" ? "¥" : unit + " ");
    amounts.set(
      key,
      (amounts.get(key) || 0n) + BigInt(r.amount.toFixed(10).replace(".", "")),
    );
  }
  return (
    [
      ...Array.from(amounts, ([k, v]) => k + displayAmount(v)),
      ...(missing ? [missing + " 笔暂无金额"] : []),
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
    ["上游", cost(rows)],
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
  legacyReview,
  running,
}: {
  rounds: Round[];
  legacyReview?: boolean;
  running?: boolean;
  best?: number;
  rows: Usage[];
}) {
  // Older nodes emitted a metered call but no sample on an uncertain decision.
  const ids = [...new Set([
    ...rounds.map((r) => r.round),
    ...rows.filter((r) => r.round > 0).map((r) => r.round),
  ])].sort((a, b) => a - b);
  return (
    <div className="round-list">
      {ids.map((id) => {
        const r = rounds.find((item) => item.round === id);
        const calls = rows.filter((v) => v.round === id);
        const usage = (
          <small>
            {calls.length} 次调用 · {metrics(calls)[0][1]} Token
          </small>
        );
        if (!r) {
          const last = id === ids[ids.length - 1];
          return (
            <div key={id}>
              <b>第 {id} 轮</b>
              <span>
                {last && legacyReview
                  ? verdicts.review
                  : last && running
                    ? "分析中"
                    : "未记录轮次结果"}
              </span>
              {usage}
            </div>
          );
        }
        return (
          <div className={r.round === best ? "chosen" : ""} key={r.round}>
            <b>第 {r.round} 轮</b>
            <span>
              {verdicts[r.decision]} {r.round === best ? "· 已选用" : ""}
            </span>
            <span>
              {r.count ? "拟调整 " + r.count + " 处 · " : ""}
              {r.vertices
                ? "候选涉及 " + num(r.vertices) + " 个顶点"
                : "未应用修改"}
            </span>
            {usage}
          </div>
        );
      })}
    </div>
  );
}
export function OrderUsage({
  rows,
  steps,
}: {
  rows: Usage[];
  steps: { key: string; title: string }[];
}) {
  const pop = useRef<HTMLDialogElement>(null);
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
          <span>上游消耗</span>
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
          按实际提交计次，含失败和重试，轮询及下载不重复计费。视频按生成秒数统计，缺少时长时取成功任务的预设时长。实耗已减去匹配退款。PC 节点接单期间会按请求编号同步 AIID 账单，对账前可能暂显示估耗。缺少实耗时按当前单价计算估耗，缺少单价或用量时显示“—”。各币种先按原值汇总，再向上进位到小数点后两位。
        </p>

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
                    {!!r.engine && <small>{r.engine}</small>}
                    {r.split && (
                      <small>
                        输入 {num(r.split.input)} · 输出 {num(r.split.output)} ·
                        缓存读 {num(r.split.read)} · 创建 {num(r.split.write)}
                      </small>
                    )}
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
                        ? "—"
                        : num(r.tokens) + " Token"
                      : r.kind === "image"
                        ? r.output + " 张"
                        : r.kind === "video"
                          ? (r.output ? r.seconds : 0) + " 秒"
                          : r.credits
                            ? r.credits + " 积分"
                            : "1 次"}
                  </td>
                  <td>{r.amount == null ? "—" : cost([r], false)}</td>
                  <td>
                    {r.amount == null ? (
                      "—"
                    ) : r.basis === "estimate" ? (
                      <span className="estimated">估耗</span>
                    ) : (
                      <span className="actual">实耗</span>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
          {!list.length && <p>该范围暂无 AI 调用记录</p>}
        </div>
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
        复核，遇到遮挡自动补充斜视图和深度边界，满意即停，退步则回退。按整次精修累计输入与输出
        Token，达到限额或用量未知时停止追加调用。最后一次响应可能超额。样本仅含结构化操作和评估结果，不含照片或提示词。
      </p>
      {notice && <span role="status">{notice}</span>}
    </article>
  );
}

type Price = { model: string; currency: string; rates: Record<string, number> };
type Book = { prices: Price[]; models: string[] };
const rateFields = [
  ["input", "输入"],
  ["output", "输出"],
  ["read", "缓存读取"],
  ["write", "缓存创建"],
  ["image", "图像 / 张"],
  ["video", "视频 / 秒"],
  ["model", "3D / 个"],
];
export function PriceBook({ api }: { api: API }) {
  const [data, load] = useState<Book>();
  const [engine, choose] = useState("");
  const [notice, show] = useState("");
  const [saving, busy] = useState(false);
  const path = "admin/node/prices";
  useEffect(() => {
    const c = new AbortController();
    api(path, undefined, c.signal)
      .then((r) => r.json())
      .then(load)
      .catch(() => {
        if (!c.signal.aborted) show("读取价格失败");
      });
    return () => c.abort();
  }, [api]);
  const models = Array.from(
    new Set([
      ...(data?.models || []),
      ...(data?.prices.map((p) => p.model) || []),
    ]),
  ).filter(Boolean);
  const selected = data?.prices.find((p) => p.model === engine);
  return (
    <article className="refine-policy rate-card">
      <h2>
        <ChartNoAxesCombined size={17} />
        AI 估耗单价
      </h2>
      <p>
        实耗优先。缺少实耗时按当前单价估耗，模型专用价格优先于通用价格。价格留空表示未配置，填
        0 表示免费。改价会重新计算历史估耗。
      </p>
      {data && (
        <form
          key={engine}
          onSubmit={async (e) => {
            e.preventDefault();
            const d = new FormData(e.currentTarget);
            const model =
              engine === "*" ? String(d.get("newModel")).trim() : engine;
            if (engine === "*" && !model) {
              show("请填写模型名");
              return;
            }
            const rates = Object.fromEntries(
              rateFields
                .filter(([k]) => d.get(k) !== "")
                .map(([k]) => [k, Number(d.get(k))]),
            );
            if (
              !Object.keys(rates).length &&
              !confirm("清除这组估耗单价？历史实耗不变。")
            )
              return;
            busy(true);
            try {
              const next: Book = await (
                await api(path, { model, rates, currency: d.get("currency") })
              ).json();
              load(next);
              choose(next.prices.some((p) => p.model === model) ? model : "");
              show("已更新估耗单价");
            } catch {
              show("保存失败，请检查单价和模型名");
            } finally {
              busy(false);
            }
          }}
        >
          <div className="rate-picker">
            <label>
              适用模型
              <select
                value={engine}
                disabled={saving}
                onChange={(e) => {
                  choose(e.target.value);
                  show("");
                }}
              >
                <option value="">通用价格</option>
                {models.map((m) => (
                  <option key={m} value={m}>
                    {m}
                    {data.prices.some((p) => p.model === m) ? " · 已配置" : ""}
                  </option>
                ))}
                <option value="*">新增模型…</option>
              </select>
            </label>
            {engine === "*" && (
              <label>
                模型名
                <input name="newModel" required maxLength={100} />
              </label>
            )}
            <label>
              计价单位
              <select
                name="currency"
                defaultValue={currencyCode(selected?.currency || "CNY")}
              >
                {["CNY", "USD", "EUR"].map((v) => (
                  <option key={v} value={v}>
                    {v === "CNY" ? "¥ 人民币" : v}
                  </option>
                ))}
              </select>
            </label>
          </div>
          <fieldset>
            <legend>每百万 Token</legend>
            {rateFields.slice(0, 4).map(([key, title]) => (
              <label key={key}>
                {title}
                <input
                  name={key}
                  type="number"
                  min="0"
                  max="1000000"
                  step="any"
                  placeholder="未配置"
                  defaultValue={selected?.rates[key]}
                />
              </label>
            ))}
          </fieldset>
          <fieldset>
            <legend>按生成结果</legend>
            {rateFields.slice(4).map(([key, title]) => (
              <label key={key}>
                {title}
                <input
                  name={key}
                  type="number"
                  min="0"
                  max="1000000"
                  step="any"
                  placeholder="未配置"
                  defaultValue={selected?.rates[key]}
                />
              </label>
            ))}
          </fieldset>
          <button disabled={saving} className="primary">
            保存估耗单价
          </button>
        </form>
      )}
      {notice && <span role="status">{notice}</span>}
    </article>
  );
}
