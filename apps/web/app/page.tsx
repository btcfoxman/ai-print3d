"use client";
import { useEffect, useState } from "react";
import {
  ArrowUpRight,
  ArrowRight,
  ArrowDown,
  Box,
  Camera,
  ScanLine,
  Globe,
  Package,
  Check,
  X,
  Heart,
  Sparkles,
  ChevronDown,
} from "lucide-react";
import Studio, { request } from "./studio";
export default function Home() {
  const [cn, setCn] = useState(false),
    [path, setPath] = useState("/"),
    [dialog, setDialog] = useState(""),
    [catalog, setCatalog] = useState({
      us: false,
      cn: false,
      alipay: false,
      remaining: 0,
      support: "",
    }),
    [msg, setMsg] = useState(""),
    [busy, setBusy] = useState(false),
    [orders, setOrders] = useState<string[]>([]);
  const sale = cn ? catalog.alipay : catalog.us;
  const ready = sale && catalog.remaining > 0;
  const soldOut = sale && catalog.remaining === 0;
  const t = (a: string, b: string) => (cn ? b : a);
  useEffect(() => {
    document.documentElement.lang = cn ? "zh-CN" : "en";
  }, [cn]);
  useEffect(() => {
    setPath(location.pathname);
    if (new URLSearchParams(location.search).get("lang") === "zh")
      localStorage.lang = "zh";
    setCn(
      localStorage.lang === "zh" ||
        (!localStorage.lang && navigator.language.startsWith("zh")),
    );
    setOrders(
      Object.keys(localStorage)
        .filter((k) => k.startsWith("order-"))
        .map((x) => x.slice(6)),
    );
    const refresh = () =>
      request("/catalog")
        .then(setCatalog)
        .catch(() => {});
    refresh();
    window.addEventListener("pageshow", refresh);
    const timer = setInterval(refresh, 60000);
    return () => {
      clearInterval(timer);
      window.removeEventListener("pageshow", refresh);
    };
  }, []);
  function open(d: string) {
    setMsg("");
    setDialog(d);
  }
  async function submit(form: FormData) {
    setBusy(true);
    try {
      if (soldOut) throw Error(t("Today’s slots are full", "今日名额已满"));
      if (!ready) {
        await request("/waitlist", { email: form.get("email") });
        setDialog("thanks");
      } else {
        const o = await request("/orders", {
          region: cn ? "cn" : "us",
          provider: cn ? "alipay" : "stripe",
          delivery: Object.fromEntries(form),
        });
        localStorage.setItem("order-" + o.id, o.key);
        if (cn) sessionStorage.setItem("pay-" + o.id, o.url);
        location.href = o.url;
      }
    } catch (e) {
      const detail = (e as Error).message;
      const failures: Record<string, string> = {
        "Daily capacity reached": "今日名额已满，请明天再试。",
        "Payment provider unavailable":
          "支付宝收银台暂时无法连接，请稍后重试。",
        "Pilot checkout is closed": "当前未开放下单。",
        "Invalid email": "请检查邮箱地址。",
      };
      setMsg(cn ? failures[detail] || detail : detail);
      request("/catalog")
        .then(setCatalog)
        .catch(() => {});
    } finally {
      setBusy(false);
    }
  }
  const isHome = ["/", "/products"].includes(path);
  return (
    <>
      <header>
        <a className="brand" href="/">
          <Box size={32} strokeWidth={2.1} />
          Print3D
        </a>
        <nav>
          <a href="/products">{t("The keepsake", "定制摆件")}</a>
          <a href="/#how">{t("How it works", "制作流程")}</a>
          <a href="/#faq">{t("FAQs", "常见问题")}</a>
        </nav>
        <div className="row">
          <button
            className="text"
            onClick={() => {
              localStorage.lang = cn ? "en" : "zh";
              setCn(!cn);
            }}
          >
            <Globe size={17} />
            {cn ? "EN" : "中文"}
          </button>
          <button className="outline" onClick={() => open("orders")}>
            <Package size={17} />
            {t("My orders", "我的订单")}
          </button>
        </div>
      </header>
      {!isHome ? (
        <Studio path={path} cn={cn} />
      ) : (
        <main>
          <section className="hero">
            <div className="intro">
              <div className="eyebrow">
                <span />
                {t("THE SOLO COLLECTION", "单人肖像系列")}
              </div>
              <h1>
                {t("One photo.", "一张照片，")}
                <br />
                {t("A little ", "一个小小的")}
                <em>{t("you.", "你。")}</em>
              </h1>
              <p>
                {t(
                  "Turn your favorite portrait into a custom 3D sculpture. Scan the base to revisit a film made from your memories.",
                  "把喜欢的照片做成一座哑光白雕塑。轻扫底座二维码，重温为你珍藏的回忆短片。",
                )}
              </p>
              <div className="price">
                {cn ? "¥89" : "$49.99"}{" "}
                <small>
                  {t("Includes a personalized base", "含定制刻字底座")}
                </small>
              </div>
              <div className="row actions">
                {soldOut ? (
                  <strong>{t("Today’s slots are full", "今日名额已满")}</strong>
                ) : cn && catalog.cn && !ready ? (
                  <strong>
                    请在微信小程序下单 · 今日剩余 {catalog.remaining} 件
                  </strong>
                ) : (
                  <button className="primary" onClick={() => open("order")}>
                    {ready
                      ? t("Create yours", "支付宝下单")
                      : t("Join the waitlist", "开售提醒")}
                    <ArrowRight size={20} />
                  </button>
                )}
                <a href="#how">
                  {t("How it works", "制作流程")} <ArrowDown size={16} />
                </a>
              </div>
            </div>
            <figure>
              <img
                src="/mia.png"
                alt={t(
                  "AI concept showing Mia’s portrait and an ivory sculpture holding daisies",
                  "AI 示意图，手捧雏菊的白色肖像雕塑与原照",
                )}
              />
              <figcaption>
                {t(
                  "AI concept · Solo in matte white",
                  "AI 效果示意 · 哑光白单人款",
                )}
              </figcaption>
            </figure>
          </section>
          <section className="stats">
            {[
              [
                Box,
                "12 cm tall",
                "12 厘米高",
                "Matte white PLA",
                "哑光白 PLA 材质",
              ],
              [
                Heart,
                "Made personal",
                "专属刻字",
                "Up to 18 characters",
                "最多 18 个字符",
              ],
              [
                ScanLine,
                "A living memory",
                "数字回忆空间",
                "One QR-linked film",
                "扫码观看纪念短片",
              ],
            ].map(([Icon, a, b, c, d]: any) => (
              <div key={a}>
                <Icon size={31} strokeWidth={1.5} />
                <div>
                  <strong>{t(a, b)}</strong>
                  <small>{t(c, d)}</small>
                </div>
              </div>
            ))}
          </section>
          <section className="how" id="how">
            <div className="eyebrow">
              <span />
              {t("HOW IT WORKS", "制作流程")}
            </div>
            <h2>{t("From photo to keepsake", "从照片到纪念品")}</h2>
            <div className="columns">
              {[
                [
                  Camera,
                  "Choose a photo",
                  "选一张照片",
                  "Upload a clear portrait after checkout. Choose a style and add a name or date.",
                  "付款后上传清晰正面照，选择风格并填写名字或纪念日。",
                ],
                [
                  Sparkles,
                  "Approve the design",
                  "确认造型",
                  "Compare the color and white previews. You get two free redraws before printing.",
                  "对比彩图与单色示意图，可免费重绘两次，确认后才制作。",
                ],
                [
                  ScanLine,
                  "Give a memory",
                  "赠送一段回忆",
                  "Make a short film with 5–15 pictures. Publish when you’re ready to share it with anyone who scans the base.",
                  "用 5–15 张照片合成短片。发布后，持码人扫码即可观看。",
                ],
              ].map(([Icon, a, b, c, d]: any, i) => (
                <article key={a}>
                  <div className="row">
                    <Icon />0{i + 1}
                  </div>
                  <h3>{t(a, b)}</h3>
                  <p>{t(c, d)}</p>
                </article>
              ))}
            </div>
          </section>
          <section className="faq" id="faq">
            <h2>{t("Good to know", "常见问题")}</h2>
            {[
              [
                "Where do you ship?",
                "配送范围有哪些？",
                "The pilot covers mainland China and the contiguous US. Choose 中文 for mainland China and Alipay, or English for US checkout in USD. Availability varies by market.",
                "首批覆盖中国大陆和美国本土连续 48 州。国内订单在中文站用支付宝付款，美国订单在英文站以美元结算。各渠道以页面开放状态为准。",
              ],
              [
                "Will it look exactly like the preview?",
                "实物和预览完全相同吗？",
                "The preview is an AI illustration. Fine features, proportions and surface texture can vary in the 12 cm print. We check each piece by hand.",
                "预览为 AI 示意，12cm 实物的细节、比例和表面纹理可能略有差异，我们会逐件检查。",
              ],
              [
                "Who can watch my video?",
                "谁可以观看视频？",
                "Only you manage the film until you transfer control. Publishing makes the film visible to anyone with the link. You can unpublish it at any time.",
                "购买人拥有管理权，可主动转交。发布后持链接者都能观看，随时可以取消发布。",
              ],
              [
                "What happens to my photos?",
                "照片如何处理？",
                "With your authorization, photos are processed with Tencent AI in China for production. Never upload portraits without permission. The waitlist only collects your email for launch news.",
                "经你授权后，制作照片将由腾讯 AI 在中国处理。请确保已获得肖像授权。开售通知仅收集邮箱用于上线提醒。",
              ],
            ].map(([a, b, c, d]) => (
              <details key={a}>
                <summary>
                  {t(a, b)}
                  <ChevronDown size={18} />
                </summary>
                <p>{t(c, d)}</p>
              </details>
            ))}
          </section>
        </main>
      )}
      <footer>
        © Print3D Studio{" "}
        {catalog.support && (
          <a href={"mailto:" + catalog.support}>{catalog.support}</a>
        )}
        <a href="#">
          {t("Back to top", "返回顶部")} <ArrowUpRight size={16} />
        </a>
      </footer>
      {dialog && (
        <div className="shade" onClick={() => open("")}>
          <div
            role="dialog"
            aria-modal="true"
            className="panel"
            onClick={(e) => e.stopPropagation()}
          >
            <button
              aria-label="Close"
              className="close"
              onClick={() => open("")}
            >
              <X />
            </button>
            {dialog === "orders" ? (
              <>
                <h2>{t("My orders", "我的订单")}</h2>
                <p>{t("Orders saved on this device", "本机保存的订单")}</p>
                {orders.length === 0
                  ? t("No orders yet.", "暂无订单。")
                  : orders.map((id) => (
                      <a key={id} className="outline" href={"/orders/" + id}>
                        {id} →
                      </a>
                    ))}
              </>
            ) : dialog === "thanks" ? (
              <>
                <Check />
                <h2>{t("You’re on the list.", "登记成功")}</h2>
                <p>
                  {t(
                    "We’ll email you when the Solo collection opens.",
                    "单人款开售时我们将通过邮件通知你。",
                  )}
                </p>
              </>
            ) : (
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  submit(new FormData(e.currentTarget));
                }}
              >
                <h2>
                  {ready
                    ? t("Solo · $49.99", "单人肖像 · ¥89")
                    : t("Be first in line", "开售提醒")}
                </h2>
                <p>
                  {ready
                    ? t(
                        "Delivery to the contiguous 48 states only. Shipping is included. Customize after payment and request cancellation before approving your design.",
                        "中国大陆包邮 · 今日剩余 " +
                          catalog.remaining +
                          " 件。付款后上传照片、填写刻字，确认造型前可申请取消。",
                      )
                    : t(
                        "Leave your email for one launch notification. No payment required.",
                        "留下邮箱即可接收开售通知，无需付款。",
                      )}
                </p>
                {soldOut ? (
                  <strong>{t("Today's slots are full", "今日名额已满")}</strong>
                ) : ready && cn ? (
                  <div className="delivery">
                    <div className="row">
                      <label>
                        收件人
                        <input
                          name="name"
                          autoComplete="shipping name"
                          required
                          maxLength={40}
                        />
                      </label>
                      <label>
                        手机号码
                        <input
                          name="phone"
                          type="tel"
                          inputMode="numeric"
                          autoComplete="shipping tel"
                          placeholder="11 位手机号"
                          pattern="1[3-9][0-9]{9}"
                          required
                          maxLength={11}
                        />
                      </label>
                    </div>
                    <div className="row">
                      <label>
                        省份
                        <select
                          name="state"
                          autoComplete="shipping address-level1"
                          defaultValue=""
                          required
                        >
                          <option value="" disabled>
                            请选择
                          </option>
                          {"北京 天津 河北 山西 内蒙古 辽宁 吉林 黑龙江 上海 江苏 浙江 安徽 福建 江西 山东 河南 湖北 湖南 广东 广西 海南 重庆 四川 贵州 云南 西藏 陕西 甘肃 青海 宁夏 新疆"
                            .split(" ")
                            .map((s) => (
                              <option key={s}>{s}</option>
                            ))}
                        </select>
                      </label>
                      <label>
                        市、区县
                        <input
                          name="city"
                          autoComplete="shipping address-level2"
                          placeholder="如 杭州市西湖区"
                          required
                          maxLength={40}
                        />
                      </label>
                    </div>
                    <label>
                      详细地址
                      <input
                        name="street"
                        autoComplete="shipping street-address"
                        placeholder="街道、小区和门牌号"
                        minLength={4}
                        required
                        maxLength={60}
                      />
                    </label>
                    <p>
                      即将前往支付宝收银台。支付完成后，请回到本浏览器的“我的订单”继续定制。客服{" "}
                      <a href={"mailto:" + catalog.support}>
                        {catalog.support}
                      </a>
                    </p>
                  </div>
                ) : ready ? (
                  <div className="delivery">
                    <label>
                      Recipient
                      <input
                        required
                        name="name"
                        autoComplete="shipping name"
                        maxLength={80}
                      />
                    </label>
                    <label>
                      Street and apartment
                      <input
                        required
                        name="street"
                        autoComplete="shipping street-address"
                        maxLength={120}
                      />
                    </label>
                    <label>
                      City
                      <input
                        required
                        name="city"
                        autoComplete="shipping address-level2"
                        maxLength={80}
                      />
                    </label>
                    <div className="row">
                      <label>
                        State
                        <select
                          name="state"
                          required
                          defaultValue=""
                          autoComplete="shipping address-level1"
                        >
                          <option value="" disabled>
                            Select
                          </option>
                          {"AL AZ AR CA CO CT DE FL GA ID IL IN IA KS KY LA ME MD MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY"
                            .split(" ")
                            .map((s) => (
                              <option key={s}>{s}</option>
                            ))}
                        </select>
                      </label>
                      <label>
                        ZIP code
                        <input
                          required
                          name="zip"
                          autoComplete="shipping postal-code"
                          pattern="[0-9]{5}(-[0-9]{4})?"
                          maxLength={10}
                        />
                      </label>
                    </div>
                    <p>
                      We use this address for fulfillment in China. Pay securely
                      with Stripe and return here on this device to upload your
                      photo. Questions?{" "}
                      <a href={"mailto:" + catalog.support}>
                        {catalog.support}
                      </a>
                    </p>
                  </div>
                ) : (
                  <input
                    required
                    type="email"
                    name="email"
                    placeholder="you@example.com"
                    maxLength={254}
                  />
                )}
                <button className="primary" disabled={busy || soldOut}>
                  {busy
                    ? "…"
                    : ready
                      ? t("Stripe Checkout", "去支付宝支付 ¥89.00")
                      : t("Notify me", "登记通知")}{" "}
                  <ArrowRight size={18} />
                </button>
                <p role="alert">{msg}</p>
              </form>
            )}
          </div>
        </div>
      )}
    </>
  );
}
