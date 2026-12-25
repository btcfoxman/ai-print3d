import { useState, useEffect, useRef, useCallback } from "react";
import { createRoot } from "react-dom/client";
import { io } from "socket.io-client";
import { Box, Printer } from "lucide-react";
import "./style.css";
import { external, saveMaterial } from "./external-media";
import { S3Config } from "./s3c";
import { RefinePolicy, PriceBook } from "./ai-usage";
import { NodeVersions } from "./node-versions";
import { NodeLogs } from "./node-logs";
import { OrderMaterials } from "./order-materials";
import {
  Header,
  OrderList,
  SectionNav,
  Shipping,
  currentPage,
} from "./workspace";
import { AICalls, AIJobs } from "./ai-calls";
import { AIStudio, type Requirements } from "./ai-studio";
import "./ai.css";
function AISettings({
  api,
  refresh,
}: {
  api: (path: string, body?: unknown) => Promise<Response>;
  refresh: () => Promise<void>;
}) {
  const [data, set] = useState<{
    active: string;
    provider: string;
    configured: boolean;
    base: string;
    models: Record<string, string>;
  }>();
  const [failed, setFailed] = useState(false);
  const [message, say] = useState(""),
    [busy, lock] = useState(false);
  async function load(provider = "") {
    lock(true);
    say("");
    try {
      set(
        await (
          await api("admin/ai" + (provider ? "?provider=" + provider : ""))
        ).json(),
      );
    } catch {
      setFailed(true);
      say("无法读取模型配置");
    } finally {
      lock(false);
    }
  }
  useEffect(() => {
    load();
  }, []);
  async function check(form: HTMLFormElement, save: boolean) {
    if (!data) return;
    if (
      save &&
      data.active !== data.provider &&
      !confirm(
        "将新任务切换至 " +
          data.provider.toUpperCase() +
          "，已提交任务继续使用原服务商。确认切换？",
      )
    )
      return;
    lock(true);
    setFailed(false);
    say("正在核对模型权限…");
    try {
      const r = await api("admin/ai?provider=" + data.provider, {
        ...Object.fromEntries(new FormData(form)),
        save,
      });
      if (save) {
        set(await r.json());
        const key = form.querySelector<HTMLInputElement>("[name=key]");
        if (key) key.value = "";
        await refresh();
      }
      say(
        save
          ? "已保存，后续任务将使用新配置。"
          : "三个模型均在可用列表中，未发起生成。",
      );
    } catch (e) {
      setFailed(true);
      say((e as Error).message);
    } finally {
      lock(false);
    }
  }
  return (
    <article>
      <h2>
        文本、图像与视频{" "}
        {data && (
          <span className="tag green">
            当前使用 {data.active.toUpperCase()}
          </span>
        )}
      </h2>
      <div className="switcher">
        {["aiid", "iapi"].map((v) => (
          <button
            key={v}
            disabled={busy}
            aria-pressed={data?.provider === v}
            onClick={() => load(v)}
          >
            {v.toUpperCase()}
          </button>
        ))}
      </div>
      {data && (
        <form
          className="models"
          key={data.provider}
          onSubmit={(e) => {
            e.preventDefault();
            check(e.currentTarget, true);
          }}
        >
          <label>
            接口地址
            <input
              name="base"
              type="url"
              defaultValue={data.base}
              readOnly={data.provider === "aiid"}
              required
              disabled={busy}
            />
          </label>
          {data.provider === "iapi" ? (
            <label>
              IAPI 密钥
              <input
                type="password"
                name="key"
                autoComplete="off"
                disabled={busy}
                placeholder={
                  data.configured
                    ? "留空保留，修改地址需重新填写"
                    : "填写 API Key"
                }
              />
            </label>
          ) : (
            <p>
              使用服务器的
              AIID_KEY。切换服务商会保留原配置，已提交的任务继续通过原账号查询。
            </p>
          )}
          {Object.entries({
            text: "文本模型",
            image: "图像模型",
            video: "视频模型",
          }).map(([k, label]) => (
            <label key={k}>
              {label}
              <input
                disabled={busy}
                name={k}
                defaultValue={data.models[k]}
                required
              />
            </label>
          ))}
          <p>
            彩图、白模分别生成。启用多视图后，确认造型时再生成一次六宫格。视频模型仅生成可选片头。
          </p>
          <button
            type="button"
            disabled={busy}
            onClick={(e) => check(e.currentTarget.form!, false)}
          >
            检查模型权限
          </button>
          <button className="primary" disabled={busy}>
            {data.active === data.provider
              ? "验证并保存"
              : "验证并切换到 " + data.provider.toUpperCase()}
          </button>
        </form>
      )}
      {message && <p role={failed ? "alert" : "status"}>{message}</p>}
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
    requirements: Requirements;
    profiles: Record<string, Requirements>;
  }>();
  const [needs, change] = useState<Requirements>({
    geometry_quality: "detailed",
    texture_quality: "detailed",
    smoothness: "smooth",
    texture: false,
  });
  const [engine, selectEngine] = useState("sd3d-3.0");
  const [directions, choose] = useState<string[]>([]);
  const [busy, lock] = useState(false);
  const [message, say] = useState("");
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    api("admin/model")
      .then((r) => r.json())
      .then((data) => {
        setSaved(data);
        choose(data.directions);
        selectEngine(data.model);
        change(data.requirements);
      })
      .catch(() => say("无法读取建模设置"));
  }, []);
  async function save() {
    lock(true);
    setFailed(false);
    say("正在检查建模权限…");
    try {
      const r = await api("admin/model", {
        model: engine,
        directions,
        requirements: needs,
      });
      setSaved(await r.json());
      say("已验证权限并保存，仅对之后确认的造型生效。");
    } catch (e) {
      setFailed(true);
      say((e as Error).message);
    } finally {
      lock(false);
    }
  }
  return (
    <article>
      <details open>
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
            <fieldset className="ai-params" disabled={busy}>
              <label>
                建模模型
                <select
                  value={engine}
                  onChange={(e) => {
                    const k = e.target.value;
                    selectEngine(k);
                    change(saved.profiles[k]);
                    say("");
                    choose(
                      k === "sd3d-3.0"
                        ? saved.model === k
                          ? saved.directions
                          : Object.keys(viewLabels)
                        : [],
                    );
                  }}
                >
                  {Object.keys(saved.profiles).map((k) => (
                    <option key={k}>{k}</option>
                  ))}
                </select>
              </label>
            </fieldset>
            {engine === "sd3d-3.0" ? (
              <>
                <p>
                  正面始终使用确认版本的白模原图。勾选任一方向，AI
                  仅生成一张六宫格，系统切分后将六张小图保存至
                  S3。正面小图仅供检查。
                </p>
                <fieldset className="angles" disabled={busy}>
                  <legend>建模视角 · 正面必选</legend>
                  <button
                    type="button"
                    onClick={() => choose(Object.keys(viewLabels))}
                  >
                    全部六视图
                  </button>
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
              </>
            ) : (
              <p>该模型使用确认版白模原图，仅支持单图。</p>
            )}
            <h3>建模参数</h3>
            <p>
              每个模型单独保存参数。上游按模型能力处理，不支持的参数可能被忽略。
            </p>
            <fieldset className="ai-params" disabled={busy}>
              <label>
                模型精度
                <select
                  value={needs.geometry_quality}
                  onChange={(e) =>
                    change({ ...needs, geometry_quality: e.target.value })
                  }
                >
                  <option value="low">低</option>
                  <option value="standard">标准</option>
                  <option value="detailed">超高</option>
                </select>
              </label>
              <label>
                超精细模式
                <select
                  value={needs.smoothness}
                  onChange={(e) =>
                    change({ ...needs, smoothness: e.target.value })
                  }
                >
                  <option value="smooth">平滑</option>
                  <option value="micro">微细节</option>
                </select>
              </label>
              <label>
                生成纹理
                <select
                  value={String(needs.texture)}
                  onChange={(e) =>
                    change({ ...needs, texture: e.target.value === "true" })
                  }
                >
                  <option value="false">关闭</option>
                  <option value="true">开启</option>
                </select>
              </label>
              <label>
                纹理精度
                <select
                  disabled={!needs.texture}
                  value={needs.texture_quality}
                  onChange={(e) =>
                    change({ ...needs, texture_quality: e.target.value })
                  }
                >
                  <option value="standard">标准</option>
                  <option value="detailed">精细</option>
                </select>
              </label>
            </fieldset>
            <p aria-live="polite">
              {directions.length
                ? "每单增加 1 次六宫格生图费用，提交白模原图和 " +
                  directions.length +
                  " 个补充视角。"
                : "仅使用正面，无额外补图费用。"}
            </p>
            <button
              className="primary"
              disabled={busy || !saved.configured}
              onClick={save}
            >
              验证权限并保存
            </button>
            <p role={failed ? "alert" : "status"}>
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
  const [expanded, setExpanded] = useState(true),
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
      <details open onToggle={(e) => setExpanded(e.currentTarget.open)}>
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
  const [route, navigate] = useState(location.hash);
  const page = currentPage();
  const [, sub = "", ref = ""] = route.split("/");
  const s3c = sub === "s3c";
  const sales = route === "#sales" || sub === "sales";
  const jobID = (s: string) => (/^\d+$/.test(s) ? Number(s) : 0);
  useEffect(() => {
    const sync = () => {
      navigate(location.hash);
      window.scrollTo(0, 0);
    };
    window.addEventListener("hashchange", sync);
    return () => window.removeEventListener("hashchange", sync);
  }, []);
  const [key, auth] = useState(sessionStorage.getItem("adminKey") || ""),
    [data, set] = useState<any>(),
    [msg, say] = useState(""),
    [target, selectOrder] = useState<{
      id: string;
      price: number;
      stage: string;
    }>(),
    [remark, setRemark] = useState(""),
    [saving, setSaving] = useState(false),
    [problem, setProblem] = useState(""),
    [notice, setNotice] = useState("");
  const [materials, inspect] = useState("");
  const [nodeKey, showNodeKey] = useState("");
  async function pairNode(revoke: boolean) {
    if (
      !confirm(
        revoke
          ? "停用本站 PC 节点？原令牌将立即失效。"
          : "生成节点令牌？旧令牌将立即失效。请将新令牌仅保存在工作站。",
      )
    )
      return;
    try {
      const r = await (await api("admin/node/pair", { revoke })).json();
      showNodeKey(r.token);
      await refresh();
    } catch (e) {
      say(String(e));
    }
  }

  useEffect(() => {
    if (page !== "orders") inspect("");
    if (page !== "system" || sales || s3c) showNodeKey("");
  }, [page, sales, s3c]);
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
  const api = useCallback(
    async (path: string, body?: any, signal?: AbortSignal) => {
      const r = await fetch("/api/v1/" + path, {
        signal,
        method: body ? "POST" : "GET",
        headers: {
          Authorization: "Bearer " + key,
          "Content-Type":
            body instanceof Blob
              ? "application/octet-stream"
              : "application/json",
        },
        body: body instanceof Blob ? body : body && JSON.stringify(body),
      });
      if (!r.ok) {
        const info = await r.json().catch(() => ({}));
        const error = Error(
          (path.endsWith("/manual-payment") ||
            path.endsWith("/retry") ||
            path.includes("/node/") ||
            path.endsWith("/print-station") ||
            path === "admin/s3c" ||
            path.includes("/production/") ||
            path.includes("/redo/") ||
            path.startsWith("orders/") ||
            path.startsWith("admin/ai") ||
            path === "admin/model") &&
            info.error
            ? info.error
            : "权限不足、数据不匹配或状态已变化",
        );
        throw Object.assign(error, { status: r.status });
      }
      return r;
    },
    [key],
  );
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
  async function execute(id: string, a: string, revision: number) {
    const b: any = { revision };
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
      await saveMaterial(await api(external(p)), name);
      if (p.startsWith("downloads/")) {
        setSpace((s) => (s ? { ...s, downloads: s.downloads + 1 } : s));
        await refresh();
      }
      return true;
    } catch (e) {
      say(String(e));
      return false;
    }
  }
  if (!data)
    return (
      <form
        className="login"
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
        <button className="primary">登录</button>
        <p>{msg}</p>
      </form>
    );
  return (
    <>
      <Header page={page} refresh={refresh} launch={data.launch} />
      <main>
        {msg && (
          <p className="warning" role="alert">
            {msg}
          </p>
        )}
        {["system", "jobs", "logs", "node-logs"].includes(page) && (
          <SectionNav page={page} sales={sales} s3c={s3c} />
        )}
        {page === "system" && s3c && <S3Config api={api} />}
        {page === "system" && !sales && !s3c && (
          <article className="node-pair">
            <div className="node-heading">
              <Printer size={20} />
              <h1>生产 PC 节点</h1>
              <a href="#node-logs" className="node-log-link">
                查看节点日志
              </a>
              <small>
                {data.nodeConfigured
                  ? data.nodeSeen
                    ? "上次连接 " + new Date(data.nodeSeen).toLocaleString()
                    : "等待连接"
                  : "未配对"}
              </small>
            </div>
            <p>
              从下方下载接单版本，在 Windows
              工作站启动。无版本号的旧节点需手动更换一次。
              新版在接单前自动更新，打印仍由现场人员启动。
            </p>
            {data.nodeConfigured && (
              <p role="status">
                {data.externalInput && data.autoBase
                  ? "支持 S3 外链下载与自动识别底座"
                  : "等待支持 S3 外链的新版节点连接。旧版节点无法领取任务。"}
              </p>
            )}
            <button onClick={() => pairNode(false)}>
              {data.nodeConfigured ? "重置令牌" : "生成节点令牌"}
            </button>
            {data.nodeConfigured && (
              <button onClick={() => pairNode(true)}>停用节点</button>
            )}
            {nodeKey && (
              <p>
                仅本次显示{" "}
                <input
                  readOnly
                  type="password"
                  value={nodeKey}
                  onFocus={(e) => e.target.select()}
                />
                <button
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(nodeKey);
                      showNodeKey("");
                    } catch {
                      say("请手动复制");
                    }
                  }}
                >
                  复制并隐藏
                </button>
              </p>
            )}
          </article>
        )}
        {page === "system" && !sales && !s3c && (
          <>
            <RefinePolicy api={api} />
            <PriceBook api={api} />
            <NodeVersions api={api} />
          </>
        )}
        {page === "settings" && (
          <AIStudio
            api={api}
            asset={asset}
            section={sub}
            id={jobID(ref)}
            provider={<AISettings api={api} refresh={refresh} />}
            model={<ModelSettings api={api} />}
          />
        )}
        {page === "node-logs" && (
          <NodeLogs key={sub} api={api} task={jobID(sub)} />
        )}
        {page === "logs" && <AICalls key={sub} api={api} job={jobID(sub)} />}
        {page === "jobs" && (
          <AIJobs
            api={api}
            asset={asset}
            id={jobID(sub)}
            checkReason={checkReason}
          />
        )}
        {page === "users" && (
          <>
            <section className="metrics">
              <span>
                注册用户 <b>{data.customers}</b>
              </span>
              <span>
                有效空间 <b>{data.spaces}</b>
              </span>
              <span>
                累计下载 <b>{data.downloads}</b>
              </span>
              <span>
                待同步文件 <b>{data.pendingStorage}</b>
              </span>
            </section>
            <CustomerList
              api={api}
              total={data.customers}
              spaces={data.spaces}
              downloads={data.downloads}
              show={openSpace}
            />
          </>
        )}
        {page === "system" && sales && (
          <>
            <article className="tools">
              <h1>开售登记 · {data.waiting}</h1>
              <button
                onClick={() =>
                  asset("admin/waitlist", "launch-notifications.json")
                }
              >
                导出开售登记
              </button>
            </article>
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
                  {data.launch.missing?.[region]?.length > 0 &&
                    " · 请检查 " + data.launch.missing[region].join("、")}
                </p>
              ))}
              配置检查不验证渠道余额、商户权限或实物交付能力。
            </article>
          </>
        )}
        {page === "orders" && (
          <>
            {notice && (
              <p className="payment-note" role="status">
                {notice}
              </p>
            )}
            {data.orders
              .filter((o: any) => o.duplicate)
              .map((o: any) => (
                <p role="status" key={o.id}>
                  请核对重复收款 · {o.id} 已手动补单，支付宝随后也确认付款。流水{" "}
                  {o.duplicate}。请先核对两笔款项再处理退款。
                </p>
              ))}

            {materials && (
              <OrderMaterials
                key={materials}
                id={materials}
                revision={data}
                refresh={refresh}
                api={api}
                asset={asset}
                notice={msg || notice}
                stepTools={(step, d) => {
                  const o = data.orders.find(
                    (order: any) => order.id === materials,
                  );
                  if (!o) return null;
                  const active = o.nodeActive || o.revision !== d.revision;
                  const button = (action: string, label: string) => (
                    <button
                      disabled={active}
                      className="primary"
                      onClick={() => execute(o.id, action, d.revision)}
                    >
                      {label}
                    </button>
                  );
                  switch (step) {
                    case "order":
                      return (
                        <>
                          {o.checkout_id && (
                            <small>收银台单号 {o.checkout_id}</small>
                          )}
                          {o.remark && <small>补单备注 · {o.remark}</small>}
                          {["pending", "expired"].includes(d.stage) &&
                            o.provider === "alipay" &&
                            o.checkout_id && (
                              <button
                                className="primary"
                                onClick={() => startPayment(o)}
                              >
                                手动补单
                              </button>
                            )}
                          {d.stage === "refund_review" &&
                            button("refunded", "确认已原路退款")}
                        </>
                      );
                    case "preview":
                      return (
                        o.preview && (
                          <button
                            onClick={() =>
                              asset("files/" + o.preview, o.id + ".jpg")
                            }
                          >
                            不含底座彩图
                          </button>
                        )
                      );
                    case "mono":
                      return (
                        o.preview &&
                        (o.mono_state === "done" ? (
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
                        ) : (
                          !["drawing", "refund_review", "refunded"].includes(
                            d.stage,
                          ) &&
                          !["queued", "running"].includes(o.mono_state) && (
                            <button onClick={() => whitePreview(o)}>
                              {o.mono_state === "failed"
                                ? "重试白模"
                                : "生成白模"}
                            </button>
                          )
                        ))
                      );
                    case "model_grid":
                      return (
                        d.grid && <small>S3 已同步 {o.synced || 0} / 6</small>
                      );
                    case "model":
                      return (
                        d.stage === "model_failed" &&
                        button(
                          "retry",
                          o.modelTransfer === "failed"
                            ? "恢复下载"
                            : "重试建模",
                        )
                      );
                    case "quality":
                      return (
                        d.stage === "quality" &&
                        button("bind-qr", "质检通过并绑码")
                      );
                    case "ship":
                      return (
                        <>
                          <Shipping
                            load={async () =>
                              (await (await api("orders/" + o.id)).json())
                                .shipping
                            }
                          />
                          {d.stage === "packing" && button("ship", "核码发货")}
                        </>
                      );
                    case "video":
                      return (
                        o.downloads != null &&
                        !o.space_deleted && (
                          <button onClick={() => openSpace(o.id)}>
                            空间文件 · 已下载 {o.downloads} 次
                          </button>
                        )
                      );
                  }
                }}
                close={() => inspect("")}
              />
            )}
            <OrderList
              orders={data.orders}
              inspect={(id) => {
                setNotice("");
                inspect(id);
              }}
            />
          </>
        )}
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
                onClick={() =>
                  asset("downloads/" + f.key, f.kind + "-" + f.key)
                }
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
              <p role="status">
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
              <button
                type="submit"
                className="primary"
                disabled={saving || !remark.trim()}
              >
                {saving ? "核对中…" : "确认收款并补单"}
              </button>
            </div>
          </form>
        </dialog>
      </main>
    </>
  );
}
createRoot(document.getElementById("root")!).render(<Admin />);
