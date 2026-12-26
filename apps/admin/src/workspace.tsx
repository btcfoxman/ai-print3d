import { useState } from "react";
import {
  QrCode,
  Box,
  HardDrive,
  ClipboardList,
  Users,
  ListChecks,
  Settings,
  Store,
  ScrollText,
  SlidersHorizontal,
  RefreshCw,
  LogOut,
  Search,
  Workflow,
  Images,
  PackageCheck,
  Printer,
  Truck,
  Clock3,
  AlertCircle,
} from "lucide-react";

const pages = [
  ["orders", "订单履约", ClipboardList],
  ["qr", "二维码管理", QrCode],
  ["users", "注册用户", Users],
  ["jobs", "AI任务与日志", ListChecks],
  ["settings", "AI 设置", SlidersHorizontal],
  ["system", "系统配置", Settings],
] as const;
export type Page = (typeof pages)[number][0] | "logs" | "node-logs";
export function currentPage(): Page {
  const id = location.hash.slice(1).split("/")[0];
  if (id === "logs" || id === "node-logs") return id;
  if (id === "sales") return "system";
  return (
    pages.find(([id]) => id === location.hash.slice(1).split("/")[0])?.[0] ||
    "orders"
  );
}
export function Header({
  page,
  refresh,
  launch,
}: {
  page: Page;
  refresh: () => void;
  launch: any;
}) {
  return (
    <header className="topnav">
      <a className="brand" href="#orders">
        <Box size={23} strokeWidth={2.2} />
        Print3D
      </a>
      <nav aria-label="生产管理">
        {pages.map(([id, label, Icon]) => (
          <a
            key={id}
            href={"#" + id}
            aria-current={
              (page === "logs" || page === "node-logs" ? "jobs" : page) === id
                ? "page"
                : undefined
            }
          >
            <Icon size={16} />
            {label}
          </a>
        ))}
      </nav>
      <div className="account">
        <a href="#system/sales" className="quota">
          <i className={launch.sales ? "on" : ""} />
          {launch.sales ? "今日余量 " + launch.remaining + " / 2" : "预约模式"}
        </a>
        <button onClick={refresh} title="刷新数据" aria-label="刷新数据">
          <RefreshCw size={16} />
        </button>
        <button
          onClick={() => {
            sessionStorage.removeItem("adminKey");
            location.reload();
          }}
        >
          <LogOut size={16} />
          退出
        </button>
      </div>
    </header>
  );
}
export function SectionNav({
  page,
  sales,
  s3c,
}: {
  page: Page;
  sales: boolean;
  s3c: boolean;
}) {
  const links =
    page === "system"
      ? ([
          ["#system", "PC 节点", Printer, !sales && !s3c],
          ["#system/s3c", "S3C存储配置", HardDrive, s3c],
          ["#system/sales", "开售管理", Store, sales],
        ] as const)
      : ([
          ["#jobs", "AI 任务", ListChecks, page === "jobs"],
          ["#logs", "调用日志", ScrollText, page === "logs"],
          ["#node-logs", "PC 节点日志", Printer, page === "node-logs"],
        ] as const);
  return (
    <nav
      className="section-nav"
      aria-label={page === "system" ? "系统配置" : "AI任务与日志"}
    >
      {links.map(([href, label, Icon, active]) => (
        <a key={href} href={href} aria-current={active ? "page" : undefined}>
          <Icon size={16} />
          {label}
        </a>
      ))}
    </nav>
  );
}
const stages: Record<string, string> = {
  pending: "待付款",
  paid: "待传照片",
  drawing: "生成造型",
  preview: "待确认",
  modeling: "建模中",
  model_downloading: "模型已生成 · 下载校验中",
  model_wait: "模型已生成 · 等待重新下载",
  model_download_failed: "模型已生成 · 文件异常",
  model_failed: "建模异常",
  review: "待审核",
  refine_review: "精修待审",
  slice_review: "切片待审",
  refining: "待精修",
  slicing: "待切片",
  queued: "待打印",
  printing: "打印中",
  clear_bed: "待清床",
  quality: "待质检",
  packing: "待发货",
  shipped: "已发货",
  received: "已收货",
  completed: "已完成",
  refund_review: "退款审核",
  refunded: "已退款",
  paused: "已暂停",
  expired: "已关闭",
  queued_job: "排队中",
  retry_wait: "等待重试",
  running: "运行中",
  failed: "失败",
  done: "已完成",
  superseded: "已替换",
};
export function Status({
  stage,
  transfer,
}: {
  stage: string;
  transfer?: string | null;
}) {
  if (
    stage === "modeling" ||
    stage === "running" ||
    stage === "queued_job" ||
    stage === "retry_wait"
  ) {
    if (transfer === "running") stage = "model_downloading";
    if (transfer === "queued") stage = "model_wait";
  }
  if ((stage === "model_failed" || stage === "failed") && transfer === "failed")
    stage = "model_download_failed";
  const tone = [
    "model_download_failed",
    "model_failed",
    "refund_review",
    "failed",
  ].includes(stage)
    ? "red"
    : [
          "pending",
          "review",
          "quality",
          "packing",
          "refine_review",
          "slice_review",
          "refining",
          "slicing",
          "queued",
          "preview",
          "model_wait",
          "retry_wait",
        ].includes(stage)
      ? "amber"
      : [
            "model_downloading",
            "modeling",
            "drawing",
            "printing",
            "running",
            "shipped",
            "paid",
            "clear_bed",
            "queued_job",
          ].includes(stage)
        ? "blue"
        : ["completed", "received", "done"].includes(stage)
          ? "green"
          : "gray";
  return <span className={"tag " + tone}>{stages[stage] || stage}</span>;
}
const groups = [
  ["全部订单", [], ClipboardList],
  ["待付款", ["pending"], Clock3],
  ["定制中", ["paid", "drawing", "preview", "modeling"], Box],
  ["待审核", ["review"], PackageCheck],
  [
    "打印生产",
    [
      "refine_review",
      "slice_review",
      "refining",
      "slicing",
      "queued",
      "printing",
      "clear_bed",
      "quality",
    ],
    Printer,
  ],
  ["待发货", ["packing"], Truck],
  ["需处理", ["model_failed", "refund_review", "paused"], AlertCircle],
] as const;
const provider: Record<string, string> = {
  wechat: "微信",
  stripe: "Stripe",
  alipay: "支付宝",
};
export function OrderList({
  orders,
  inspect,
  manageSpace,
}: {
  orders: any[];
  inspect: (id: string) => void;
  manageSpace: (id: string) => void;
}) {
  const [group, select] = useState(0),
    [stage, setStage] = useState(""),
    [query, search] = useState(""),
    [page, go] = useState(0);
  const valid = (o: any, i: number) =>
    !i ||
    (groups[i][1] as readonly string[]).includes(o.stage) ||
    (i === 6 && !!(o.duplicate || o.needs_address));
  const rows = orders.filter(
    (o) =>
      valid(o, group) &&
      (!stage || o.stage === stage) &&
      [
        o.id,
        o.buyer,
        o.checkout_id,
        o.stage,
        stages[o.stage],
        o.engraving,
        o.people + "人",
        o.remark ? "手动补单" : "",
        o.remark,
        provider[o.provider],
      ].some((v) => v?.toLowerCase().includes(query.trim().toLowerCase())),
  );
  const size = 20,
    pages = Math.max(1, Math.ceil(rows.length / size)),
    at = Math.min(page, pages - 1);
  function reset() {
    go(0);
  }
  return (
    <>
      <div className="group-tabs" aria-label="订单分类">
        {groups.map(([label, , Icon], i) => (
          <button
            key={label}
            aria-pressed={i === group && !stage}
            onClick={() => {
              select(i);
              setStage("");
              reset();
            }}
          >
            <Icon size={17} />
            {label}
            <b>{orders.filter((o) => valid(o, i)).length}</b>
          </button>
        ))}
      </div>
      <article className="orders">
        <div className="tools">
          <h1>订单与履约</h1>
          <label className="search">
            <Search size={16} />
            <input
              type="search"
              value={query}
              placeholder="账号、订单号、人数或状态"
              aria-label="搜索订单"
              onChange={(e) => {
                search(e.target.value);
                reset();
              }}
            />
          </label>
          <select
            value={stage}
            aria-label="订单状态"
            onChange={(e) => {
              setStage(e.target.value);
              select(0);
              reset();
            }}
          >
            <option value="">全部状态</option>
            {Object.entries(stages)
              .filter(([v]) => orders.some((o) => o.stage === v))
              .map(([v, name]) => (
                <option key={v} value={v}>
                  {name}
                </option>
              ))}
          </select>
          <button
            onClick={() => {
              setStage("");
              search("");
              select(0);
              reset();
            }}
          >
            重置
          </button>
        </div>
        <div className="table-scroll">
          <table className="order-table">
            <thead>
              <tr>
                {[
                  "订单号 / 下单时间",
                  "买家账号",
                  "商品 / 刻字",
                  "金额 / 渠道",
                  "订单状态",
                  "操作",
                ].map((h) => (
                  <th key={h}>{h}</th>
                ))}
              </tr>
            </thead>
            <tbody>
              {rows.slice(at * size, (at + 1) * size).map((o) => {
                return (
                  <tr key={o.id}>
                    <td>
                      <code>{o.id}</code>
                      <small>
                        {new Date(o.created).toLocaleString("zh-CN", {
                          hour12: false,
                        })}
                      </small>
                    </td>
                    <td className="buyer">
                      {o.buyer ||
                        (o.provider === "wechat" ? "微信用户" : "账号不可用")}
                    </td>
                    <td>
                      {o.people || 1} 人款{" "}
                      {o.style === "clay"
                        ? "· 黏土"
                        : o.style === "chibi"
                          ? "· Q 版"
                          : ""}
                      <small>{o.engraving || "未刻字"}</small>
                    </td>
                    <td>
                      <b>
                        {o.currency === "cny" ? "¥" : "$"}
                        {(o.price / 100).toFixed(2)}
                      </b>
                      <small>
                        {o.remark
                          ? "手动补单"
                          : provider[o.provider] || o.provider}
                      </small>
                    </td>
                    <td>
                      <Status stage={o.stage} transfer={o.modelTransfer} />
                      {o.needs_address && <small>待补地址</small>}
                      {o.nodeActive && <small>PC 任务处理中</small>}
                    </td>
                    <td>
                      <div className="order-actions">
                        <button className="order-steps" onClick={() => inspect(o.id)}>
                          <Workflow size={15} />
                          订单步骤
                        </button>
                        <button
                          className="order-space"
                          disabled={o.downloads == null || o.space_deleted}
                          title={o.space_deleted ? "空间已注销" : o.downloads == null ? "付款后开通空间" : "空间管理"}
                          onClick={() => manageSpace(o.id)}
                        >
                          <Images size={15} />
                          {o.space_deleted ? "空间已注销" : "空间管理"}
                        </button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        {!rows.length && (
          <div className="empty">
            <ClipboardList size={26} />
            {orders.length ? "没有符合条件的订单" : "当前没有订单"}
          </div>
        )}
        <footer>
          共 {rows.length} 笔 · 最近 {orders.length} 笔中筛选
          <span>
            {at + 1} / {pages}
          </span>
          <button
            disabled={at === 0}
            onClick={() => {
              go(at - 1);
            }}
          >
            上一页
          </button>
          <button
            disabled={at === pages - 1}
            onClick={() => {
              go(at + 1);
            }}
          >
            下一页
          </button>
        </footer>
      </article>
    </>
  );
}

export function Shipping({
  load,
}: {
  load: () => Promise<Record<string, string> | null>;
}) {
  const [address, setAddress] = useState(""),
    [busy, lock] = useState(false);
  return (
    <>
      <button
        disabled={busy}
        onClick={async () => {
          if (address) {
            setAddress("");
            return;
          }
          lock(true);
          try {
            const data = await load();
            const d = Object.fromEntries(
              Object.entries(data || {}).map(([k, v]) => [k.toLowerCase(), v]),
            );
            setAddress(
              [d.name, d.phone, d.state, d.city, d.street, d.zip]
                .filter(Boolean)
                .join("  ") ||
                Object.values(d).join("  ") ||
                "尚无收件信息",
            );
          } catch {
            setAddress("读取失败，请稍后重试");
          } finally {
            lock(false);
          }
        }}
      >
        {address ? "隐藏收件信息" : "收件信息"}
      </button>
      {address && <span className="address">{address}</span>}
    </>
  );
}
