"use client";
import { useState, useEffect } from "react";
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
export default function Studio({ path }: { path: string }) {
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
    const run = () => refresh().catch((e) => msg(e.message));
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
    run();
    if (view) return;
    const s = io({ path: "/ws/" });
    s.on("updated", run);
    const n = setInterval(run, 15000);
    return () => {
      s.close();
      clearInterval(n);
    };
  }, [path]);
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
        <h2>A memory for you</h2>
        {data.video ? (
          <video controls autoPlay playsInline src={data.video} />
        ) : (
          <p>{error || "This memory has not been published yet."}</p>
        )}
      </main>
    );
  return (
    <main className="studio">
      <h2>{memory ? "Memory studio" : "Your keepsake"}</h2>
      <p role="alert">{error}</p>
      {data.id && (
        <>
          <p>
            {id} · {data.stage || (data.published ? "Published" : "Private")}
          </p>
          {data.stage === "pending" && (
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
              Checkout closed · Return to shop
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
                      "Private order link copied. Save it securely. Anyone with it can manage your order.",
                    );
                  } catch {
                    msg(
                      "Unable to copy. Keep this browser’s site data to retain order access.",
                    );
                  }
                }}
              >
                Copy private order link
              </button>
            )}
          {data.tracking && <p>Shipment · {data.tracking}</p>}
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
                  AI illustration · Monochrome filter, not a print proof.
                  Engraving: {data.engraving || "None"}
                </p>
              </>
            ))}
          {!memory && data.stage === "preview" && (
            <button
              className="primary"
              disabled={busy}
              onClick={() => act("confirm")}
            >
              Approve design & lock for production
            </button>
          )}
          {memory && data.busy && <p>Rendering your film…</p>}
          {(memory
            ? !data.busy
            : ["paid", "preview"].includes(data.stage) && data.draws < 3) && (
            <form
              onSubmit={(e) => {
                e.preventDefault();
                act(memory ? "videos" : "previews", e.currentTarget);
              }}
            >
              <h3>{memory ? "Create a film" : "Personalize your portrait"}</h3>
              <label>
                {memory ? "5–15 pictures" : "1–3 portraits"} · JPG / PNG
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
                    <option value="clay">Clay portrait</option>
                    <option value="chibi">Chibi</option>
                  </select>
                  <input
                    name="engraving"
                    placeholder="Engraving (optional)"
                    maxLength={18}
                  />
                </>
              )}
              <p>
                <input required type="checkbox" style={{ width: 18 }} /> I have
                permission to use these photos and agree to processing in China
                for this order.
              </p>
              <button className="primary" disabled={busy}>
                {busy
                  ? "Please wait…"
                  : memory
                    ? "Render film"
                    : "Generate preview · " + (3 - data.draws) + " left"}
              </button>
            </form>
          )}
          {!memory && ["paid", "preview", "paused"].includes(data.stage) && (
            <button onClick={() => act("cancel")}>Request cancellation</button>
          )}
          {!memory &&
            !["pending", "expired", "refunded", "refund_review"].includes(
              data.stage,
            ) && (
              <a href={"/studio/" + id} className="outline">
                Open memory studio →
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
                    Publish for anyone with link
                  </button>
                )}
                {data.published && (
                  <button className="outline" onClick={() => act("unpublish")}>
                    Unpublish
                  </button>
                )}
              </div>
              {data.code && (
                <a className="outline" href={"/v/" + data.code}>
                  View QR destination
                </a>
              )}
              <h3>Transfer management</h3>
              <p>
                Anyone accepting your one-time link within 24 hours will replace
                you as manager.
              </p>
              <button className="outline" onClick={() => act("transfer")}>
                Create a transfer link
              </button>
              {transfer && <p>{transfer}</p>}
              <button onClick={() => act("revoke")}>
                Revoke pending transfer
              </button>
            </>
          )}
        </>
      )}
    </main>
  );
}
