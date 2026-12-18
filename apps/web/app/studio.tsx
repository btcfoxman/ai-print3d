"use client";
import { useState, useEffect } from "react";
import MainlandAddress from "./mainland-address";
import { io } from "socket.io-client";
export async function request(path: string, body?: unknown, key = "") {
  const multipart = body instanceof FormData;
  const r = await fetch("/api/v1" + path, {
    method: body ? "POST" : "GET",
    body: multipart ? body : body ? JSON.stringify(body) : undefined,
    headers: {
      Authorization: "Bearer " + key,
      ...(multipart ? {} : { "Content-Type": "application/json" }),
    },
    cache: "no-store",
  });
  if (!r.ok)
    throw Error(
      (await r.json().catch(() => ({}))).error || "Service unavailable",
    );
  return r.json();
}
export default function Studio({ path, cn }: { path: string; cn: boolean }) {
  const t = (en: string, zh: string) => (cn ? zh : en);
  const stages: Record<string, string> = {
    pending: "待付款",
    paid: "待上传照片",
    drawing: "正在生成造型",
    preview: "待确认造型",
    modeling: "正在建模",
    model_failed: "建模异常，等待人工处理",
    review: "模型审核中",
    queued: "等待打印",
    printing: "打印中",
    clear_bed: "打印完成",
    quality: "质检中",
    packing: "打包中",
    shipped: "已发货",
    refund_review: "退款审核中",
    refunded: "已退款",
    paused: "已暂停",
    expired: "已关闭",
  };
  const [, section, id] = path.split("/"),
    view = section === "v",
    memory = section === "studio";
  const [data, set] = useState<any>({}),
    [error, msg] = useState(""),
    [image, show] = useState(""),
    [percent, slide] = useState(50),
    [busy, lock] = useState(false),
    [transfer, link] = useState("");
  const secret = () =>
    (memory && localStorage.getItem("space-" + id)) ||
    localStorage.getItem("order-" + id) ||
    "";
  const url = (view ? "/v/" : memory ? "/spaces/" : "/orders/") + id;
  async function refreshBeforePayment() {
    lock(true);
    try {
      const current = await request(url + "/sync-payment", {}, secret());
      set(current);
      const link = sessionStorage.getItem("pay-" + id);
      if (current.stage === "pending" && link?.startsWith("https://"))
        location.assign(link);
    } catch {
      msg(
        t(
          "Check payment status before retrying.",
          "无法核实付款状态，请稍后再试。",
        ),
      );
    } finally {
      lock(false);
    }
  }
  async function refresh() {
    const d = await request(url, undefined, secret());
    set(d);
  }
  useEffect(() => {
    if (!id) {
      msg("Open the studio from My orders.");
      return;
    }
    if (
      section === "orders" &&
      /^[a-f0-9]{28}$/.test(id) &&
      /^#restore=[a-f0-9]{64}$/.test(location.hash)
    ) {
      const restore = location.hash.slice(9);
      history.replaceState(null, "", path);
      request(url, undefined, restore)
        .then(() => {
          localStorage.setItem("order-" + id, restore);
          location.reload();
        })
        .catch(() => msg("Invalid order link."));
      return;
    }
    const run = () =>
      refresh().catch((e) =>
        msg(
          e.message === "Denied"
            ? t(
                "Open this order in the browser used for checkout.",
                "请回到下单时使用的浏览器，从“我的订单”继续定制。",
              )
            : e.message,
        ),
      );
    if (memory && location.hash.startsWith("#accept=")) {
      request(url + "/accept", { token: location.hash.slice(8) })
        .then((o) => {
          localStorage.setItem("space-" + id, o.key);
          history.replaceState(null, "", path);
          location.reload();
        })
        .catch((e) => msg(e.message));
      return;
    }
    if (
      section === "orders" &&
      new URLSearchParams(location.search).get("from") === "alipay" &&
      secret()
    ) {
      history.replaceState(null, "", path);
      request(url + "/sync-payment", {}, secret())
        .then(set)
        .catch(run);
    } else run();
    if (view) return;
    const s = io({ path: "/ws/" });
    s.on("updated", run);
    const n = setInterval(run, 15000);
    return () => {
      s.close();
      clearInterval(n);
    };
  }, [path, cn]);
  useEffect(() => {
    if (data.provider === "alipay" && data.stage !== "pending")
      sessionStorage.removeItem("pay-" + id);
  }, [data.provider, data.stage, id]);
  const media = data.preview || data.draft;
  useEffect(() => {
    if (!media) return;
    let object = "";
    fetch("/api/v1/files/" + media, {
      headers: { Authorization: "Bearer " + secret() },
    })
      .then((r) => {
        if (!r.ok) throw Error("Access denied");
        return r.blob();
      })
      .then((b) => {
        object = URL.createObjectURL(b);
        show(object);
      })
      .catch((e) => msg(e.message));
    return () => URL.revokeObjectURL(object);
  }, [media]);
  async function act(a: string, f?: HTMLFormElement) {
    lock(true);
    msg("");
    try {
      const b = f ? new FormData(f) : new FormData();
      const files = b.getAll("file"),
        photos = [];
      if (
        f &&
        (files.length < (memory ? 5 : 1) || files.length > (memory ? 15 : 3))
      )
        throw Error(memory ? "Choose 5–15 pictures" : "Choose 1–3 photos");
      for (const file of files) {
        const fd = new FormData();
        fd.append("file", file);
        photos.push(
          (
            await request(
              "/uploads/" + id + "?kind=" + (memory ? "memory" : "photo"),
              fd,
              secret(),
            )
          ).key,
        );
      }
      const res = await request(
        url + "/" + a,
        {
          photos,
          style: b.get("style"),
          engraving: b.get("engraving"),
          preview: media,
        },
        secret(),
      );
      if (a === "transfer")
        link(location.origin + "/studio/" + id + "#accept=" + res.token);
      if (a === "revoke") link("");
      await refresh();
    } catch (e) {
      msg((e as Error).message);
    } finally {
      lock(false);
    }
  }
  if (view)
    return (
      <main className="studio">
        <h2>{t("A memory for you", "一段专属回忆")}</h2>
        {data.video ? (
          <video controls autoPlay playsInline src={data.video} />
        ) : (
          <p>
            {error ||
              t(
                "This memory has not been published yet.",
                "这段回忆尚未发布。",
              )}
          </p>
        )}
      </main>
    );
  return (
    <main className="studio">
      <h2>
        {memory
          ? t("Memory studio", "回忆空间")
          : t("Your keepsake", "我的定制摆件")}
      </h2>
      <p role="alert">{error}</p>
      {data.id && (
        <>
          <p>
            {id} ·{" "}
            {(cn ? stages[data.stage] : data.stage) ||
              (data.published
                ? t("Published", "已发布")
                : t("Private", "仅自己可见"))}
          </p>
          {data.manual &&
            !["refunded", "refund_review"].includes(data.stage) && (
              <p role="status">
                {t(
                  "Your transfer has been received. No further payment is required.",
                  "客服已确认转账到账，无需再使用支付宝付款。",
                )}
              </p>
            )}
          {data.needsAddress && ["paid", "paused"].includes(data.stage) && (
            <form
              className="delivery"
              onSubmit={async (e) => {
                e.preventDefault();
                const delivery = Object.fromEntries(
                  new FormData(e.currentTarget),
                );
                lock(true);
                msg("");
                try {
                  await request(url + "/address", { delivery }, secret());
                  await refresh();
                } catch (e) {
                  msg((e as Error).message);
                } finally {
                  lock(false);
                }
              }}
            >
              <h3>补填收件信息</h3>
              <p>原订单关闭后已清除地址，请重新填写，保存后即可继续定制。</p>
              <MainlandAddress />
              <button className="primary" disabled={busy}>
                保存收件信息
              </button>
            </form>
          )}
          {data.stage === "pending" && data.provider === "alipay" && (
            <>
              <p>
                {t(
                  "Waiting for Alipay. If you paid, refresh the status before trying again.",
                  "正在等待支付宝确认。已付款请先查询状态，避免重复下单。",
                )}
              </p>
              <div className="row">
                <button
                  className="primary"
                  disabled={busy}
                  onClick={() => act("sync-payment")}
                >
                  {t("Check payment", "查询付款状态")}
                </button>
                {sessionStorage
                  .getItem("pay-" + id)
                  ?.startsWith("https://") && (
                  <button
                    className="outline"
                    onClick={() => refreshBeforePayment()}
                  >
                    {t("Resume Alipay", "继续支付")}
                  </button>
                )}
              </div>
            </>
          )}
          {data.stage === "pending" && data.provider !== "alipay" && (
            <>
              <p>
                Waiting for payment confirmation. If you paid, keep this page
                open. Unpaid checkouts expire after 32 minutes.
              </p>
              <button
                className="outline"
                disabled={busy}
                onClick={() => act("close-checkout")}
              >
                Cancel unpaid checkout
              </button>
            </>
          )}
          {data.stage === "expired" && (
            <a className="outline" href="/products">
              {t("Checkout closed · Return to shop", "订单已关闭 · 返回商店")}
            </a>
          )}
          {!memory &&
            !["pending", "expired", "refunded"].includes(data.stage) && (
              <button
                className="outline"
                onClick={async () => {
                  try {
                    await navigator.clipboard.writeText(
                      location.origin + path + "#restore=" + secret(),
                    );
                    msg(
                      t(
                        "Private order link copied. Save it securely. Anyone with it can manage your order.",
                        "已复制私密订单链接。请妥善保存，持有链接的人可管理此订单。",
                      ),
                    );
                  } catch {
                    msg(
                      "Unable to copy. Keep this browser’s site data to retain order access.",
                    );
                  }
                }}
              >
                {t("Copy private order link", "复制私密订单链接")}
              </button>
            )}
          {data.tracking && (
            <p>
              {t("Shipment", "物流单号")} · {data.tracking}
            </p>
          )}
          {image &&
            (memory ? (
              <video controls src={image} />
            ) : (
              <>
                <div className="comparison">
                  <img src={image} alt="AI design" />
                  <img
                    src={image}
                    style={{ clipPath: "inset(0 0 0 " + percent + "%)" }}
                    alt="Monochrome illustration"
                  />
                </div>
                <input
                  aria-label="Compare"
                  type="range"
                  value={percent}
                  onChange={(e) => slide(Number(e.target.value))}
                />
                <p>
                  {t(
                    "AI illustration · Monochrome filter. Engraving",
                    "AI 单色效果仅供参考 · 底座刻字",
                  )}{" "}
                  {data.engraving || t("None", "无")}
                </p>
              </>
            ))}
          {!memory && data.stage === "preview" && (
            <button
              className="primary"
              disabled={busy}
              onClick={() => act("confirm")}
            >
              {t("Approve design & lock for production", "确认造型并锁定生产")}
            </button>
          )}
          {memory && data.busy && (
            <p>{t("Rendering your film…", "正在合成短片…")}</p>
          )}
          {(memory
            ? !data.busy
            : !data.needsAddress &&
              ["paid", "preview"].includes(data.stage) &&
              data.draws < 3) && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                act(memory ? "videos" : "previews", e.currentTarget);
              }}
            >
              <h3>
                {memory
                  ? t("Create a film", "制作回忆短片")
                  : t("Personalize your portrait", "定制造型与底座")}
              </h3>
              <label>
                {memory
                  ? t("5–15 pictures", "5–15 张照片")
                  : t("1–3 portraits", "1–3 张清晰的单人照")}{" "}
                · JPG / PNG
                <input
                  required
                  name="file"
                  type="file"
                  multiple
                  accept="image/jpeg,image/png"
                />
              </label>
              {!memory && (
                <>
                  <select name="style">
                    <option value="clay">{t("Clay portrait", "黏土风")}</option>
                    <option value="chibi">{t("Chibi", "Q 版")}</option>
                  </select>
                  <input
                    name="engraving"
                    placeholder={t(
                      "Engraving (optional)",
                      "底座刻字（可选，最多 18 字）",
                    )}
                    maxLength={18}
                  />
                </>
              )}
              <p>
                <input required type="checkbox" style={{ width: 18 }} />{" "}
                {t(
                  "I have permission to use these photos and agree to processing in China for this order.",
                  "我已获照片使用授权，同意在中国境内为此订单处理照片。",
                )}
              </p>
              <button className="primary" disabled={busy}>
                {busy
                  ? t("Please wait…", "请稍候…")
                  : memory
                    ? t("Render film", "合成短片")
                    : t(
                        "Generate preview · " + (3 - data.draws) + " left",
                        "生成预览 · 剩余 " + (3 - data.draws) + " 次",
                      )}
              </button>
            </form>
          )}
          {!memory && ["paid", "preview", "paused"].includes(data.stage) && (
            <button onClick={() => act("cancel")}>
              {t("Request cancellation", "申请取消订单")}
            </button>
          )}
          {!memory &&
            !["pending", "expired", "refunded", "refund_review"].includes(
              data.stage,
            ) && (
              <a href={"/studio/" + id} className="outline">
                {t("Open memory studio →", "打开回忆空间 →")}
              </a>
            )}
          {memory && (
            <>
              <div className="row">
                {data.draft && (
                  <button
                    className="primary"
                    disabled={busy}
                    onClick={() => act("publish")}
                  >
                    {t("Publish for anyone with link", "发布给所有持码人观看")}
                  </button>
                )}
                {data.published && (
                  <button className="outline" onClick={() => act("unpublish")}>
                    {t("Unpublish", "取消发布")}
                  </button>
                )}
              </div>
              {data.code && (
                <a className="outline" href={"/v/" + data.code}>
                  {t("View QR destination", "查看扫码页")}
                </a>
              )}
              <h3>{t("Transfer management", "转交管理权")}</h3>
              <p>
                {t(
                  "Anyone accepting your one-time link within 24 hours will replace you as manager.",
                  "一次性链接 24 小时内有效。对方打开链接后将接管回忆空间，请只发给收礼人。",
                )}
              </p>
              <button className="outline" onClick={() => act("transfer")}>
                {t("Create a transfer link", "生成转交链接")}
              </button>
              {transfer && <p>{transfer}</p>}
              <button onClick={() => act("revoke")}>
                {t("Revoke pending transfer", "撤销待接受的转交")}
              </button>
            </>
          )}
        </>
      )}
    </main>
  );
}
