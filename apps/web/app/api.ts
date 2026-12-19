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
