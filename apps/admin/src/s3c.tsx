import { useEffect, useState } from "react";
import { HardDrive, KeyRound, RefreshCw, ShieldCheck } from "lucide-react";
import "./s3c.css";

type Config = {
  endpoint: string;
  bucket: string;
  prefix: string;
  releases: string;
  configured: boolean;
  override: boolean;
  minutes: number;
  versions: number;
  objects: number;
  pending: number;
};
export function S3Config({
  api,
}: {
  api: (p: string, body?: unknown, signal?: AbortSignal) => Promise<Response>;
}) {
  const [data, set] = useState<Config>();
  const [token, change] = useState("");
  const [minutes, ttl] = useState(15);
  const [busy, wait] = useState(false);
  const [note, show] = useState("");
  const [error, fail] = useState("");
  const [tick, refresh] = useState(0);
  useEffect(() => {
    const c = new AbortController();
    api("admin/s3c", undefined, c.signal)
      .then((r) => r.json())
      .then((d) => {
        if (!c.signal.aborted) {
          set(d);
          ttl(d.minutes);
          change("");
          fail("");
          show("");
        }
      })
      .catch(() => {
        if (!c.signal.aborted) fail("无法读取存储配置，请刷新重试");
      });
    return () => c.abort();
  }, [api, tick]);
  async function apply(save: boolean, reset = false) {
    if (
      save &&
      (reset || token) &&
      !confirm(
        "切换令牌将影响全站物料与节点版本，请确认新令牌有本站目录的读写和删除权限。",
      )
    )
      return;
    wait(true);
    show("");
    fail("");
    try {
      const r = await api("admin/s3c", {
        token: reset ? "" : token,
        minutes,
        save,
        reset,
      });
      const d = await r.json();
      if (save) {
        set(d);
        change("");
      }
      show(
        save
          ? "配置已保存，其他服务将在 15 秒内同步。"
          : "读取链接签发成功，未修改配置。",
      );
    } catch (e) {
      fail(e instanceof Error ? e.message : "存储服务暂不可用");
    } finally {
      wait(false);
    }
  }
  return (
    <article className="s3c-card">
      <div className="s3c-title">
        <HardDrive size={19} />
        <h1>S3C存储配置</h1>
        {data && <span>{data.configured ? "已配置" : "未配置"}</span>}
        <button disabled={busy} onClick={() => refresh(tick + 1)}>
          <RefreshCw size={14} />
          刷新
        </button>
      </div>
      {data && (
        <>
          <div className="s3c-stats">
            <div>
              已转存物料<strong>{data.objects}</strong>
            </div>
            <div>
              待转存<strong>{data.pending}</strong>
            </div>
            <div>
              节点版本<strong>{data.versions} / 5</strong>
            </div>
          </div>
          <dl>
            <dt>服务地址</dt>
            <dd>{data.endpoint}</dd>
            <dt>存储桶</dt>
            <dd>{data.bucket}</dd>
            <dt>项目目录</dt>
            <dd>{data.prefix}</dd>
            <dt>节点版本目录</dt>
            <dd>{data.releases}</dd>
          </dl>
          <p>
            服务地址、存储桶和目录由部署配置管理。更新令牌前，请确认它能访问现有文件。
          </p>
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void apply(true);
            }}
          >
            <div className="s3c-fields">
              <label>
                <span>
                  <KeyRound size={14} /> 访问令牌 ·{" "}
                  {data.override ? "后台已设置" : "使用部署配置"}
                </span>
                <input
                  type="password"
                  autoComplete="new-password"
                  disabled={busy}
                  value={token}
                  onChange={(e) => {
                    change(e.target.value);
                    show("");
                  }}
                  placeholder="留空保留现有令牌"
                />
              </label>
              <label>
                <span>节点下载链接有效期</span>
                <select
                  disabled={busy}
                  value={minutes}
                  onChange={(e) => {
                    ttl(+e.target.value);
                    show("");
                  }}
                >
                  {[...new Set([5, 10, 15, 30, 60, minutes])]
                    .sort((a, b) => a - b)
                    .map((n) => (
                      <option value={n} key={n}>
                        {n} 分钟
                      </option>
                    ))}
                </select>
              </label>
            </div>
            <div className="s3c-actions">
              <button disabled={busy} type="submit">
                {busy ? "检测中…" : "验证并保存"}
              </button>
              <button
                disabled={busy}
                type="button"
                onClick={() => apply(false)}
              >
                <ShieldCheck size={15} />
                测试读取权限
              </button>
              {data.override && (
                <button
                  disabled={busy}
                  type="button"
                  onClick={() => apply(true, true)}
                >
                  恢复部署令牌
                </button>
              )}
            </div>
          </form>
        </>
      )}
      {note && <p role="status">{note}</p>}
      {error && <p role="alert">{error}</p>}
    </article>
  );
}
