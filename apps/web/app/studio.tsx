"use client";
import { useState, useEffect } from "react";
import { SpacePrivacy, ViewingPassword } from "./space-privacy";
import { LockKeyhole, Heart } from "lucide-react";
import MainlandAddress from "./mainland-address";
import { io } from "socket.io-client";
export async function request(path: string, body?: unknown, key = "") {
  const multipart = body instanceof FormData;
  const r = await fetch("/api/v1" + path, {
    method: body ? "POST" : "GET",
    body: multipart ? body : body ? JSON.stringify(body) : undefined,
    headers: {
      ...(key ? { Authorization: "Bearer " + key } : {}),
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
export const stages: Record<string, string> = {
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
export default function Studio({ path, cn }: { path: string; cn: boolean }) {
  const t = (en: string, zh: string) => (cn ? zh : en);
  const [, section, id] = path.split("/"),
    view = section === "v",
    memory = section === "studio";
  const [data, set] = useState<any>({}),
    [error, msg] = useState(""),
    [image, show] = useState(""),
    [mono, setMono] = useState(false),
    [loaded, setLoaded] = useState(""),
    [busy, lock] = useState(false),
    [transfer, link] = useState("");
  const managerKey = () =>
    (memory && localStorage.getItem("space-" + id)) || "";
  const url = (view ? "/v/" : memory ? "/spaces/" : "/orders/") + id;
  async function refreshBeforePayment() {
    lock(true);
    try {
      const current = await request(url + "/sync-payment", {}, managerKey());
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
    const d = await request(url, undefined, managerKey());
    set(d);
  }
  useEffect(() => {
    if (!id) {
      msg("Open the studio from My orders.");
      return;
    }
    const run = () =>
      refresh().catch((e) => {
        if (e.message === "Denied") set({});
        msg(
          e.message === "Denied"
            ? t(
                "Sign in with the purchasing account or check your access.",
                "请使用下单账号登录，或确认你仍有管理权。",
              )
            : e.message,
        );
      });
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
      new URLSearchParams(location.search).get("from") === "alipay"
    ) {
      history.replaceState(null, "", path);
      request(url + "/sync-payment", {}, managerKey())
        .then(set)
        .catch(run);
    } else run();
    if (view) {
      const reset = () => {
        set({});
        msg("");
        run();
      };
      const onShow = (e: PageTransitionEvent) => {
        if (e.persisted) reset();
      };
      window.addEventListener("pageshow", onShow);
      return () => window.removeEventListener("pageshow", onShow);
    }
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
    if (view && data.video?.startsWith("blob:"))
      return () => URL.revokeObjectURL(data.video);
  }, [view, data.video]);
  useEffect(() => {
    setLoaded("");
    show("");
    if (!media) return;
    let object = "",
      active = true;
    fetch(
      "/api/v1/files/" +
        media +
        (memory ? "" : mono ? "?view=mono" : "?view=color"),
      {
        headers: { Authorization: "Bearer " + managerKey() },
      },
    )
      .then((r) => {
        if (!r.ok) throw Error("Access denied");
        return r.blob();
      })
      .then((b) => {
        if (!active) return;
        object = URL.createObjectURL(b);
        setLoaded(media + (memory ? "" : String(mono)));
        show(object);
      })
      .catch((e) => {
        if (active) msg(e.message);
      });
    return () => {
      active = false;
      URL.revokeObjectURL(object);
    };
  }, [media, mono, memory]);
  const people = data.people || 1;
  const readyImage = image && loaded === media + (memory ? "" : String(mono));
  const photoHint =
    people === 1
      ? t("1–3 portraits of the same person", "同一人的 1–3 张清晰照片")
      : t(
          "One group photo of " +
            people +
            " or " +
            people +
            " individual portraits (one per person)",
          "1 张 " + people + " 人合照，或 " + people + " 张单人照（每人一张）",
        );
  async function act(a: string, f?: HTMLFormElement) {
    lock(true);
    msg("");
    try {
      const b = f ? new FormData(f) : new FormData();
      const files = b.getAll("file"),
        photos = [];
      if (
        f &&
        (memory
          ? files.length < 5 || files.length > 15
          : people === 1
            ? files.length < 1 || files.length > 3
            : files.length !== 1 && files.length !== people)
      )
        throw Error(
          memory ? t("Choose 5–15 pictures", "请上传 5–15 张照片") : photoHint,
        );
      for (const file of files) {
        const fd = new FormData();
        fd.append("file", file);
        photos.push(
          (
            await request(
              "/uploads/" + id + "?kind=" + (memory ? "memory" : "photo"),
              fd,
              managerKey(),
            )
          ).key,
        );
      }
      const res = await request(
        url + "/" + a,
        {
          photos,
          aiIntro: memory && b.has("aiIntro"),
          style: b.get("style"),
          engraving: b.get("engraving"),
          preview: media,
        },
        managerKey(),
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
  async function downloadFile(key: string) {
    lock(true);
    msg("");
    try {
      const response = await fetch("/api/v1/downloads/" + key, {
        headers: managerKey()
          ? { Authorization: "Bearer " + managerKey() }
          : {},
        cache: "no-store",
      });
      if (!response.ok) throw Error();
      const href = URL.createObjectURL(await response.blob());
      const a = document.createElement("a");
      a.href = href;
      a.download =
        (key.endsWith(".mp4")
          ? "video-"
          : key.endsWith(".html")
            ? "html-"
            : "memory-") + key;
      a.click();
      setTimeout(() => URL.revokeObjectURL(href), 30000);
    } catch {
      msg(
        t(
          "Download failed. Check your access.",
          "下载失败，请确认管理权限后重试。",
        ),
      );
    } finally {
      lock(false);
    }
  }
  async function unlock(password: string) {
    lock(true);
    msg("");
    try {
      const response = await request(url + "/unlock", { password });
      if (response.ticket) {
        const res = await fetch(response.video, {
          cache: "no-store",
          headers: { Authorization: "Bearer " + response.ticket },
        });
        if (!res.ok) throw Error("expired");
        set({ video: URL.createObjectURL(await res.blob()) });
      } else set(response);
    } catch (e) {
      const code = (e as Error).message;
      msg(
        code === "wrong_password"
          ? t("Incorrect password. Try again.", "密码不正确，请重新输入。")
          : code === "try_later" || code === "Please retry later"
            ? t(
                "Too many attempts. Try again in 5 minutes.",
                "尝试次数过多，请 5 分钟后重试。",
              )
            : t("Refresh and try again.", "暂时无法查看，请刷新后重试。"),
      );
    } finally {
      lock(false);
    }
  }
  async function changePrivacy(action: string, body: object) {
    await request("/orders/" + id + "/" + action, body);
    if (action === "delete-space") {
      localStorage.removeItem("space-" + id);
      set({ deleted: true });
    } else await refresh();
  }
  if (data.deleted || view)
    return (
      <main className="studio viewer">
        <div className="memory-icon">
          {data.locked ? <LockKeyhole /> : <Heart />}
        </div>
        <h2>
          {data.deleted
            ? t("This space has closed", "回忆空间已注销")
            : t("A memory for you", "一段专属回忆")}
        </h2>
        {data.deleted ? (
          <p>
            {t(
              "The purchaser has permanently closed this space. Thank you for visiting.",
              "购买人已永久注销此回忆空间，内容已删除。感谢你的到访。",
            )}
          </p>
        ) : data.locked ? (
          <>
            <p>
              {t(
                "Enter the password shared by the purchaser.",
                "这段回忆已加密，请输入购买人分享的查看密码。",
              )}
            </p>
            <ViewingPassword t={t} busy={busy} submit={unlock} />
          </>
        ) : data.video ? (
          <video
            controls
            controlsList="nodownload"
            disablePictureInPicture
            autoPlay
            playsInline
            src={data.video}
          />
        ) : (
          !error && (
            <p>
              {data.video === ""
                ? t(
                    "This memory has not been published yet.",
                    "这段回忆尚未发布。",
                  )
                : t("Loading…", "正在打开回忆…")}
            </p>
          )
        )}
        {error && <p role="alert">{error}</p>}
        {data.deleted && !view && (
          <a className="outline" href={"/orders/" + id}>
            {t("Back to order", "返回订单")}
          </a>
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
            {!memory && (
              <b>
                {people}
                {t(people === 1 ? " person" : " people", " 人款")} ·{" "}
                {data.currency === "usd" ? "$" : "¥"}
                {(data.price / 100).toFixed(2)} ·{" "}
              </b>
            )}
            {id} ·{" "}
            {(cn ? stages[data.stage] : data.stage) ||
              (data.published
                ? t("Published", "已发布")
                : t("Private", "仅自己可见"))}
          </p>
          {data.failed &&
            (memory || ["paid", "preview"].includes(data.stage)) && (
              <p role="alert">
                {memory
                  ? t(
                      "Film rendering failed. Retry without the intro or contact support.",
                      "短片制作失败，可关闭 AI 片头后重试，或联系客服。",
                    )
                  : t(
                      "Preview failed. No attempt was deducted. Choose your photos again to retry.",
                      "上次生成失败，未扣次数。请重新选择照片后重试。",
                    )}
              </p>
            )}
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
                  await request(url + "/address", { delivery }, managerKey());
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
          {data.tracking && (
            <p>
              {t("Shipment", "物流单号")} · {data.tracking}
            </p>
          )}
          {!memory && media && (
            <div className="preview-modes">
              <button
                type="button"
                aria-pressed={!mono}
                onClick={() => setMono(false)}
              >
                {t("Color", "彩图")}
              </button>
              <button
                type="button"
                aria-pressed={mono}
                onClick={() => setMono(true)}
              >
                {t("White silhouette", "纯白剪影")}
              </button>
            </div>
          )}
          {readyImage &&
            (memory ? (
              <video controls src={image} />
            ) : (
              <>
                <div className={mono ? "comparison silhouette" : "comparison"}>
                  <img
                    src={image}
                    alt={t("Figurine with shared base", "含底座造型预览")}
                  />
                  {!mono && data.engraving && (
                    <span
                      style={{
                        fontSize:
                          people === 1 && Array.from(data.engraving).length > 12
                            ? "1.65cqw"
                            : undefined,
                      }}
                    >
                      {data.engraving}
                    </span>
                  )}
                </div>
                <p>
                  {mono
                    ? t(
                        "Shape only. Check details in color. Engraving",
                        "剪影只看外形，请切回彩图确认细节。底座刻字",
                      )
                    : t(
                        people === 1
                          ? "Check the portrait before approval. Base engraving"
                          : "Check all " +
                              people +
                              " people before approval. Base engraving",
                        "请确认 " + people + " 人均完整且没有重复。底座刻字",
                      )}{" "}
                  {data.engraving || t("None", "无")}
                </p>
              </>
            ))}
          {!memory && data.stage === "preview" && (
            <button
              className="primary"
              disabled={busy || !readyImage || mono}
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
                {memory ? t("5–15 pictures", "5–15 张照片") : photoHint} · JPG /
                PNG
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
              {memory && (
                <label className="intro-choice">
                  <input name="aiIntro" type="checkbox" style={{ width: 18 }} />{" "}
                  {t(
                    "Add a 5-second AI flower opening. Only text is sent to IAPI.",
                    "添加 5 秒 AI 花开片头，仅向 IAPI 发送文字。",
                  )}
                </label>
              )}
              <p>
                <input required type="checkbox" style={{ width: 18 }} />{" "}
                {memory
                  ? t(
                      "I have permission to use these photos in the film.",
                      "我已获照片授权，同意用这些照片合成短片。",
                    )
                  : t(
                      "I have portrait rights and agree to IAPI processing these photos for previews and Tencent AI modeling the approved design.",
                      "我已获肖像授权，同意将照片提交至 IAPI 生成预览，并由腾讯 AI 对确认稿建模。",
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
            !data.space?.deleted &&
            data.space?.managed !== false &&
            !["pending", "expired", "refunded", "refund_review"].includes(
              data.stage,
            ) && (
              <a href={"/studio/" + id} className="outline">
                {t("Open memory studio →", "打开回忆空间 →")}
              </a>
            )}
          {!memory && data.space?.deleted && (
            <p>
              {t(
                "The memory space has been permanently closed.",
                "回忆空间已永久注销，扫码仅显示注销提示。",
              )}
            </p>
          )}
          {!memory && data.space?.managed === false && !data.space.deleted && (
            <p>
              {t(
                "Content management has been transferred.",
                "内容管理权已转交。",
              )}
            </p>
          )}
          {((!memory && data.space && !data.space.deleted) ||
            (memory && data.buyer)) && (
            <SpacePrivacy
              t={t}
              locked={memory ? data.locked : data.space.locked}
              change={changePrivacy}
            />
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
                    {data.locked
                      ? t("Publish with password", "发布并保留密码保护")
                      : t(
                          "Publish for anyone with link",
                          "发布给所有持码人观看",
                        )}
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
              {data.files?.length > 0 && (
                <details>
                  <summary>
                    {t("Download space files", "下载空间文件")} ·{" "}
                    {data.files.length}
                  </summary>
                  <p>
                    {t(
                      "Save the HTML file and matching MP4 in the same folder for offline playback.",
                      "将 HTML 和对应 MP4 文件保存到同一文件夹即可离线播放。",
                    )}
                  </p>
                  {data.files.map(
                    (f: { key: string; kind: string; created: string }) => (
                      <button
                        key={f.key}
                        disabled={busy}
                        className="outline"
                        onClick={() => downloadFile(f.key)}
                      >
                        {f.kind === "video"
                          ? t("Video", "成片")
                          : f.kind === "html"
                            ? "HTML"
                            : t("Photo", "照片")}{" "}
                        ·{" "}
                        {new Date(f.created).toLocaleString(
                          cn ? "zh-CN" : "en-US",
                        )}{" "}
                        ↓
                      </button>
                    ),
                  )}
                </details>
              )}
              <h3>{t("Transfer management", "转交管理权")}</h3>
              <p>
                {t(
                  "Anyone accepting your one-time link within 24 hours will manage the content. The purchaser keeps password and deletion controls.",
                  "一次性链接 24 小时内有效。对方接管内容管理，购买人仍可修改查看密码或注销空间。请只发给收礼人。",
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
