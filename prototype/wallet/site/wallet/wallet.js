"use strict";
// ---- the one config constant ----
const WALLET = {
  // OWNER TO CHOOSE: the coin's display name and ticker. Change the same pair in
  // prototype/internal/gateway/gateway.go (CoinName, CoinTicker).
  coin: { name: "Lattice", ticker: "LTX" },
  // Default: this site's own proxy (functions/api/[[path]].js) to an
  // SRN gateway. A viewer can switch to a gateway on their own machine under
  // "Gateway address" (http://127.0.0.1:8090 by default for `srn gateway`).
  gateway: "/api",
  maxWatched: 12,
};

const $ = (id) => document.getElementById(id);
const store = {
  key: "srn-wallet.v1",
  read() { try { return JSON.parse(localStorage.getItem(this.key)) || {}; } catch (e) { return {}; } },
  write(v) { try { localStorage.setItem(this.key, JSON.stringify(v)); } catch (e) { /* private mode: keep in memory */ } },
};
let state = Object.assign({ watched: [], gateway: "" }, store.read());
if (!Array.isArray(state.watched)) state.watched = [];
// Screen legacy watches before displaying them, fetching them or saving again.
let unrestored = state.watched.splice(0);
for (const w of unrestored) if (w?.kind === "account") knownWallets.add(String(w.q).toLowerCase());
const save = () => { if (!unrestored.length) store.write(state); };
const localViewer = ["localhost", "127.0.0.1", "[::1]"].includes(location.hostname);
$("gwDetails").hidden = !localViewer;
const gateway = () => (localViewer && state.gateway) || WALLET.gateway;

let tip = null, tipAt = 0, current = null;

// ---- DOM helper: text only, never HTML strings ----
function el(tag, attrs, ...kids) {
  const svg = tag === "svg" || tag === "rect";
  const n = svg ? document.createElementNS("http://www.w3.org/2000/svg", tag) : document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === "on") for (const [ev, f] of Object.entries(v)) n.addEventListener(ev, f);
    else if (k === "style") n.style.cssText = v; // CSSOM, allowed by a CSP without 'unsafe-inline'
    else n.setAttribute(k, v === true ? "" : v);
  }
  for (const c of kids.flat()) if (c != null && c !== false) n.append(c.nodeType ? c : String(c));
  return n;
}

// ---- amounts: exact, from atoms (BigInt) ----
function decimals() {
  const apc = tip && tip.coin && tip.coin.atoms_per_coin;
  return apc && /^10*$/.test(apc) ? apc.length - 1 : null;
}
function amountParts(atomsStr) {
  const d = decimals();
  if (d == null || !/^\d+$/.test(atomsStr)) return null;
  const a = BigInt(atomsStr), unit = 10n ** BigInt(d);
  const whole = (a / unit).toLocaleString("en-US");
  const frac = (a % unit).toString().padStart(d, "0");
  const keep = frac.replace(/0+$/, "");
  return { whole, frac: keep, zeros: frac.slice(keep.length), d };
}
function amountEl(atomsStr, fallback) {
  const p = amountParts(atomsStr);
  const ticker = el("span", { class: "ticker" }, WALLET.coin.ticker);
  if (!p) return el("p", { class: "amount" }, fallback || "?", ticker);
  return el("p", { class: "amount", "aria-label": `${p.whole}.${p.frac}${p.zeros} ${WALLET.coin.name}` },
    p.whole, el("span", { class: "frac" }, p.d ? "." + p.frac : ""), el("span", { class: "zeros" }, p.zeros), ticker);
}
function amountText(atomsStr) {
  const p = amountParts(atomsStr);
  return p ? `${p.whole}.${p.frac}${p.zeros}` : "?";
}
const num = (n) => (typeof n === "bigint" ? n : Number(n)).toLocaleString("en-US");

// ---- fingerprints: 32 bytes as 32 bars, and the hex in groups of four ----
function bytesOf(hex) { const b = []; for (let i = 0; i + 1 < hex.length; i += 2) b.push(parseInt(hex.slice(i, i + 2), 16)); return b; }
function barsEl(hex, mini) {
  const b = bytesOf(hex), w = 32 * 4;
  const svg = el("svg", { class: mini ? "" : "bars", viewBox: `0 0 ${w} 64`, preserveAspectRatio: "none", "aria-hidden": "true" });
  b.forEach((v, i) => {
    const h = 6 + Math.round((v / 255) * 58);
    svg.append(el("rect", { x: i * 4, y: 64 - h, width: 2.6, height: h, fill: "currentColor", class: !mini && i < 4 ? "hi" : null /* the four bytes the short form shows */, style: `--i:${i}` }));
  });
  return svg;
}
function hexGrid(hex) {
  const g = el("div", { class: "hexgrid", "aria-label": hex });
  for (let i = 0; i < hex.length; i += 4) g.append(el("span", { "aria-hidden": "true" }, hex.slice(i, i + 4)));
  return g;
}
const shortHex = (h) => h.slice(0, 8) + "…" + h.slice(-6);

// ---- gateway ----
async function api(path) {
  const ctl = new AbortController();
  const t = setTimeout(() => ctl.abort(), 12000);
  let r;
  try {
    r = await fetch(gateway() + path, { signal: ctl.signal, mode: "cors", credentials: "omit", cache: "no-store", referrerPolicy: "no-referrer" });
  } catch (e) {
    throw { offline: true };
  } finally { clearTimeout(t); }
  if (r.status === 429) throw { message: "The gateway is limiting requests from this address. Wait a few seconds and try again." };
  const text = await r.text();
  if (text.length > 65536) throw { message: "The gateway sent an oversized answer." };
  let body = {};
  try { body = JSON.parse(text); } catch (e) { throw { message: "The gateway did not answer with JSON." }; }
  return { status: r.status, body };
}

// ---- chain tip ----
function ageText(ms) {
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 90) return `${s} s ago`;
  if (s < 5400) return `${Math.round(s / 60)} min ago`;
  return `${(s / 3600).toFixed(1)} h ago`;
}
function paintTip() {
  if (!tip) return;
  const age = (tip.age_ms || 0) + (Date.now() - tipAt);
  const a = $("tipAge");
  a.textContent = tip.time_ms ? ageText(age) : "age unknown";
  a.className = age > 10 * 60 * 1000 ? "stale" : "";
  a.title = tip.time_ms ? "Block time " + new Date(tip.time_ms).toISOString() : "";
}
async function loadTip() {
  try {
    const { status, body } = await api("/v1/tip");
    if (status !== 200) throw { message: body.error };
    const old = tip && tip.height;
    tip = body; tipAt = Date.now();
    const h = $("tipHeight");
    h.textContent = num(tip.height);
    if (old != null && old !== tip.height) { h.classList.add("fresh"); requestAnimationFrame(() => requestAnimationFrame(() => h.classList.remove("fresh"))); }
    $("tipHash").textContent = tip.hash.slice(0, 4) + " " + tip.hash.slice(4, 8) + " … " + tip.hash.slice(-4);
    $("tipHash").title = "Tip block hash " + tip.hash;
    $("tip").title = "Chain " + tip.chain_id;
    paintTip(); paintProvenance(); loadBlocks();
    return true;
  } catch (e) {
    $("tipAge").textContent = e.offline ? "gateway offline" : "tip unavailable";
    $("tipAge").title = e.message || "";
    $("tipAge").className = "stale";
    return false;
  }
}

const isProxy = (gw) => gw.startsWith("/");
// ---- latest blocks (hidden if the gateway has no /v1/blocks) ----
let blocksHeight = null;
async function loadBlocks() {
  if (!tip || tip.height === blocksHeight) return;
  try {
    const { status, body } = await api("/v1/blocks");
    if (status !== 200 || !Array.isArray(body.blocks)) { $("blocks").hidden = true; return; }
    blocksHeight = tip.height;
    $("blockList").replaceChildren(...body.blocks.slice(0, 10).map((b) => el("li", { title: `Block ${b.height}\nhash ${b.hash}\nminer ${b.miner}` },
      el("b", {}, num(b.height)), el("span", { class: "b-hash" }, shortHex(b.hash)),
      el("span", { class: "b-age", "data-t": b.time_ms }, b.time_ms ? ageText(Date.now() - b.time_ms) : ""))));
    $("blocks").hidden = body.blocks.length === 0;
  } catch (e) { /* keep the last list */ }
}
function paintBlockAges() {
  // ages from the gateway's clock offset, so a skewed viewer clock does not distort them
  const skew = tip && tip.served_at_ms ? tipAt - tip.served_at_ms : 0;
  document.querySelectorAll("#blockList [data-t]").forEach((n) => { const t = Number(n.dataset.t); if (t) n.textContent = ageText(Date.now() - skew - t); });
}

function paintProvenance() {
  const p = $("provenance"), gw = gateway(), proxy = isProxy(gw);
  const src = (tip && tip.source) || {};
  let cmd = `srn status -addr ${src.node || "…"} -id ${src.node_id || "…"}`;
  if (current && current.account) cmd += ` -account ${current.account}`;
  p.replaceChildren(proxy ? "Data from this site's proxy " : "Data from gateway ", el("code", {}, proxy ? location.origin + gw : gw),
    proxy ? " to one SRN gateway (a classical HTTPS bridge to SRN). " : " (a classical HTTP bridge to SRN, on this machine). ",
    "Verify with ", el("code", {}, cmd), ".");
  return cmd;
}

// ---- lookups ----
function classify(raw) {
  let q = raw.trim().toLowerCase().replace(/^srn:\/\//, "").replace(/\/+$/, "");
  if (/^[0-9a-f]{64}$/.test(q)) return { kind: "account", q };
  if (/^[a-z0-9-]+(\.[a-z0-9-]+)*$/.test(q) && q.length <= 253) return { kind: "name", q };
  return null;
}

function isWatched(q) { return state.watched.some((w) => w.q === q); }
async function toggleWatch(c) {
  if (isWatched(c.q)) state.watched = state.watched.filter((w) => w.q !== c.q);
  else {
    if (!await safeLookup(c) || isWatched(c.q) || state.watched.length >= WALLET.maxWatched) return;
    state.watched.unshift(c);
  }
  save();
  paintWatch();
  if (current?.q === c.q) current.render();
}

function slipHead(kindText, c, extra) {
  const watched = isWatched(c.q);
  const full = !watched && state.watched.length >= WALLET.maxWatched;
  return el("div", { class: "slip-head" },
    el("span", { class: "kind" }, kindText),
    extra,
    el("button", { class: "btn", type: "button", disabled: full, title: full ? `At most ${WALLET.maxWatched} entries` : null,
      on: { click: () => toggleWatch(c) } }, watched ? "Stop watching" : "Watch"));
}
function copyBtn(text, label) {
  const b = el("button", { class: "btn quiet", type: "button" }, label);
  b.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(text); b.textContent = "Copied"; } catch (e) { b.textContent = "Copy failed"; }
    setTimeout(() => (b.textContent = label), 1400);
  });
  return b;
}
function message(c, ...paras) {
  const r = $("result");
  r.hidden = false;
  r.replaceChildren(el("div", { class: "slip-msg fade" }, paras.map((p) => el("p", {}, p))));
}
function offlineMessage() {
  if (!localViewer) return message(null, "The testnet gateway did not answer. Try again in a minute.");
  if (isProxy(gateway())) return message(null, "The gateway behind this site did not answer. Try again in a minute.",
    el("span", {}, "You can also run ", el("code", {}, "srn gateway -seed <host:port> -seed-id <root id>"),
      " yourself and set http://127.0.0.1:8090 under “Gateway address” at the bottom of the page."));
  message(null, `The gateway at ${gateway()} did not answer.`,
    el("span", {}, "Start one on this machine with ", el("code", {}, "srn gateway -seed <host:port> -seed-id <root id>"),
      ", or set another address under “Gateway address” at the bottom of the page."));
}

function blocksToDate(height) {
  if (!tip || !tip.time_ms || !tip.spacing_ms || height <= tip.height) return null;
  const t = tip.time_ms + (height - tip.height) * tip.spacing_ms;
  return new Intl.DateTimeFormat("en-GB", { day: "numeric", month: "short", year: "numeric" }).format(new Date(t));
}
function fingerprint(hex) {
  return el("div", { class: "fp" }, barsEl(hex), hexGrid(hex));
}
function verifyRow() {
  const cmd = paintProvenance();
  return el("div", { class: "verify" }, el("code", {}, cmd), copyBtn(cmd, "Copy"));
}

function renderAccount(c, a) {
  current = { q: c.q, account: a.address, render: () => renderAccount(c, a) };
  balances.set(c.q, { atoms: a.balance_atoms, hex: a.address });
  knownWallets.add(a.address);
  const r = $("result");
  r.replaceChildren(
    slipHead("Account", c, copyBtn(a.address, "Copy address")),
    el("div", { class: "slip-body fade" },
      el("p", { class: "label" }, "Balance"),
      amountEl(a.balance_atoms, a.balance),
      el("p", { class: "atoms" }, `${num(BigInt(a.balance_atoms))} atoms · ${num(a.nonce)} transactions sent · at block ${num(a.height)}`),
      fingerprint(a.address),
      verifyRow()));
  r.hidden = false;
}

function renderName(c, n) {
  current = { q: c.q, account: n.owner, render: () => renderName(c, n) };
  if (n.owner_account) balances.set(c.q, { atoms: n.owner_account.balance_atoms, hex: n.owner });
  knownWallets.add(n.owner);
  const sub = n.name !== n.top;
  const exp = blocksToDate(n.expiry_height), grace = blocksToDate(n.grace_end_height);
  const statusWord = n.status === "active" ? "Active" : n.status === "grace" ? "In its grace period" : n.status;
  let line = `${statusWord}. Registered at block ${num(n.registered_height)}, paid through block ${num(n.expiry_height)}` + (exp ? ` (about ${exp}).` : ".");
  if (sub) line += ` ${n.name} is a subname of ${n.top}; owner and term are ${n.top}’s.`;
  if (n.pending_change) line += " A transfer or recovery is pending on chain.";
  const facts = el("dl", { class: "facts" });
  const row = (k, ...v) => facts.append(el("dt", {}, k), el("dd", {}, ...v));
  row("Owner", el("button", { class: "link", type: "button", title: "Look up this account", on: { click: () => go(n.owner) } }, shortHex(n.owner)));
  row("Paid through", `block ${num(n.expiry_height)}`, exp ? el("span", { class: "sub" }, `  about ${exp}`) : "");
  row("Grace ends", `block ${num(n.grace_end_height)}`, grace ? el("span", { class: "sub" }, `  about ${grace}`) : "");
  row("Rent per term", `${amountText(n.fee_per_term_atoms)} ${WALLET.coin.ticker}`);
  if (n.record) {
    row("Points to server", n.record.server_id.match(/.{1,4}/g).join(" "));
    if (n.record.endpoints.length) row("Endpoint", n.record.endpoints.join(", "));
    if (n.record.expires_unix) row("Record signed until", new Date(n.record.expires_unix * 1000).toISOString().slice(0, 16).replace("T", " ") + " UTC");
  } else {
    row("Signed record", el("span", { class: "sub" }, n.record_error || "none"));
  }
  const body = el("div", { class: "slip-body fade" },
    el("h2", { class: "name-title" }, n.name),
    el("p", { class: "name-line" }, line),
    el("p", { class: "label" }, "Owner balance"));
  if (n.owner_account) body.append(amountEl(n.owner_account.balance_atoms, n.owner_account.balance),
    el("p", { class: "atoms" }, `${num(BigInt(n.owner_account.balance_atoms))} atoms · at block ${num(n.owner_account.height)}`));
  else body.append(el("p", { class: "atoms" }, "Owner balance unavailable right now."));
  body.append(fingerprint(n.owner), facts, verifyRow());
  $("result").replaceChildren(slipHead("Name", c), body);
  $("result").hidden = false;
}

async function show(c, version) {
  message(c, `Looking up ${c.kind === "account" ? shortHex(c.q) : c.q}…`);
  if (!tip && !(await loadTip())) return $("tipAge").title ? message(c, $("tipAge").title) : offlineMessage();
  if (version !== lookupVersion) return;
  try {
    if (c.kind === "account") {
      const { status, body } = await api("/v1/account/" + c.q);
      if (version !== lookupVersion) return;
      if (status !== 200) return message(c, body.error || `The gateway answered ${status}.`);
      renderAccount(c, body);
    } else {
      const { status, body } = await api("/v1/name/" + encodeURIComponent(c.q));
      if (version !== lookupVersion) return;
      if (status === 404 && body.status) {
        current = null;
        return message(c, `${c.q} is not registered.`,
          `Registering ${body.top} burns ${amountText(body.fee_per_term_atoms)} ${WALLET.coin.ticker} per term.`);
      }
      if (status !== 200) return message(c, body.error ? `${body.error[0].toUpperCase()}${body.error.slice(1)}.` : `The gateway answered ${status}.`);
      renderName(c, body);
    }
  } catch (e) {
    e.offline ? offlineMessage() : message(c, e.message || "Lookup failed.");
  }
}

let lookupVersion = 0;
function clearFragment() { history.replaceState(null, "", location.pathname + location.search); }

async function safeLookup(c) {
  if (c.kind !== "account") return true;
  const origin = gateway();
  try {
    const safe = await checkPublicAddress(c.q, $("sender").textContent, async derived => {
      const { status, body } = await api("/v1/account/" + derived + "?fresh=1");
      if (origin !== gateway() || status !== 200) throw Error();
      return body;
    });
    if (safe) return true;
  } catch (err) {
    rejectLookup(c, err.message);
    return null; // Retry stored entries on a later refresh.
  }
  state.watched = state.watched.filter(w => w.q !== c.q);
  save();
  paintWatch();
  rejectLookup(c, seedWarning);
  return false;
}

function rejectLookup(c, warning) {
  if (classify($("q").value)?.q === c.q) $("q").value = "";
  if (classify(location.hash.slice(1))?.q === c.q) clearFragment();
  current = null;
  message(null, warning);
}
async function go(raw) {
  const version = ++lookupVersion;
  const c = classify(raw);
  if (!c) return message(null, "That is neither an address (64 hex characters) nor an SRN name.");
  if (!await safeLookup(c) || version !== lookupVersion) return;
  $("q").value = c.q;
  history.replaceState(null, "", "#" + c.q);
  return show(c, version);
}

function openFragment() {
  const raw = location.hash.slice(1);
  if (raw) { clearFragment(); return go(raw); }
}
window.addEventListener("wallet-loaded", e => knownWallets.add(e.detail));
window.addEventListener("wallet-forgotten", () => {
  ++lookupVersion;
  $("q").value = "";
});

// ---- watch list ----
const balances = new Map();
function paintWatch() {
  const ol = $("watchList");
  ol.replaceChildren(...state.watched.map((w) => {
    const b = balances.get(w.q);
    return el("li", {},
      b && b.hex ? barsEl(b.hex, true) : el("span"),
      el("button", { class: "w-label", type: "button", title: w.q, on: { click: () => go(w.q) } }, w.kind === "account" ? shortHex(w.q) : w.q),
      el("span", { class: "w-bal" }, b ? (b.atoms ? amountText(b.atoms) : "–") : "…"),
      el("button", { class: "w-x", type: "button", "aria-label": `Stop watching ${w.q}`, on: { click: () => toggleWatch(w) } }, "×"));
  }));
  $("watchEmpty").hidden = state.watched.length > 0;
  $("refreshBtn").hidden = state.watched.length === 0 && unrestored.length === 0;
}
let refreshing = false;
async function refreshWatched() {
  if (refreshing) return;
  refreshing = true;
  try {
    if (!tip && !(await loadTip())) return;
    for (const entry of [...unrestored, ...state.watched]) {
      const c = typeof entry?.q === "string" && classify(entry.q);
      const safe = c ? await safeLookup(c) : false;
      if (safe === null) continue;
      if (unrestored.includes(entry)) {
        unrestored = unrestored.filter(w => w !== entry);
        if (safe && !isWatched(c.q)) state.watched.push(c);
        save();
      }
      if (!safe || !isWatched(c.q)) continue;
      try {
        const { status, body } = await api("/v1/" + c.kind + "/" + encodeURIComponent(c.q));
        const acct = c.kind === "account" ? body : body.owner_account;
        balances.set(c.q, status === 200 && acct ? { atoms: acct.balance_atoms, hex: acct.address } : {});
        if (status === 200 && c.kind === "name") knownWallets.add(body.owner);
      } catch { balances.set(c.q, {}); }
    }
  } finally {
    refreshing = false;
    paintWatch();
  }
}

// ---- gateway settings ----
function checkGateway(s) {
  if (s.trim() === WALLET.gateway) return [WALLET.gateway, ""];
  let u;
  try { u = new URL(s.trim()); } catch (e) { return [null, "Not a URL."]; }
  const local = ["127.0.0.1", "localhost"].includes(u.hostname);
  // The page's Content-Security-Policy allows only this site and this machine.
  if (!local || (u.protocol !== "http:" && u.protocol !== "https:")) return [null, `Use ${WALLET.gateway} (this site) or a gateway on this machine, such as http://127.0.0.1:8090.`];
  if (u.username || u.password || u.search || u.hash) return [null, "Give only the origin and path, no credentials or query."];
  return [u.origin + u.pathname.replace(/\/+$/, ""), ""];
}
$("gwForm").addEventListener("submit", (e) => {
  e.preventDefault();
  const [v, err] = checkGateway($("gwInput").value);
  $("gwErr").textContent = err;
  if (!v) return;
  state.gateway = v === WALLET.gateway ? "" : v;
  save(); restart();
});
$("gwReset").addEventListener("click", () => { state.gateway = ""; save(); $("gwErr").textContent = ""; restart(); });

function restart() {
  ++lookupVersion;
  tip = null; balances.clear(); blocksHeight = null; $("blocks").hidden = true;
  $("gwInput").value = gateway();
  $("tipHeight").textContent = "—"; $("tipHash").textContent = ""; $("tipAge").textContent = "connecting"; $("tipAge").className = "";
  paintProvenance(); paintWatch();
  openFragment();
  loadTip().then(refreshWatched);
}

$("lookup").addEventListener("submit", (e) => { e.preventDefault(); go($("q").value); });
document.querySelectorAll("[data-q]").forEach((b) => b.addEventListener("click", () => go(b.dataset.q)));
$("refreshBtn").addEventListener("click", () => { balances.clear(); paintWatch(); refreshWatched(); });
window.addEventListener("hashchange", openFragment);
restart();
setInterval(() => { paintTip(); paintBlockAges(); }, 1000);
setInterval(loadTip, 15000);
