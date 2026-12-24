import { useEffect, useState } from "react";
import { Download, RefreshCw, ShieldCheck } from "lucide-react";
import "./node-versions.css";
import { external, externalBlob, materialLink } from "./external-media";

type Version = {
  version: string;
  revision: string;
  published: number;
  size: number;
  sha256: string;
  installs: number;
  online: number;
  tasks: number;
};
type Catalog = { active: string; pin: string; versions: Version[] };
const route = "admin/node/versions";

export function NodeVersions({
  api,
}: {
  api: (
    path: string,
    body?: unknown,
    signal?: AbortSignal,
  ) => Promise<Response>;
}) {
  const [data, set] = useState<Catalog>();
  const [busy, wait] = useState("");
  const [error, fail] = useState("");
  const [tick, refresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    api(route, undefined, c.signal)
      .then((r) => r.json())
      .then((d) => {
        if (!c.signal.aborted) {
          set(d);
          fail("");
        }
      })
      .catch(() => {
        if (!c.signal.aborted) fail("无法获取版本列表，请刷新重试");
      });
    return () => c.abort();
  }, [api, tick]);

  async function choose(pin: string) {
    const mode = pin ? "固定到 v" + pin : "恢复跟随最新版";
    if (
      !confirm(
        mode + "？工作站将在下次接单前强制切换，正在进行的任务不受影响。",
      )
    )
      return;
    wait("pin");
    fail("");
    try {
      set(await (await api(route, { pin })).json());
    } catch {
      fail("版本切换失败，请刷新后检查版本是否可用");
    } finally {
      wait("");
    }
  }

  async function download(v: Version) {
    wait(v.version);
    fail("");
    try {
      const path = route + "/" + v.version;
      const response = await api(external(path));
      let blob: Blob;
      try {
        const link = await materialLink(response);
        if (!link) throw Error();
        blob = await externalBlob(link);
      } catch {
        // Some object stores do not expose browser CORS for executable files.
        blob = await (await api(path)).blob();
      }
      const bytes = await crypto.subtle.digest(
        "SHA-256",
        await blob.arrayBuffer(),
      );
      const digest = Array.from(new Uint8Array(bytes), (n) =>
        n.toString(16).padStart(2, "0"),
      ).join("");
      if (digest !== v.sha256 || blob.size !== v.size) throw Error();
      const a = document.createElement("a");
      a.href = URL.createObjectURL(blob);
      a.download = "Print3D-" + v.version + ".exe";
      a.click();
      setTimeout(() => URL.revokeObjectURL(a.href), 30000);
    } catch {
      fail("下载或文件校验失败，请刷新版本后重试");
    } finally {
      wait("");
    }
  }

  return (
    <article className="node-versions">
      <div className="release-tools">
        <h2>
          <ShieldCheck size={18} /> 节点版本
        </h2>
        {data?.active && (
          <span>
            {data.pin ? "已固定" : "跟随最新"} · v{data.active}
          </span>
        )}
        {data?.pin && (
          <button disabled={!!busy} onClick={() => choose("")}>
            恢复自动更新
          </button>
        )}
        <button disabled={!!busy} onClick={() => refresh(tick + 1)}>
          <RefreshCw size={14} />
          刷新
        </button>
      </div>
      {error && <p role="alert">{error}</p>}
      {!data && !error && <p>读取版本中…</p>}
      {data && !data.versions.length && <p>暂无已发布的 Windows 节点。</p>}
      {!!data?.versions.length && (
        <>
          <div className="release-grid release-head">
            <span>Windows x64</span>
            <span>安装</span>
            <span>在线</span>
            <span>接单</span>
            <span>操作</span>
          </div>
          {data.versions.map((v) => (
            <div className="release-grid" key={v.version}>
              <div>
                <strong>v{v.version}</strong>
                {v.version === data.active && <b>接单版本</b>}
                <small title={"SHA-256 " + v.sha256}>
                  {new Date(v.published * 1000).toLocaleDateString("zh-CN")} ·{" "}
                  {v.revision.slice(0, 7)} · {(v.size / 1048576).toFixed(1)} MiB
                </small>
              </div>
              <span>
                {v.installs}
                <small>安装</small>
              </span>
              <span>
                {v.online}
                <small>在线</small>
              </span>
              <span>
                {v.tasks}
                <small>接单</small>
              </span>
              <div className="release-actions">
                <button
                  disabled={!!busy || v.version === data.pin}
                  onClick={() => choose(v.version)}
                >
                  {v.version === data.pin ? "已固定" : "固定版本"}
                </button>
                <button
                  disabled={!!busy}
                  aria-label={"下载 v" + v.version}
                  onClick={() => download(v)}
                >
                  <Download size={14} />
                  {busy === v.version ? "校验中…" : "下载"}
                </button>
              </div>
            </div>
          ))}
          <p>
            每个版本按首次连接的工作站用户去重，90
            秒内连接计为在线。新任务强制使用接单版本。仅保留最近 5
            版，固定版本移出列表后自动跟随最新版。
          </p>
        </>
      )}
    </article>
  );
}
