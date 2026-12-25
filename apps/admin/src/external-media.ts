// Authenticated API requests only obtain metadata. Never pass site credentials
// or the page URL to the external object host.
export function external(path: string) {
  return path + (path.includes("?") ? "&" : "?") + "external=1";
}

async function materialGrant(response: Response) {
  if (!response.ok) throw Error("文件暂不可用");
  if (!response.headers.has("X-Print3D-Grant")) return { url: "", size: 0, expires: 0 };
  const g = await response.json();
  if (
    g.method !== "GET" ||
    new URL(g.url).protocol !== "https:" ||
    Object.keys(g.headers || {}).length
  ) {
    throw Error("无法直接打开文件外链");
  }
  return { url: g.url as string, size: Number(g.size) || 0, expires: Date.parse(g.expires_at) };
}

export async function materialLink(response: Response) {
  return (await materialGrant(response)).url;
}

async function externalResponse(url: string, signal?: AbortSignal) {
  const r = await fetch(url, {
    signal,
    credentials: "omit",
    referrerPolicy: "no-referrer",
    redirect: "error",
    cache: "no-store",
  });
  if (!r.ok) throw Object.assign(Error("文件读取失败"), { status: r.status });
  return r;
}

export async function externalBlob(url: string, signal?: AbortSignal) {
  return (await externalResponse(url, signal)).blob();
}

export type ModelProgress = { received: number; total: number; seconds?: number };

// Keep raw fetch exceptions and signed URLs out of error messages.
export class ModelReadError extends Error {
  constructor(message: string, readonly openOriginal?: () => boolean) {
    super(message);
  }
}

export async function modelBlob(
  response: Response,
  signal: AbortSignal,
  update: (progress: ModelProgress) => void,
) {
  const { url, size, expires } = await materialGrant(response);
  signal.throwIfAborted();
  const openOriginal = url ? () => {
    if (!(expires > Date.now() + 5000)) return false;
    // Top-level navigation can download even when the bucket blocks fetch.
    const a = document.createElement("a");
    a.href = url;
    a.rel = "noopener noreferrer";
    a.referrerPolicy = "no-referrer";
    a.target = "_blank";
    a.click();
    return true;
  } : undefined;
  if (url) update({ received: 0, total: size });
  let r = response;
  if (url) {
    try {
      r = await externalResponse(url, signal);
    } catch (error) {
      signal.throwIfAborted();
      const status = (error as { status?: number })?.status;
      if (status) throw new ModelReadError("存储服务读取失败（HTTP " + status + "），请重新获取外链。");
      throw new ModelReadError(
        "已获取外链，但浏览器无法读取模型。请检查网络及文件所在桶的 CORS 规则，确认允许本站 GET。",
        openOriginal,
      );
    }
  }
  if (!r.body) throw new ModelReadError("模型内容为空，请检查存储文件。");
  const total = size || Number(r.headers.get("Content-Length")) || 0;
  const start = performance.now();
  let received = 0;
  let last = -Infinity;
  const stream = r.body.pipeThrough(new TransformStream({
    transform(chunk: Uint8Array, controller) {
      received += chunk.byteLength;
      if (received > 256 * 1024 * 1024 || (size && received > size))
        throw new ModelReadError("模型大小异常，请核对原件。");
      const now = performance.now();
      if (now - last >= 200 && !signal.aborted) {
        last = now;
        const elapsed = (now - start) / 1000;
        const seconds = elapsed >= 0.5 && total > received && received > 0
          ? Math.ceil(elapsed * (total - received) / received)
          : undefined;
        update({ received, total, seconds });
      }
      controller.enqueue(chunk);
    },
  }), { signal });
  const blob = await new Response(stream).blob().catch((error) => {
    signal.throwIfAborted();
    if (error instanceof ModelReadError) throw error;
    throw new ModelReadError("模型下载中断，请重试或直接下载原件。", openOriginal);
  });
  if (!blob.size || (size && blob.size !== size))
    throw new ModelReadError("模型下载不完整，请重试或核对原件。", openOriginal);
  return blob;
}

export async function saveMaterial(response: Response, name: string) {
  const link = await materialLink(response);
  const a = document.createElement("a");
  a.download = name;
  a.rel = "noopener noreferrer";
  try {
    const blob = link ? await externalBlob(link) : await response.blob();
    const url = URL.createObjectURL(blob);
    a.href = url;
    setTimeout(() => URL.revokeObjectURL(url), 30000);
  } catch (error) {
    if (!link || !(error instanceof TypeError)) throw error;
    // A bucket with no browser CORS rule can still serve a direct navigation.
    a.href = link;
    a.target = "_blank";
  }
  a.click();
}

const partSize = 8 * 1024 * 1024;

async function retryTransfer<T>(operation: () => Promise<T>): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    try {
      return await operation();
    } catch (e) {
      const status = (e as { status?: number })?.status;
      if (attempt >= 2 || !(e instanceof TypeError || status === 429 || (status && status >= 500))) {
        if (e instanceof TypeError)
          throw Error("S3C 直传未能确认，请检查网络及存储桶 PUT 跨域配置");
        throw e;
      }
      await new Promise((resolve) => setTimeout(resolve, 500 * 2 ** attempt));
    }
  }
}

export async function uploadProduction(
  api: (path: string, body?: unknown) => Promise<Response>,
  path: string,
  revision: number,
  file: File,
  progress: (text: string) => void,
) {
  if (!file.size || file.size > 256 * 1024 * 1024)
    throw Error("请选择非空文件，最大 256 MiB");
  const upload = Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) =>
    n.toString(16).padStart(2, "0"),
  ).join("");
  const ext = file.name.split(".").pop()?.toLowerCase() || "";
  const request = { upload, ext, revision, size: file.size };
  const tags: string[] = [];
  const total = Math.ceil(file.size / partSize);
  try {
    for (let part = 1; part <= total; part++) {
      const start = (part - 1) * partSize;
      const chunk = file.slice(start, start + partSize);
      const tag = await retryTransfer(async () => {
        progress("S3C 直传 · 第 " + part + "/" + total + " 片 · " + Math.floor(start * 100 / file.size) + "%");
        const grant = await (await api(path + "/part", { ...request, part })).json();
        const target = new URL(grant.url);
        if (
          grant.method !== "PUT" || grant.size !== chunk.size ||
          target.protocol !== "https:" || target.username || target.password
        ) throw Error("S3C 上传凭据异常");
        const headers = new Headers();
        for (const [name, values] of Object.entries(grant.headers || {})) {
          if (!Array.isArray(values) || !/^(content-type|x-amz-meta-upload-id)$/i.test(name))
            throw Error("S3C 上传请求头异常");
          for (const value of values) headers.append(name, value);
        }
        // The site API adds the admin token. Never use it for the signed URL.
        const response = await fetch(target, {
          method: "PUT",
          headers,
          body: chunk,
          credentials: "omit",
          referrerPolicy: "no-referrer",
          redirect: "error",
          signal: AbortSignal.timeout(600_000),
        }).catch(() => { throw new TypeError("S3C 上传中断"); });
        if (!response.ok) {
          throw Object.assign(Error("S3C 直传失败 · HTTP " + response.status), {
            status: response.status === 403 ? 503 : response.status,
          });
        }
        const etag = response.headers.get("ETag");
        if (!etag) throw Error("未收到 S3C 分片回执，请检查跨域规则是否暴露 ETag");
        return etag;
      });
      tags.push(tag);
    }
    progress("S3C 已收齐分片，正在校验文件并登记…");
    const result = await retryTransfer(async () =>
      (await api(path + "/complete", { ...request, tags })).json(),
    );
    if (result.offset !== file.size || !result.key || result.storage !== "s3")
      throw Error("未能确认 S3C 上传结果，请刷新订单步骤查看");
  } catch (e) {
    await api(path + "/abort", request).catch(() => {});
    throw e;
  }
}
