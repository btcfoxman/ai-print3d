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
import { EditionPicker, GroupStudy, type Edition } from "./collection";
import MainlandAddress from "./mainland-address";
import Studio, { request, stages } from "./studio";
export default function Home() {
  const [cn, setCn] = useState(false),
    [path, setPath] = useState("/"),
    [dialog, setDialog] = useState(""),
    [people, choose] = useState(1),
    [catalog, setCatalog] = useState({
      products: [] as Edition[],
      us: false,
      cn: false,
      alipay: false,
      remaining: 0,
      support: "",
    }),
    [msg, setMsg] = useState(""),
    [busy, setBusy] = useState(false),
    [account, setAccount] = useState<{
      login: string;
      orders: { id: string; stage: string; created: string; people: number }[];
    }>(),
    [after, setAfter] = useState("orders");
  const login = account?.login;
  const item = catalog.products?.find((p) => p.people === people);
  const amount = item
    ? cn
      ? "¥" + item.cny / 100
      : "$" + (item.usd / 100).toFixed(2)
    : "…";
  const sale = cn ? catalog.alipay : catalog.us;
  const ready = !!item && sale && catalog.remaining > 0;
  const soldOut = sale && catalog.remaining === 0;
  const t = (a: string, b: string) => (cn ? b : a);
  useEffect(() => {
    document.documentElement.lang = cn ? "zh-CN" : "en";
  }, [cn]);
  useEffect(() => {
    setPath(location.pathname);
    const count = Number(new URLSearchParams(location.search).get("people"));
    if (Number.isInteger(count) && count >= 1 && count <= 6) choose(count);
    if (new URLSearchParams(location.search).get("lang") === "zh")
      localStorage.lang = "zh";
    setCn(
      localStorage.lang === "zh" ||
        (!localStorage.lang && navigator.language.startsWith("zh")),
    );
    Object.keys(localStorage)
      .filter((k) => /^order-[0-9a-f]{28}$/.test(k))
      .forEach((k) => localStorage.removeItem(k));
    const [, section, id] = location.pathname.split("/");
    if (section === "orders" && location.hash)
      history.replaceState(null, "", location.pathname + location.search);
    const protectedPage =
      section === "orders" ||
      (section === "studio" &&
        !location.hash.startsWith("#accept=") &&
        !localStorage.getItem("space-" + id));
    let first = true;
    const refresh = () => {
      request("/account")
        .then((a) => {
          setAccount(a);
          if (first && protectedPage) {
            if (!a.login) {
              setAfter("return");
              setDialog("login");
            }
          }
          first = false;
        })
        .catch(() => {});
      request("/catalog")
        .then(setCatalog)
        .catch(() => {});
    };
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
    if (!login && (d === "orders" || (d === "order" && ready))) {
      setAfter(d);
      setDialog(d === "order" ? "register" : "login");
    } else setDialog(d);
  }
  async function accountAction(action: string, body: unknown = {}) {
    setBusy(true);
    setMsg("");
    try {
      await request(action, body);
      if (action === "/auth/logout") {
        Object.keys(sessionStorage)
          .filter((k) => k.startsWith("pay-"))
          .forEach((k) => sessionStorage.removeItem(k));
        location.replace("/");
        return;
      }
      if (after === "return") {
        location.reload();
        return;
      }
      const info = await request("/account");
      if (!info.login) throw Error("cookies");
      setAccount(info);
      setDialog(after);
    } catch (e) {
      const errors: Record<string, string> = {
        invalid_credentials: t(
          "Enter an email or phone and a password of 8–72 bytes.",
          "请填写邮箱或手机号，密码至少 8 个字符，最多 72 字节。",
        ),
        registered: t(
          "Already registered. Sign in instead.",
          "该账号已注册，请登录。",
        ),
        login_failed: t(
          "Check your email or phone and password.",
          "账号或密码错误，请重试。",
        ),
        cookies: t(
          "Allow cookies and try again.",
          "请允许本站使用 Cookie 后重试。",
        ),
      };
      setMsg(
        errors[(e as Error).message] ||
          t("Please try again later.", "操作未完成，请稍后重试。"),
      );
    } finally {
      setBusy(false);
    }
  }
  async function submit(form: FormData) {
    setBusy(true);
    try {
      if (soldOut) throw Error(t("Today’s slots are full", "今日名额已满"));
      if (!ready) {
        await request("/waitlist", { people, email: form.get("email") });
        setDialog("thanks");
      } else {
        const o = await request("/orders", {
          region: cn ? "cn" : "us",
          people,
          sku: item?.sku,
          provider: cn ? "alipay" : "stripe",
          delivery: Object.fromEntries(form),
        });
        if (cn) sessionStorage.setItem("pay-" + o.id, o.url);
        location.href = o.url;
      }
    } catch (e) {
      const detail = (e as Error).message;
      if (detail === "login_required") {
        setAccount(undefined);
        setAfter("order");
        setDialog("login");
        setMsg(t("Sign in to continue.", "请重新登录后继续下单。"));
        return;
      }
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
            {login ? t("My orders", "我的订单") : t("Sign in", "登录 / 注册")}
          </button>
        </div>
      </header>
      {!isHome ? (
        path.startsWith("/orders/") && !login ? (
          <main className="studio">
            <button
              className="primary"
              onClick={() => {
                setAfter("return");
                open("login");
              }}
            >
              {t("Sign in to view your order", "登录查看订单")}
            </button>
          </main>
        ) : (
          <Studio
            key={path.startsWith("/studio/") ? "space" : login || "guest"}
            path={path}
            cn={cn}
          />
        )
      ) : (
        <main>
          <section className="hero">
            <div className="intro">
              <div className="eyebrow">
                <span />
                {t("THE PORTRAIT COLLECTION", "定制肖像系列")}
              </div>
              <h1>
                {t("One photo.", "一张照片，")}
                <br />
                {people === 1
                  ? t("A little ", "一个小小的")
                  : t("All of ", "小小的")}
                <em>{people === 1 ? t("you.", "你。") : t("us.", "我们。")}</em>
              </h1>
              <p>
                {t(
                  "Turn your favorite portrait into a custom 3D sculpture. Scan the base to revisit a film made from your memories.",
                  "把喜欢的照片做成一座哑光白雕塑。轻扫底座二维码，重温为你珍藏的回忆短片。",
                )}
              </p>
              {item && (
                <EditionPicker
                  items={catalog.products}
                  value={item}
                  cn={cn}
                  support={catalog.support}
                  choose={(n) => {
                    choose(n);
                    const u = new URL(location.href);
                    u.searchParams.set("people", String(n));
                    history.replaceState(null, "", u);
                  }}
                />
              )}
              <div className="price">
                {amount}{" "}
                <small>
                  {t("Includes a personalized base", "含定制刻字底座")}
                </small>
              </div>
              <div className="row actions">
                {soldOut ? (
                  <strong>{t("Today’s slots are full", "今日名额已满")}</strong>
                ) : cn && catalog.cn && !ready && !!item ? (
                  <strong>
                    请在微信小程序下单 · 今日剩余 {catalog.remaining} 件
                  </strong>
                ) : (
                  <button
                    className="primary"
                    disabled={!item}
                    onClick={() => open("order")}
                  >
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
              {item && item.people > 1 ? (
                <GroupStudy item={item} cn={cn} />
              ) : (
                <img
                  src="/mia.png"
                  alt={t(
                    "AI concept showing Mia’s portrait and an ivory sculpture holding daisies",
                    "AI 示意图，手捧雏菊的白色肖像雕塑与原照",
                  )}
                />
              )}
              <figcaption>
                {people > 1
                  ? t("Layout study · Shared base", "站位示意 · 共用刻字底座")
                  : t(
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
                (item ? item.height / 10 : "…") + " cm tall",
                "约 " + (item ? item.height / 10 : "…") + " 厘米高",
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
                  "Upload a group photo or one portrait per person. Choose a style and add a name or date.",
                  "付款后上传清晰合照，或每人一张单人照，选择风格并填写名字或纪念日。",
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
                  "Make a short film with 5–15 pictures. Publish when ready and choose whether viewers need a password.",
                  "用 5–15 张照片合成短片。发布后可扫码观看，支持设置 6 位查看密码。",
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
                "The preview is an AI illustration. Fine features, proportions and surface texture can vary in the finished print. We check each piece by hand.",
                "预览为 AI 示意，实物的细节、比例和表面纹理可能略有差异，我们会逐件检查。",
              ],
              [
                "Who can watch my video?",
                "谁可以观看视频？",
                "Anyone with the QR code can watch a published film unless you set a six-digit password. Even after transferring content management, the purchaser can change the password or permanently delete the space.",
                "发布后持码人可观看。购买人可设置 6 位查看密码，转交内容管理权后仍可修改密码或永久注销空间。",
              ],
              [
                "What happens to my photos?",
                "照片如何处理？",
                "With your permission, IAPI processes portraits for previews. Tencent AI converts the approved design into a model. Never upload portraits without permission. The waitlist only collects your email for launch news.",
                "经你授权后，IAPI 处理肖像照片生成预览，腾讯 AI 使用确认后的造型建模。请确保已获得肖像授权。开售通知仅收集邮箱用于上线提醒。",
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
            {dialog === "login" || dialog === "register" ? (
              <form
                className="delivery"
                key={dialog}
                onSubmit={(e) => {
                  e.preventDefault();
                  accountAction(
                    "/auth/" + dialog,
                    Object.fromEntries(new FormData(e.currentTarget)),
                  );
                }}
              >
                <h2>
                  {dialog === "register"
                    ? t("Create account", "注册账号")
                    : t("Sign in", "账号登录")}
                </h2>
                <p>
                  {after === "order"
                    ? t(
                        "Sign in or register to continue to checkout.",
                        "请先注册或登录，再填写收件信息。",
                      )
                    : t(
                        "Access your orders on any device.",
                        "登录后可在任意设备查看订单、继续定制。",
                      )}
                </p>
                <label>
                  {t("Email or mobile number", "邮箱或手机号")}
                  <input
                    name="login"
                    required
                    autoComplete="username"
                    maxLength={254}
                    placeholder={t(
                      "Email or phone with country code",
                      "邮箱或手机号，海外号码请加区号",
                    )}
                  />
                </label>
                <label>
                  {t("Password", "密码")}
                  <input
                    name="password"
                    type="password"
                    autoComplete={
                      dialog === "register"
                        ? "new-password"
                        : "current-password"
                    }
                    minLength={8}
                    maxLength={72}
                    placeholder={t("At least 8 characters", "至少 8 个字符")}
                    required
                  />
                </label>
                <p role="alert">{msg}</p>
                <button className="primary" disabled={busy}>
                  {busy
                    ? "…"
                    : dialog === "register"
                      ? t("Register and continue", "注册并继续")
                      : t("Sign in", "登录")}
                </button>
                <button
                  className="text"
                  type="button"
                  disabled={busy}
                  onClick={() =>
                    open(dialog === "login" ? "register" : "login")
                  }
                >
                  {dialog === "login"
                    ? t("New here? Create account", "没有账号？立即注册")
                    : t("Already registered? Sign in", "已有账号？去登录")}
                </button>
              </form>
            ) : dialog === "orders" ? (
              <>
                <h2>{t("My orders", "我的订单")}</h2>
                <p>
                  {login}{" "}
                  <button
                    className="text"
                    disabled={busy}
                    onClick={() => accountAction("/auth/logout")}
                  >
                    {t("Sign out", "退出登录")}
                  </button>
                </p>
                {account?.orders.length === 0 &&
                  t("No orders yet.", "暂无订单。")}
                {account?.orders.map(({ id, stage, created, people: n }) => (
                  <a className="order-entry" key={id} href={"/orders/" + id}>
                    <b>{cn ? stages[stage] || stage : stage}</b> · {n || 1}
                    {t((n || 1) === 1 ? " person" : " people", " 人款")} ·{" "}
                    {new Date(created).toLocaleDateString(
                      cn ? "zh-CN" : "en-US",
                    )}{" "}
                    →<br />
                    <small>{id}</small>
                  </a>
                ))}
                <p role="alert">{msg}</p>
              </>
            ) : dialog === "thanks" ? (
              <>
                <Check />
                <h2>{t("You’re on the list.", "登记成功")}</h2>
                <p>
                  {t(
                    "We’ll email you when this edition opens.",
                    "该款开售时我们将通过邮件通知你。",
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
                    ? (cn ? item?.zh : item?.en) + " · " + amount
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
                    <MainlandAddress />
                    <p>
                      即将前往支付宝收银台。支付完成后，请登录下单账号，在“我的订单”继续定制。客服{" "}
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
                      with Stripe and sign in to your account to upload your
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
                      ? t(
                          "Stripe Checkout · " + amount,
                          "去支付宝支付 " + amount,
                        )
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
