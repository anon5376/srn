// Proxy the public chain reads and one signed transfer submission. Only GET
// responses are cached. Never forward visitor headers, cookies or queries.

const DEFAULT_ORIGIN = "http://129-203-158-81.sslip.io:8880";
const TIMEOUT_MS = 8000;
const MAX_BODY = 64 * 1024;

const HEX64 = /^[0-9a-f]{64}$/;
const LABEL = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

// route returns [canonical upstream path, cache seconds] or null.
function route(parts) {
  if (parts.length < 2 || parts[0] !== "v1") return null;
  const [, kind, arg, extra] = parts;
  if (extra !== undefined) return null;
  switch (kind) {
    case "tip":
      return arg === undefined ? ["/v1/tip", 5] : null;
    case "blocks":
      return arg === undefined ? ["/v1/blocks", 5] : null;
    case "supply":
      return arg === undefined ? ["/v1/supply", 5] : null;
    case "network":
      return arg === undefined ? ["/v1/network", 10] : null;
    case "account":
    case "tx": {
      const a = (arg || "").toLowerCase();
      return HEX64.test(a) ? [`/v1/${kind}/${a}`, kind === "tx" ? 0 : 10] : null;
    }
    case "name": {
      const n = (arg || "").toLowerCase();
      if (n.length === 0 || n.length > 253 || !n.split(".").every((l) => LABEL.test(l))) return null;
      return [`/v1/name/${n}`, 15];
    }
    default:
      return null;
  }
}

const baseHeaders = {
  "Content-Type": "application/json; charset=utf-8",
  "X-Content-Type-Options": "nosniff",
  "Referrer-Policy": "no-referrer",
  "Cross-Origin-Resource-Policy": "same-origin",
  "Content-Security-Policy": "default-src 'none'; frame-ancestors 'none'",
};

function reply(status, body, maxAge, extra) {
  const h = new Headers(baseHeaders);
  h.set("Cache-Control", maxAge > 0 ? `public, max-age=${maxAge}` : "no-store");
  for (const [k, v] of Object.entries(extra || {})) h.set(k, v);
  return new Response(typeof body === "string" ? body : JSON.stringify(body), { status, headers: h });
}

// readCapped reads at most max bytes of a body, or returns null if it is larger.
async function readCapped(resp, max) {
  const len = Number(resp.headers.get("Content-Length"));
  if (len > max) return null;
  if (!resp.body) return "";
  const reader = resp.body.getReader();
  const chunks = [];
  let n = 0;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    n += value.byteLength;
    if (n > max) {
      await reader.cancel();
      return null;
    }
    chunks.push(value);
  }
  const all = new Uint8Array(n);
  let off = 0;
  for (const c of chunks) {
    all.set(c, off);
    off += c.byteLength;
  }
  return new TextDecoder("utf-8", { fatal: true }).decode(all);
}

// A small per-isolate cache in front of the Cache API (which may not be
// available on every hostname).
const memo = new Map();
const MEMO_MAX = 512;

export async function onRequest(ctx) {
  const { request, params, env } = ctx;
  const parts = Array.isArray(params.path) ? params.path : [params.path].filter(Boolean);
  const submit = parts.length === 2 && parts[0] === "v1" && parts[1] === "submit";
  const method = submit ? "POST" : "GET";
  if (request.method !== method) return reply(405, { error: "method not allowed" }, 0, { Allow: method });
  const r = submit ? ["/v1/submit", 0] : route(parts);
  if (!r) return reply(404, { error: "no such endpoint" }, 3600);
  const [path, maxAge] = r;
  const fresh = parts[1] === "account" && new URL(request.url).searchParams.get("fresh") === "1";
  const ttl = fresh ? 0 : maxAge;
  const now = Date.now();
  const cache = globalThis.caches && caches.default;
  let cacheKey, signed;
  const headers = { Accept: "application/json" };
  if (submit) {
    if ((request.headers.get("Content-Type") || "").toLowerCase() !== "application/json")
      return reply(415, { error: "expected Content-Type application/json" }, 0);
    try { signed = await readCapped(request, 32 * 1024); }
    catch { return reply(400, { error: "unreadable signed transfer" }, 0); }
    if (signed === null) return reply(413, { error: "signed transfer exceeds 32 KiB" }, 0);
    headers["Content-Type"] = "application/json";
  } else if (ttl > 0) {
    const hit = memo.get(path);
    if (hit && hit.exp > now) return reply(hit.status, hit.body, Math.ceil((hit.exp - now) / 1000), hit.extra);
    cacheKey = new Request(new URL("/api" + path, request.url).toString());
    if (cache) {
      try {
        const c = await cache.match(cacheKey);
        if (c) return c;
      } catch { /* no Cache API here */ }
    }
  }

  const origin = (env && env.GATEWAY_ORIGIN) || DEFAULT_ORIGIN;
  let up;
  try {
    up = await fetch(origin + path + (fresh ? "?fresh=1" : ""), {
      ...(fresh || parts[1] === "tx" ? {cache: "no-store"} : {}),
      method, headers, body: signed,
      redirect: "manual",
      signal: AbortSignal.timeout(TIMEOUT_MS),
    });
  } catch (e) {
    return reply(502, { error: "gateway unavailable" }, 0);
  }
  const ctype = up.headers.get("Content-Type") || "";
  if (!ctype.startsWith("application/json")) {
    return reply(502, { error: "gateway gave an unexpected answer" }, 0);
  }
  let body;
  try {
    body = await readCapped(up, MAX_BODY);
  } catch (e) {
    return reply(502, { error: "gateway gave an unreadable answer" }, 0);
  }
  if (body === null) return reply(502, { error: "gateway answer too large" }, 0);
  try {
    JSON.parse(body);
  } catch (e) {
    return reply(502, { error: "gateway gave an unexpected answer" }, 0);
  }

  // Cache good answers and "not found" briefly; pass rate limits and upstream
  // trouble through uncached, so they clear as soon as the gateway recovers.
  const status = [200, 400, 404, 413, 415, 422, 429, 502, 503].includes(up.status) ? up.status : 502;
  const extra = {};
  if (status === 429) extra["Retry-After"] = up.headers.get("Retry-After") || "10";
  const keep = ttl === 0 ? 0 : status === 200 ? ttl : status === 404 || status === 400 ? 3 : 0;
  if (keep > 0) {
    if (memo.size >= MEMO_MAX) memo.delete(memo.keys().next().value);
    memo.set(path, { status, body, extra, exp: now + keep * 1000 });
    if (cache) {
      try {
        ctx.waitUntil(cache.put(cacheKey, reply(status, body, keep, extra)));
      } catch (e) {
        /* no Cache API here */
      }
    }
  }
  return reply(status, body, keep, extra);
}
