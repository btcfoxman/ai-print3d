import { useState, useEffect } from "react";
import { createRoot } from "react-dom/client";
import { io } from "socket.io-client";
import { Box, LogOut } from "lucide-react";
import "./style.css";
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
function Admin() {
  const [key, auth] = useState(sessionStorage.getItem("adminKey") || ""),
    [data, set] = useState<any>(),
    [msg, say] = useState(""),
    [query, search] = useState("");
  async function api(path: string, body?: any) {
    const r = await fetch("/api/v1/" + path, {
      method: body ? "POST" : "GET",
      headers: {
        Authorization: "Bearer " + key,
        "Content-Type": "application/json",
      },
      body: body && JSON.stringify(body),
    });
    if (!r.ok) throw Error("权限不足、数据不匹配或状态已变化");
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
    } else if (!confirm("已实际完成此操作？")) return;
    try {
      await api("orders/" + id + "/" + a, b);
      refresh();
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
      <button
        onClick={() => asset("admin/waitlist", "launch-notifications.json")}
      >
        导出开售登记
      </button>
      <h2>订单与履约</h2>
      <input
        value={query}
        placeholder="搜索订单或状态"
        onChange={(e) => search(e.target.value)}
      />
      <p>{msg}</p>
      {data.orders.length === 0 && <p>当前没有订单</p>}
      {data.orders
        .filter((o: any) => (o.id + o.stage).includes(query))
        .map((o: any) => (
          <article key={o.id}>
            <b>
              {o.id} · {o.provider} · {o.stage}
            </b>
            　{o.currency.toUpperCase()} {o.price / 100}　{o.style}　铭牌{" "}
            {o.engraving}
            <div>
              {o.model && (
                <button
                  onClick={() => asset("files/" + o.model, o.id + ".stl")}
                >
                  下载 STL
                </button>
              )}
              {o.preview && (
                <button
                  onClick={() => asset("files/" + o.preview, o.id + ".jpg")}
                >
                  查看确认图
                </button>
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
          {j.oid}　{j.kind}　{j.state}　消耗 {j.credits} 积分
        </article>
      ))}
    </main>
  );
}
createRoot(document.getElementById("root")!).render(<Admin />);
