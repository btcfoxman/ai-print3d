import { useState, useEffect, useRef } from "react";
import { createRoot } from "react-dom/client";
import { io } from "socket.io-client";
import { Box, LogOut } from "lucide-react";
import "./style.css";
import { AICalls, CallResult } from "./ai-calls";
const actions: Record<string, string[]> = {
  review: ["approve", "审核通过"],
  queued: ["print", "登记开打"],
  printing: ["finish", "打印完成"],
  clear_bed: ["clear", "已人工清床"],
  quality: ["bind-qr", "质检通过并生成码"],
  packing: ["ship", "核码发货"],
  model_failed: ["retry", "重试建模"],
  refund_review: ["refunded", "确认已原路退款"],
};
function AISettings({
  api,
  refresh,
}: {
  api: (path: string, body?: unknown) => Promise<Response>;
  refresh: () => Promise<void>;
}) {
  const [data, set] = useState<{
    configured: boolean;
    base: string;
    models: Record<string, string>;
  }>();
  const [message, say] = useState(""),
    [busy, lock] = useState(false);
  useEffect(() => {
    api("admin/ai")
      .then((r) => r.json())
      .then(set)
      .catch(() => say("无法读取模型配置"));
  }, []);
  async function check(form: HTMLFormElement, save: boolean) {
    lock(true);
    say("正在核对模型权限…");
    try {
      const response = await api("admin/ai", {
        ...Object.fromEntries(new FormData(form)),
        save,
      });
      if (save) {
        set(await response.json());
        form.querySelector<HTMLInputElement>("[name=key]")!.value = "";
        await refresh();
      }
      say(
        save
          ? "已保存，后续任务将使用新配置。"
          : "三个模型均在可用列表中。未发起生成，配置尚未保存。",
      );
    } catch (e) {
      say((e as Error).message);
    } finally {
      lock(false);
    }
  }
  return (
    <article>
      <details>
        <summary>
          AI 模型设置 · IAPI　
          {data ? (data.configured ? "已配置" : "待配置") : message || "读取中"}
        </summary>
        {data && (
          <form
            className="models"
            onSubmit={(e) => {
              e.preventDefault();
              check(e.currentTarget, true);
            }}
          >
            <label>
              接口地址（Base URL）
              <input
                type="url"
                required
                disabled={busy}
                name="base"
                defaultValue={data.base}
                placeholder="https://iapi.si/v1"
              />
            </label>
            <p>
              更改地址时请重新填写对应密钥。请使用兼容 IAPI 的公网 HTTPS 地址。
            </p>
            <p>
              文本生成提示词，图像先生成彩图，再以彩图生成白模，两次独立计费，视频生成可选片头。建模补图也使用这里的图像模型。
            </p>
            <div>
              {[
                ["text", "文本模型"],
                ["image", "图像模型"],
                ["video", "视频模型"],
              ].map(([name, title]) => (
                <label key={name}>
                  {title}
                  <input
                    disabled={busy}
                    name={name}
                    required
                    defaultValue={data.models[name]}
                  />
                </label>
              ))}
            </div>
            <label>
              IAPI 密钥
              <input
                type="password"
                disabled={busy}
                name="key"
                autoComplete="off"
                placeholder={
                  data.configured ? "留空保留原密钥" : "填写 API Key"
                }
              />
            </label>
            <button
              disabled={busy}
              type="button"
              onClick={(e) => check(e.currentTarget.form!, false)}
            >
              检查模型权限
            </button>
            <button disabled={busy}>验证并保存</button>
            <p role="status">{message}</p>
          </form>
        )}
      </details>
    </article>
  );
}
const viewLabels: Record<string, string> = {
  back: "背面",
  left: "左侧",
  right: "右侧",
  top: "顶部",
  bottom: "底部",
};
function ModelSettings({
  api,
}: {
  api: (path: string, body?: unknown) => Promise<Response>;
}) {
  const [saved, setSaved] = useState<{
    model: string;
    base: string;
    configured: boolean;
    directions: string[];
  }>();
  const [directions, choose] = useState<string[]>([]);
  const [busy, lock] = useState(false);
  const [message, say] = useState("");
  useEffect(() => {
    api("admin/model")
      .then((r) => r.json())
      .then((data) => {
        setSaved(data);
        choose(data.directions);
      })
      .catch(() => say("无法读取建模设置"));
  }, []);
  async function save() {
    lock(true);
    say("正在检查建模权限…");
    try {
      const r = await api("admin/model", { directions });
      setSaved(await r.json());
      say("已验证权限并保存，仅对之后确认的造型生效。");
    } catch (e) {
      say((e as Error).message);
    } finally {
      lock(false);
    }
  }
  return (
    <article>
      <details>
        <summary>
          3D 建模 ·{" "}
          {saved
            ? saved.configured
              ? saved.directions.length
                ? saved.directions.length + 1 + " 视图"
                : "单图"
              : "待配置密钥"
            : message || "读取中"}
        </summary>
        {saved && (
          <>
            <p>
              {saved.base} · {saved.model} · GLB
            </p>
            <p>
              正面始终使用确认版本的白模原图。勾选任一方向，AI
              仅生成一张六宫格，系统切分后将六张小图保存至
              S3。正面小图仅供检查。
            </p>
            <fieldset className="angles" disabled={busy}>
              <legend>建模时附带的视角</legend>
              {Object.entries(viewLabels).map(([side, title]) => (
                <label key={side}>
                  <input
                    type="checkbox"
                    checked={directions.includes(side)}
                    onChange={(e) => {
                      choose(
                        e.target.checked
                          ? [...directions, side]
                          : directions.filter((d) => d !== side),
                      );
                      say("");
                    }}
                  />
                  {title}
                </label>
              ))}
            </fieldset>
            <p aria-live="polite">
              {directions.length
                ? "每单增加 1 次六宫格生图费用，提交白模原图和 " +
                  directions.length +
                  " 个补充视角。"
                : "仅使用正面，无额外补图费用。"}
            </p>
            <button disabled={busy || !saved.configured} onClick={save}>
              验证权限并保存
            </button>
            <p role="status">
              {saved.configured ? message : "请在服务器配置独立的 AIID_KEY。"}
            </p>
          </>
        )}
      </details>
    </article>
  );
}
type Buyer = {
  id: string;
  login: string;
  created: string;
  orders: number;
  spaces: number;
  downloads: number;
  space_ids: string[];
};
function CustomerList({
  api,
  total,
  spaces,
  downloads,
  show,
}: {
  downloads: number;
  show: (id: string) => void;
  api: (path: string, body?: unknown) => Promise<Response>;
  total: number;
  spaces: number;
}) {
  const [expanded, setExpanded] = useState(false),
    [page, setPage] = useState(0),
    [query, search] = useState(""),
    [revision, reload] = useState(0);
  const [list, setList] = useState<{ total: number; users: Buyer[] }>(),
    [error, setError] = useState(false);
  useEffect(() => {
    if (!expanded) return;
    let active = true;
    setError(false);
    setList(undefined);
    api("admin/customers", { query, page })
      .then((r) => r.json())
      .then((data) => {
        if (active) setList(data);
      })
      .catch(() => {
        if (active) setError(true);
      });
    return () => {
      active = false;
    };
  }, [expanded, page, query, revision, total, spaces, downloads]);
  return (
    <article className="customers">
      <details onToggle={(e) => setExpanded(e.currentTarget.open)}>
        <summary>注册用户列表 · {total} 人</summary>
        <p>
          按注册时间倒序显示。有效空间按购买人统计，包含已转交的空间，已注销的空间不计入。上方空间总数包含微信小程序订单。累计下载数包括空间管理人和管理员成功下载的文件，注销后保留历史计数。播放与预览不计入。
        </p>
        <form
          onSubmit={(e) => {
            e.preventDefault();
            search(
              String(new FormData(e.currentTarget).get("query") || "").trim(),
            );
            setPage(0);
            reload((n) => n + 1);
          }}
        >
          <input
            type="search"
            aria-label="搜索注册用户"
            placeholder="邮箱或手机号"
            name="query"
            maxLength={254}
          />
          <button>搜索</button>
          <button
            type="button"
            onClick={(e) => {
              e.currentTarget.form?.reset();
              search("");
              setPage(0);
              reload((n) => n + 1);
            }}
          >
            重置
          </button>
        </form>
        {error ? (
          <p role="alert">无法读取用户，请稍后重试。</p>
        ) : !list ? (
          <p>正在读取…</p>
        ) : (
          <>
            {list.users.length === 0 ? (
              <p>没有匹配的注册用户</p>
            ) : (
              <div className="user-table">
                <table>
                  <thead>
                    <tr>
                      <th>注册账号</th>
                      <th>注册时间</th>
                      <th>订单数</th>
                      <th>有效空间数</th>
                      <th>累计下载数</th>
                      <th>空间文件</th>
                    </tr>
                  </thead>
                  <tbody>
                    {list.users.map((u) => (
                      <tr key={u.id}>
                        <td>{u.login}</td>
                        <td>{new Date(u.created).toLocaleString("zh-CN")}</td>
                        <td>{u.orders}</td>
                        <td>{u.spaces}</td>
                        <td>{u.downloads}</td>
                        <td>
                          {u.space_ids?.length
                            ? u.space_ids.map((id) => (
                                <button
                                  title={id}
                                  key={id}
                                  onClick={() => show(id)}
                                >
                                  …{id.slice(-8)}
                                </button>
                              ))
                            : "—"}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
            <p>
              共 {list.total} 人　{page + 1} /{" "}
              {Math.max(1, Math.ceil(list.total / 25))} 页
            </p>
            {list.total > 25 && (
              <>
                <button disabled={page === 0} onClick={() => setPage(page - 1)}>
                  上一页
                </button>
                <button
                  disabled={(page + 1) * 25 >= list.total}
                  onClick={() => setPage(page + 1)}
                >
                  下一页
                </button>
              </>
            )}
          </>
        )}
      </details>
    </article>
  );
}
function Admin() {
  const [key, auth] = useState(sessionStorage.getItem("adminKey") || ""),
    [data, set] = useState<any>(),
    [msg, say] = useState(""),
    [query, search] = useState(""),
    [target, selectOrder] = useState<{
      id: string;
      price: number;
      stage: string;
    }>(),
    [remark, setRemark] = useState(""),
    [saving, setSaving] = useState(false),
    [problem, setProblem] = useState(""),
    [notice, setNotice] = useState("");
  const [trace, selectTrace] = useState<{ id: number }>();
  const [space, setSpace] = useState<{
    id: string;
    downloads: number;
    files: { kind: string; key: string; created: string; storage: string }[];
  }>();
  const library = useRef<HTMLDialogElement>(null);
  async function openSpace(id: string) {
    try {
      const data = await (await api("spaces/" + id)).json();
      setSpace(data);
      library.current?.showModal();
    } catch {
      say("无法加载空间，请刷新后重试。");
    }
  }
  const modal = useRef<HTMLDialogElement>(null);
  function startPayment(o: { id: string; price: number; stage: string }) {
    selectOrder(o);
    setNotice("");
    setProblem("");
    setRemark("");
    modal.current?.showModal();
  }
  async function confirmPayment() {
    if (!target || saving || !remark.trim()) return;
    setSaving(true);
    setProblem("");
    try {
      const result = await (
        await api("admin/orders/" + target.id + "/manual-payment", {
          remark: remark.trim(),
        })
      ).json();
      const text =
        result.status === "online"
          ? "支付宝已付款，已按原渠道入账。请核对是否还收到转账。"
          : result.status === "already_paid"
            ? "该订单已补单，未重复入账。"
            : "补单成功，顾客可在原订单继续定制。";
      setNotice(target.id + " · " + text);
      modal.current?.close();
      setRemark("");
      await refresh();
    } catch (e) {
      setProblem(e instanceof Error ? e.message : "补单失败，请核对订单状态。");
    } finally {
      setSaving(false);
    }
  }
  async function api(path: string, body?: any) {
    const r = await fetch("/api/v1/" + path, {
      method: body ? "POST" : "GET",
      headers: {
        Authorization: "Bearer " + key,
        "Content-Type": "application/json",
      },
      body: body && JSON.stringify(body),
    });
    if (!r.ok) {
      const info = await r.json().catch(() => ({}));
      throw Error(
        (path.endsWith("/manual-payment") ||
          path === "admin/ai" ||
          path === "admin/model") &&
          info.error
          ? info.error
          : "权限不足、数据不匹配或状态已变化",
      );
    }
    return r;
  }
  async function refresh() {
    try {
      const [orders, launch] = await Promise.all(
        ["admin/orders", "admin/launch"].map(async (path) =>
          (await api(path)).json(),
        ),
      );
      set({ ...orders, launch });
      sessionStorage.setItem("adminKey", key);
      say("");
    } catch (e) {
      say(String(e));
    }
  }
  useEffect(() => {
    if (!key) return;
    refresh();
    const s = io({ path: "/ws/" });
    s.on("updated", refresh);
    const timer = setInterval(refresh, 60000);
    return () => {
      clearInterval(timer);
      s.close();
    };
  }, [key]);
  async function execute(id: string, a: string) {
    const b: any = {};
    if (a === "ship") {
      b.code = prompt("扫描底座二维码")?.split("/").pop();
      b.tracking = prompt("物流单号");
      if (!b.code || !b.tracking) return;
    } else if (a === "bind-qr") {
      const c = prompt("录入实际生产成本（人民币分）");
      if (!c) return;
      b.cost = Number(c);
    } else if (a === "retry") {
      if (
        !confirm(
          "将复用已有补图和可恢复的任务。上游已明确失败或未返回编号时，重新提交可能产生费用。继续吗？",
        )
      )
        return;
    } else if (!confirm("已实际完成此操作？")) return;
    try {
      await api("orders/" + id + "/" + a, b);
      refresh();
    } catch (e) {
      say(String(e));
    }
  }
  async function checkReason(id: number) {
    try {
      const response = await api("admin/ai/jobs/" + id + "/reason", {});
      const result = await response.json();
      window.alert(result.message);
    } catch {
      say("无法查询，请按原请求 ID 核对上游记录。");
    }
  }
  async function whitePreview(order: { id: string; preview: string }) {
    if (
      !confirm(
        "将使用当前彩图生成白模，可能产生一次费用。若上次未通过内容审核，请先核实参考图和提示词，避免原样重复提交。确认继续？",
      )
    )
      return;
    try {
      await api("orders/" + order.id + "/white-preview", {
        preview: order.preview,
      });
      await refresh();
    } catch (e) {
      say(String(e));
    }
  }
  async function asset(p: string, name: string) {
    try {
      const url = URL.createObjectURL(await (await api(p)).blob());
      const a = document.createElement("a");
      a.href = url;
      a.download = name;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 30000);
      if (p.startsWith("downloads/")) {
        setSpace((s) => (s ? { ...s, downloads: s.downloads + 1 } : s));
        await refresh();
      }
    } catch (e) {
      say(String(e));
    }
  }
  if (!data)
    return (
      <form
        onSubmit={(e) => {
          e.preventDefault();
          const v = String(new FormData(e.currentTarget).get("key"));
          if (v === key) refresh();
          auth(v);
        }}
      >
        <Box size={42} />
        <h1>Print3D 生产工作台</h1>
        <p>使用服务器配置的管理令牌登录</p>
        <input type="password" required name="key" placeholder="管理令牌" />
        <button>登录</button>
        <p>{msg}</p>
      </form>
    );
  return (
    <main>
      <header>
        <Box /> Print3D　生产管理
        <button
          onClick={() => {
            sessionStorage.removeItem("adminKey");
            location.reload();
          }}
        >
          <LogOut size={16} />
          退出
        </button>
      </header>
      <AISettings api={api} refresh={refresh} />
      <ModelSettings api={api} />
      <AICalls api={api} trace={trace} />
      <article>
        <b>
          今日剩余 {data.launch.remaining} / 2 个名额 ·{" "}
          {data.launch.sales ? "收款开关已打开" : "预约模式"}
        </b>
        {["alipay", "cn", "us"].map((region) => (
          <p key={region}>
            {region === "alipay"
              ? "国内独立站 · 支付宝"
              : region === "cn"
                ? "微信小程序"
                : "美国独立站"}
            　
            {data.launch[region]
              ? data.launch.remaining
                ? "可下单"
                : "已满额"
              : "未开售"}
            {data.launch.missing[region].length > 0 &&
              " · 请检查 " + data.launch.missing[region].join("、")}
          </p>
        ))}
        配置检查不验证渠道余额、商户权限或实物交付能力。
      </article>
      <section>
        {[
          ["注册用户", data.customers],
          ["有效空间", data.spaces],
          ["累计下载", data.downloads],
          ["待同步文件", data.pendingStorage],
          ["开售登记", data.waiting],
          ["近期订单", data.orders.length],
          [
            "待打印",
            data.orders.filter((o: any) => o.stage === "queued").length,
          ],
          [
            "异常任务",
            data.jobs.filter((j: any) => j.state === "failed").length,
          ],
        ].map(([k, v]) => (
          <article key={k}>
            {k}
            <strong>{v}</strong>
          </article>
        ))}
      </section>
      <CustomerList
        api={api}
        total={data.customers}
        spaces={data.spaces}
        downloads={data.downloads}
        show={openSpace}
      />
      <dialog
        ref={library}
        className="library"
        aria-label="空间文件"
        onClose={() => setSpace(undefined)}
      >
        <button onClick={() => library.current?.close()}>关闭</button>
        <h2>空间文件</h2>
        <p>HTML 与对应 MP4 下载到同一文件夹即可离线播放。</p>
        <p>
          订单 {space?.id} · 累计下载 {space?.downloads} 次
        </p>
        {space?.files.length === 0 && <p>尚无可下载文件</p>}
        {space?.files.map((f) => (
          <div key={f.key}>
            <button
              onClick={() => asset("downloads/" + f.key, f.kind + "-" + f.key)}
            >
              {f.kind === "video"
                ? "下载成片"
                : f.kind === "html"
                  ? "下载 HTML"
                  : "下载照片"}
            </button>{" "}
            {new Date(f.created).toLocaleString("zh-CN")} ·{" "}
            {f.storage === "s3"
              ? "S3 Center"
              : f.storage === "pending_s3"
                ? "等待同步"
                : "私有卷"}
          </div>
        ))}
        <p role="alert">{msg}</p>
      </dialog>
      <button
        onClick={() => asset("admin/waitlist", "launch-notifications.json")}
      >
        导出开售登记
      </button>
      <dialog
        ref={modal}
        aria-labelledby="payment-title"
        onCancel={(e) => {
          if (saving) e.preventDefault();
        }}
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            confirmPayment();
          }}
        >
          <h2 id="payment-title">手动补单</h2>
          <p className="oid">订单 {target?.id}</p>
          <strong>¥{((target?.price ?? 0) / 100).toFixed(2)}</strong>
          <p>
            请核实转账已到账，并提醒顾客停止支付宝付款。确认后原订单将标为已付款。
          </p>
          {target?.stage === "expired" && (
            <p className="warning">
              原订单已关闭。补单将占用今天一个名额，请通知顾客在原订单重新填写收件地址。
            </p>
          )}
          <label>
            补单备注
            <input
              required
              autoFocus
              value={remark}
              maxLength={200}
              disabled={saving}
              placeholder="例如：客服已核实微信转账到账"
              onChange={(e) => setRemark(e.target.value)}
            />
          </label>
          {problem && (
            <p className="warning" role="alert">
              {problem}
            </p>
          )}
          <div className="pay-actions">
            <button
              type="button"
              className="secondary"
              disabled={saving}
              onClick={() => modal.current?.close()}
            >
              取消
            </button>
            <button type="submit" disabled={saving || !remark.trim()}>
              {saving ? "核对中…" : "确认收款并补单"}
            </button>
          </div>
        </form>
      </dialog>
      <h2>订单与履约</h2>
      {notice && (
        <p className="payment-note" role="status">
          {notice}
        </p>
      )}
      {data.orders
        .filter((o: any) => o.duplicate)
        .map((o: any) => (
          <p role="alert" key={o.id} className="warning">
            请核对重复收款 · {o.id} 已手动补单，支付宝随后也确认付款。流水{" "}
            {o.duplicate}。请先核对两笔款项再处理退款。
          </p>
        ))}
      <input
        value={query}
        placeholder="账号、订单号、人数或状态"
        onChange={(e) => search(e.target.value)}
      />
      <p>{msg}</p>
      {data.orders.length === 0 && <p>当前没有订单</p>}
      {data.orders
        .filter((o: any) =>
          [
            o.id,
            o.buyer,
            (o.people || 1) + "人",
            o.checkout_id,
            o.stage,
            o.remark ? "手动补单" : "",
            o.stage === "pending"
              ? "待付款"
              : o.stage === "expired"
                ? "已关闭"
                : "",
          ].some((s) => s?.includes(query.trim())),
        )
        .map((o: any) => (
          <article key={o.id}>
            <b>
              {o.id} · {o.provider} · {o.stage}
            </b>
            　{o.currency.toUpperCase()} {o.price / 100}　{o.style}　铭牌{" "}
            {o.engraving}
            <p className="oid">
              <b>{o.people || 1} 人款</b>
              {o.people === 6 ? " · 前后各三人错排" : ""} · 高{" "}
              {data.launch.products?.[(o.people || 1) - 1]?.height} mm · 底座宽{" "}
              {data.launch.products?.[(o.people || 1) - 1]?.width} mm · 切片参数{" "}
              <code>--people {o.people || 1}</code>
            </p>
            <p className="oid">
              {o.space_deleted && "回忆空间已注销 · "}
              {o.buyer ||
                (o.provider === "wechat" ? "微信用户" : "账号不可用")}{" "}
              · {new Date(o.created).toLocaleString("zh-CN")}
              {o.checkout_id && " · 收银台单号 " + o.checkout_id}
            </p>
            {o.remark && (
              <p className="payment-note">
                <b>已手动补单</b> · {o.remark}{" "}
                {o.needs_address && " · 等待顾客补填收件地址"}
              </p>
            )}
            <div>
              {["pending", "expired"].includes(o.stage) &&
                o.provider === "alipay" &&
                o.checkout_id && (
                  <button onClick={() => startPayment(o)}>手动补单</button>
                )}
              {o.downloads != null && !o.space_deleted && (
                <button onClick={() => openSpace(o.id)}>
                  空间文件 · 已下载 {o.downloads} 次
                </button>
              )}
              {o.directions?.length > 0 && (
                <p>
                  六宫格 · S3 已保存 {o.synced} / 6 · 建模附带{" "}
                  {o.directions.map((d: string) => viewLabels[d]).join("、")}　
                  {o.grid && (
                    <button
                      onClick={() =>
                        asset("files/" + o.grid, o.id + "-grid.jpg")
                      }
                    >
                      下载六宫格
                    </button>
                  )}
                  {Object.keys(o.views || {}).map((d) => (
                    <button
                      key={d}
                      onClick={() =>
                        asset("files/" + o.views[d], o.id + "-" + d + ".jpg")
                      }
                    >
                      下载{d === "front" ? "正面小图（仅核对）" : viewLabels[d]}
                    </button>
                  ))}
                </p>
              )}
              {o.model && (
                <button
                  onClick={() =>
                    asset(
                      "files/" + o.model,
                      o.id +
                        "-" +
                        (o.people || 1) +
                        (o.model.endsWith(".glb") ? "p.glb" : "p.stl"),
                    )
                  }
                >
                  下载 {o.model.endsWith(".glb") ? "GLB" : "STL"}
                </button>
              )}
              {o.preview && (
                <>
                  <button
                    onClick={() =>
                      asset(
                        "files/" + o.preview + "?view=color&art=1",
                        o.id + "-color.png",
                      )
                    }
                  >
                    含底座彩图
                  </button>
                  {o.white && (
                    <button
                      onClick={() =>
                        asset("files/" + o.white, o.id + "-front.jpg")
                      }
                    >
                      建模正面原图
                    </button>
                  )}
                  {o.mono_state === "done" ? (
                    <button
                      onClick={() =>
                        asset(
                          "files/" + o.preview + "?view=mono&art=1",
                          o.id + "-mono.jpg",
                        )
                      }
                    >
                      下载 AI 白模
                    </button>
                  ) : ["queued", "running"].includes(o.mono_state) ? (
                    <span>白模生成中</span>
                  ) : (
                    !["drawing", "refund_review", "refunded"].includes(
                      o.stage,
                    ) && (
                      <button onClick={() => whitePreview(o)}>
                        {o.mono_state === "failed" ? "重试白模" : "生成白模"}
                      </button>
                    )
                  )}
                  <button
                    onClick={() => asset("files/" + o.preview, o.id + ".jpg")}
                  >
                    不含底座彩图
                  </button>
                </>
              )}
              {o.code && (
                <button onClick={() => asset("qr/" + o.id, o.id + ".png")}>
                  二维码
                </button>
              )}
              <button
                onClick={async () =>
                  alert(
                    JSON.stringify(
                      (await (await api("orders/" + o.id)).json()).shipping,
                    ),
                  )
                }
              >
                收件信息
              </button>
              {actions[o.stage] && (
                <button onClick={() => execute(o.id, actions[o.stage][0])}>
                  {actions[o.stage][1]}
                </button>
              )}
              {o.stage === "quality" && (
                <button onClick={() => execute(o.id, "reprint")}>重打</button>
              )}
            </div>
          </article>
        ))}
      <h2>最近任务</h2>
      {data.jobs.map((j: any) => (
        <article key={j.id}>
          任务 #{j.id}　{j.oid}　
          {j.kind === "model_grid"
            ? "AI 白模六宫格"
            : j.kind === "mono"
              ? "AI 白模"
              : j.kind}
          　{j.state}　
          <button onClick={() => selectTrace({ id: j.id })}>
            查看调用日志
          </button>
          {["mono", "preview", "model_grid"].includes(j.kind) &&
            j.state === "failed" &&
            j.failure?.includes("The task failed.") &&
            !j.failure.includes("content_blocked") && (
              <button onClick={() => checkReason(j.id)}>查询上游原因</button>
            )}
          {j.kind === "model" && (j.engine || "消耗 " + j.credits + " 积分")}
          <CallResult failure={j.failure} requestID={j.request_id} />
        </article>
      ))}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(<Admin />);
