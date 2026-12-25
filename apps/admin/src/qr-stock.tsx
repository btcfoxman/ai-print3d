import { useState, useEffect, useRef } from "react";
import {
  QrCode,
  Download,
  Plus,
  Search,
  ScanLine,
  PackageCheck,
  AlertCircle,
} from "lucide-react";
import "./qr-stock.css";

type API = (
  path: string,
  body?: unknown,
  signal?: AbortSignal,
) => Promise<Response>;
export type Sticker = {
  id: number;
  batch: number;
  phase: string;
  location: string;
  eta?: string;
};
type Row = Sticker & { oid?: string; note: string; updated: string };
type List = { total: number; stats: Record<string, number>; rows: Row[] };
const labels: Record<string, string> = {
  all: "全部",
  new: "已生成",
  making: "制作中",
  ready: "已入库",
  available: "可分配",
  assigned: "已分配",
  missing: "订单缺片",
  used: "已使用",
  void: "已作废",
};
const serial = (v: number) => "A" + String(v).padStart(6, "0");
const batchLabel = (v: number) =>
  v === -1 ? "历史码" : v === 0 ? "按单补码" : "B" + String(v).padStart(4, "0");
const titles = {
  generate: "生成新批次",
  making: "送制作",
  receive: "验收入库",
  void: "作废",
  replace: "补换码",
  export: "导出印刷包",
};
type Op = keyof typeof titles;

export function QRStock({
  api,
  refresh,
  revision,
}: {
  api: API;
  refresh: () => Promise<void>;
  revision: unknown;
}) {
  const [data, set] = useState<List>();
  const [phase, filter] = useState("all");
  const [offset, page] = useState(0);
  const [batch, batchFilter] = useState("");
  const [query, search] = useState("");
  const [ids, select] = useState<number[]>([]);
  const [busy, wait] = useState(false);
  const [error, fail] = useState("");
  const [notice, inform] = useState("");
  const [reload, tick] = useState(0);
  const [action, choose] = useState<{ op: Op; row?: Row }>();
  const dialog = useRef<HTMLDialogElement>(null);
  const [issue, warn] = useState("");
  const [scope, whole] = useState(false);

  useEffect(() => {
    const c = new AbortController();
    const params = new URLSearchParams({
      phase: phase === "all" ? "" : phase,
      q: query,
      batch,
      offset: String(offset),
    });
    api("admin/qr?" + params, undefined, c.signal)
      .then((r) => r.json())
      .then((v: List) => {
        if (!c.signal.aborted) {
          set(v);
          fail("");
        }
      })
      .catch(() => {
        if (!c.signal.aborted) fail("库存读取失败，请刷新重试");
      });
    return () => c.abort();
  }, [api, phase, batch, query, offset, revision, reload]);

  function reset() {
    tick((n) => n + 1);
    page(0);
    select([]);
    whole(false);
    set(undefined);
  }
  function open(op: Op, row?: Row) {
    warn("");
    choose({ op, row });
    dialog.current?.showModal();
  }
  function showBatch(value: string) {
    reset();
    batchFilter(value);
    search("");
    filter("all");
  }
  const target = scope
    ? "整批 " + batchLabel(Number(batch))
    : "已选 " + ids.length + " 枚";
  async function submit(form: FormData) {
    if (!action || busy) return;
    wait(true);
    warn("");
    inform("");
    const { op, row } = action;
    try {
      const res = await api("admin/qr/" + op, {
        ...(op === "replace"
          ? { id: row!.id, order: row!.oid }
          : op === "generate"
            ? { count: Number(form.get("count")) }
            : scope
              ? { batch: Number(batch) }
              : { ids }),
        ...Object.fromEntries(
          ["location", "eta", "note", "scan"].map((k) => [
            k,
            String(form.get(k) || "").trim(),
          ]),
        ),
      });
      if (op === "export") {
        const url = URL.createObjectURL(await res.blob());
        const a = document.createElement("a");
        a.href = url;
        a.download =
          "Print3D-" +
          (scope ? batchLabel(Number(batch)) : "labels") +
          "-" +
          Date.now() +
          ".zip";
        a.click();
        setTimeout(() => URL.revokeObjectURL(url), 60000);
        inform("已导出印刷包。确认交给供应商后，再登记送制作。");
      } else {
        const result = await res.json();
        if (result.batch) showBatch(String(result.batch));
        else {
          select([]);
          whole(false);
          page(0);
        }
        inform(
          result.batch
            ? batchLabel(result.batch) + " 已生成，勾选整批可一次导出。"
            : titles[op] +
                "已完成" +
                (result.count ? " · " + result.count + " 枚" : ""),
        );
        tick((n) => n + 1);
        await refresh();
      }
      dialog.current?.close();
    } catch (e) {
      warn(e instanceof Error ? e.message : "操作失败，请核对库存");
    } finally {
      wait(false);
    }
  }
  const op = action?.op;
  const rows = data?.rows || [];
  const picked = rows.filter((r) => ids.includes(r.id));
  const can = (test: (row: Row) => boolean) =>
    !busy &&
    !!data?.total &&
    (scope ||
      (picked.length > 0 &&
        picked.length === ids.length &&
        picked.every(test)));
  return (
    <article className="qr-stock">
      <div className="qr-line">
        <h2>
          <QrCode size={18} /> 二维码管理
        </h2>
        <button className="primary" onClick={() => open("generate")}>
          <Plus size={16} />
          生成新批次
        </button>
      </div>
      <div className="qr-metrics">
        {[
          "all",
          "new",
          "making",
          "available",
          "assigned",
          "missing",
          "used",
          "void",
        ].map((k) => (
          <button
            key={k}
            aria-pressed={phase === k}
            onClick={() => {
              reset();
              filter(k);
              batchFilter("");
              search("");
            }}
          >
            {labels[k]}
            <b>{data?.stats[k] ?? "–"}</b>
          </button>
        ))}
      </div>
      {data && data.stats.available < 10 && (
        <p className="qr-warn">
          <AlertCircle size={15} /> 可用库存不足 10
          枚，建议补货。已分配但未入库的贴片不能通过质检。
        </p>
      )}
      <form
        key={batch + "-" + query}
        className="qr-line"
        onSubmit={(e) => {
          e.preventDefault();
          const form = new FormData(e.currentTarget);
          reset();
          batchFilter(
            String(form.get("batch") || "")
              .replace(/^B/i, "")
              .replace(/^0+(?=\d)/, ""),
          );
          search(String(form.get("query") || "").trim());
          tick((n) => n + 1);
        }}
      >
        <input
          name="query"
          defaultValue={query}
          aria-label="库存搜索"
          placeholder="贴片编号 / 订单号 / 库位"
        />
        <input
          name="batch"
          defaultValue={batch}
          aria-label="批次编号"
          placeholder="批次，如 B0001"
          pattern="[bB]?[0-9]+|-1"
        />
        <button>
          <Search size={15} />
          查询
        </button>
        <button
          type="button"
          onClick={() => {
            showBatch("");
            tick((n) => n + 1);
          }}
        >
          重置
        </button>
        {Number(batch) > 0 && !query && phase === "all" && !!data?.total && (
          <label>
            <input
              type="checkbox"
              checked={scope}
              onChange={(e) => {
                whole(e.target.checked);
                select([]);
              }}
            />
            整批 {batchLabel(Number(batch))}（{data.total} 枚）
          </label>
        )}
      </form>
      <div className="qr-line qr-actions">
        <strong>{target}</strong>
        <button
          disabled={!can((r) => ["new", "making"].includes(r.phase))}
          onClick={() => open("export")}
        >
          <Download size={15} />
          导出印刷包
        </button>
        <button
          disabled={!can((r) => r.phase === "new")}
          onClick={() => open("making")}
        >
          送制作
        </button>
        <button
          disabled={!can((r) => ["new", "making"].includes(r.phase))}
          onClick={() => open("receive")}
        >
          <PackageCheck size={15} />
          验收入库
        </button>
        <button
          disabled={!can((r) => !r.oid && r.phase !== "void")}
          onClick={() => open("void")}
        >
          作废
        </button>
      </div>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}
      <div className="qr-scroll">
        <table>
          <thead>
            <tr>
              <th>
                <input
                  aria-label="选择当前页"
                  type="checkbox"
                  checked={
                    !!rows.length &&
                    (scope || rows.every((r) => ids.includes(r.id)))
                  }
                  disabled={scope}
                  onChange={(e) =>
                    select(e.target.checked ? rows.map((v) => v.id) : [])
                  }
                />
              </th>
              <th>贴片编号</th>
              <th>批次</th>
              <th>实物状态</th>
              <th>库位 / 到货</th>
              <th>订单归属</th>
              <th>更新时间</th>
              <th>操作 / 原因</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r.id}>
                <td>
                  <input
                    type="checkbox"
                    aria-label={"选择 " + serial(r.id)}
                    checked={scope || ids.includes(r.id)}
                    disabled={scope}
                    onChange={(e) =>
                      select(
                        e.target.checked
                          ? [...ids, r.id]
                          : ids.filter((i) => i !== r.id),
                      )
                    }
                  />
                </td>
                <td>
                  <strong>{serial(r.id)}</strong>
                </td>
                <td>
                  <button
                    className="link"
                    onClick={() => showBatch(String(r.batch))}
                  >
                    {batchLabel(r.batch)}
                  </button>
                </td>
                <td>
                  <span className={"qr-tag " + r.phase}>{labels[r.phase]}</span>
                </td>
                <td>{r.location || (r.eta ? "预计 " + r.eta : "—")}</td>
                <td>
                  {r.oid ? (
                    <>
                      {r.phase === "void"
                        ? "原订单"
                        : r.phase === "used"
                          ? "已使用"
                          : "已分配"}{" "}
                      · <code>{r.oid}</code>
                    </>
                  ) : (
                    "—"
                  )}
                </td>
                <td>
                  {new Date(r.updated).toLocaleString("zh-CN", {
                    month: "2-digit",
                    day: "2-digit",
                    hour: "2-digit",
                    minute: "2-digit",
                  })}
                </td>
                <td>
                  {r.oid && r.phase !== "void" ? (
                    <button onClick={() => open("replace", r)}>补换码</button>
                  ) : (
                    r.note || "—"
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {!rows.length && (
        <p>
          {data ? "暂无匹配贴片，可生成新批次或更改筛选。" : "正在读取库存…"}
        </p>
      )}
      <div className="qr-line qr-footer">
        共 {data?.total ?? 0} 枚 · 第 {offset / 50 + 1} 页
        <button
          disabled={!offset}
          onClick={() => {
            page(offset - 50);
            select([]);
          }}
        >
          上一页
        </button>
        <button
          disabled={offset + 50 >= (data?.total || 0)}
          onClick={() => {
            page(offset + 50);
            select([]);
          }}
        >
          下一页
        </button>
      </div>
      <dialog
        ref={dialog}
        className="qr-dialog"
        aria-label="贴片操作"
        onCancel={(e) => {
          if (busy) e.preventDefault();
        }}
        onClose={() => choose(undefined)}
      >
        {op && (
          <form
            key={op}
            onSubmit={(e) => {
              e.preventDefault();
              submit(new FormData(e.currentTarget));
            }}
          >
            <h2>{titles[op]}</h2>
            {op === "generate" ? (
              <label>
                生成数量（1–1000 枚）
                <input
                  name="count"
                  type="number"
                  defaultValue="50"
                  required
                  min={1}
                  max={1000}
                />
              </label>
            ) : op === "replace" ? (
              <>
                <p>
                  {serial(action!.row!.id)} · {action!.row!.oid}
                </p>
                <p>
                  原码将永久失效。已通过质检的订单会立即启用新码，原回忆空间和密码保持不变。
                </p>
                <label>
                  扫描未分配的在库新贴片
                  <input
                    name="scan"
                    required
                    placeholder="扫码枪输入或粘贴完整链接"
                  />
                </label>
              </>
            ) : (
              <p>{target}</p>
            )}
            {op === "export" && (
              <p>
                每枚一份 28 mm 圆形 SVG，附
                labels.csv。请供应商按编号排列，在离型纸上标号。仅限未入库贴片，请勿重复印制。
              </p>
            )}
            {op === "making" && (
              <label>
                预计到货日（选填）
                <input name="eta" type="date" />
              </label>
            )}
            {op === "receive" && (
              <label>
                验收合格，存放库位
                <input
                  name="location"
                  required
                  maxLength={60}
                  placeholder="例如 A 柜 02 层第 1 盒"
                />
              </label>
            )}
            {(op === "replace" || op === "void") && (
              <label>
                原因（永久作废原码）
                <input name="note" required maxLength={150} />
              </label>
            )}
            {issue && <p role="alert">{issue}</p>}
            <div className="qr-line">
              <button
                type="button"
                disabled={busy}
                onClick={() => dialog.current?.close()}
              >
                取消
              </button>
              <button className="primary" disabled={busy}>
                {busy ? "处理中…" : "确认" + titles[op]}
              </button>
            </div>
          </form>
        )}
      </dialog>
    </article>
  );
}

export function StickerCheck({
  id,
  item,
  stage,
  revision,
  api,
  refresh,
}: {
  id: string;
  item?: Sticker | null;
  stage: string;
  revision: number;
  api: API;
  refresh: () => Promise<void>;
}) {
  const [busy, wait] = useState(false),
    [error, fail] = useState("");
  const ship = stage === "packing";
  const legacy = item?.batch === -1;
  async function send(form: FormData) {
    if (busy) return;
    wait(true);
    fail("");
    try {
      if (!item) await api("admin/qr/reserve", { order: id });
      else
        await api("orders/" + id + "/" + (ship ? "ship" : "bind-qr"), {
          revision,
          code: String(form.get("code") || "").trim(),
          ...(ship
            ? { tracking: String(form.get("tracking") || "").trim() }
            : { cost: Number(form.get("cost")) }),
        });
      await refresh();
    } catch (e) {
      fail(e instanceof Error ? e.message : "操作失败，请刷新");
    } finally {
      wait(false);
    }
  }
  return (
    <form
      className="qr-check"
      onSubmit={(e) => {
        e.preventDefault();
        send(new FormData(e.currentTarget));
      }}
    >
      <div>
        <ScanLine size={17} />{" "}
        <strong>
          {item
            ? serial(item.id) + " · " + batchLabel(item.batch)
            : "历史订单尚未分配贴片"}
        </strong>
        {item && (
          <span>
            {labels[item.phase]} ·{" "}
            {item.location ||
              (item.eta ? "预计 " + item.eta + " 到货" : "未登记库位")}
          </span>
        )}
      </div>
      {!item ? (
        <button disabled={busy}>分配贴片</button>
      ) : !legacy && item.phase !== (ship ? "used" : "ready") ? (
        <p>
          此码尚未入库。请在<a href="#qr">二维码管理</a>
          登记入库，或扫码更换为现货。
        </p>
      ) : (
        <>
          <div>
            {ship ? (
              <input
                aria-label="物流单号"
                name="tracking"
                required
                placeholder="物流单号"
              />
            ) : (
              <input
                aria-label="实际生产成本（分）"
                name="cost"
                type="number"
                required
                min={0}
                step={1}
                placeholder="实际生产成本（分）"
              />
            )}
            {(ship || !legacy) && (
              <input
                name="code"
                aria-label="实物二维码"
                required
                placeholder={
                  ship ? "粘贴后再扫底座完整链接" : "扫描待贴二维码完整链接"
                }
              />
            )}
            <button disabled={busy} className="primary">
              {ship ? "核码发货" : legacy ? "质检通过" : "质检通过并核码"}
            </button>
          </div>
          <small>
            {ship
              ? "请核对成品与收件信息，扫码发货。"
              : "确认外观和尺寸合格后核码，核对通过再贴到底座。扫码枪或粘贴链接均可。"}
          </small>
        </>
      )}
      {error && <p role="alert">{error}</p>}
    </form>
  );
}
