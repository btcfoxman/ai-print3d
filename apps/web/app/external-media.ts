// Authenticated API requests only obtain metadata. Never pass site credentials
// or the page URL to the external object host.
export function external(path: string) {
  return path + (path.includes("?") ? "&" : "?") + "external=1";
}

export async function materialLink(response: Response) {
  if (!response.ok) throw Error("文件暂不可用");
  if (!response.headers.has("X-Print3D-Grant")) return "";
  const g = await response.json();
  if (
    g.method !== "GET" ||
    new URL(g.url).protocol !== "https:" ||
    Object.keys(g.headers || {}).length
  ) {
    throw Error("无法直接打开文件外链");
  }
  return g.url as string;
}

export async function externalBlob(url: string, signal?: AbortSignal) {
  const r = await fetch(url, {
    signal,
    credentials: "omit",
    referrerPolicy: "no-referrer",
    redirect: "error",
    cache: "no-store",
  });
  if (!r.ok) throw Error("文件链接已过期，请刷新重试");
  return r.blob();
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
