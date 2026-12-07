"use strict";
// Live network page: reads /api/v1/network (this site's read-only proxy to an SRN gateway)
// every 30 seconds. Device text (models, capability names) is published by the devices
// themselves, so everything is written as text, never HTML.
(() => {
  const REFRESH_MS = 30000;
  const $ = (id) => document.getElementById(id);
  let last = null, timer = 0;

  const KIND = { chain: "Chain node", relay: "Relay", agent: "AI agent", web: "Web site" };
  const REACH = { direct: "Direct", "via relay": "Behind a relay", connecting: "Connecting" };
  const NAME_OPS = { name_commit: "Name reserved", name_reveal: "Name registered", name_renew: "Name renewed", name_transfer: "Name handed over" };

  function ltx(atoms, decimals) {
    if (typeof atoms !== "string" || !/^\d+$/.test(atoms)) return "?";
    const unit = 10n ** BigInt(decimals), a = BigInt(atoms);
    const frac = (a % unit).toString().padStart(decimals, "0").replace(/0+$/, "");
    const whole = (a / unit).toLocaleString("en-US");
    return frac ? `${whole}.${frac}` : whole;
  }
  function bytes(s) {
    if (typeof s !== "string" || !/^\d+$/.test(s)) return "?";
    let v = Number(s), i = 0;
    const units = ["bytes", "KiB", "MiB", "GiB", "TiB"];
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return i === 0 ? `${v} bytes` : `${v.toFixed(v < 10 ? 2 : 1)} ${units[i]}`;
  }
  function ageText(ms) {
    const s = Math.max(0, Math.round(ms / 1000));
    if (s < 90) return `${s} s ago`;
    if (s < 5400) return `${Math.round(s / 60)} min ago`;
    if (s < 172800) return `${(s / 3600).toFixed(1)} h ago`;
    return `${Math.round(s / 86400)} days ago`;
  }
  const num = (n) => (Number.isFinite(n) ? n.toLocaleString("en-US") : "?");
  const set = (id, text) => { const n = $(id); if (n) n.textContent = text; };
  function cell(text, cls) { const td = document.createElement("td"); td.textContent = text; if (cls) td.className = cls; return td; }
  function emptyRow(cols, text) { const tr = document.createElement("tr"); const td = cell(text); td.colSpan = cols; tr.append(td); return tr; }
  const who = (addr, role) => (addr ? (role ? `${KIND[role] || role} ${addr}` : addr) : "");

  function what(e) {
    const to = e.to_role === "agent" ? "an AI agent" : e.to_role === "relay" ? "a relay" : "";
    switch (e.kind) {
      case "transfer": return "Transfer";
      case "channel_open": return to ? `Opened a paid channel to ${to}` : "Opened a paid channel";
      case "channel_claim": return e.to_role === "relay" ? "Relay paid for traffic" : e.to_role === "agent" ? "AI agent paid for work" : "Payment settled";
      case "channel_refund": return "Unused channel refunded";
      default: return NAME_OPS[e.kind] || (String(e.kind).startsWith("name_") ? "Name record changed" : String(e.kind));
    }
  }

  function paintAges() {
    const now = Date.now();
    document.querySelectorAll("[data-t]").forEach((n) => { n.textContent = ageText(now - Number(n.dataset.t)); });
  }

  function paintDevices(d) {
    const tbody = $("n-devices");
    if (d.error || !Array.isArray(d.list)) {
      ["n-total", "n-chain", "n-relay", "n-agent", "n-web"].forEach((id) => set(id, "?"));
      if (tbody) tbody.replaceChildren(emptyRow(4, d.error || "The device list is unavailable right now."));
      return;
    }
    const by = d.by_role || {};
    set("n-total", num(d.total));
    set("n-chain", num(by.chain || 0));
    set("n-relay", num(by.relay || 0));
    set("n-agent", num(by.agent || 0));
    set("n-web", num(by.web || 0));
    const note = $("n-agents-none");
    if (note) note.hidden = (by.agent || 0) > 0;
    if (!tbody) return;
    const rows = d.list.map((e) => {
      const tr = document.createElement("tr");
      const offers = [];
      if (e.model) offers.push(e.model_family && !e.model.includes(e.model_family) ? `${e.model} (${e.model_family})` : e.model);
      if (Array.isArray(e.capabilities) && e.capabilities.length) offers.push(`offers: ${e.capabilities.join(", ")}`);
      if (e.role === "relay" && /^\d+$/.test(e.price_per_kib_atoms || "")) offers.push(`${e.price_per_kib_atoms} atoms per KiB carried`);
      tr.append(cell(String(e.id), "mono"), cell(KIND[e.role] || String(e.role)), cell(REACH[e.reach] || String(e.reach)), cell(offers.join("; ") || "—"));
      return tr;
    });
    tbody.replaceChildren(...(rows.length ? rows : [emptyRow(4, "No devices are announced right now.")]));
    if (d.total > d.list.length) tbody.append(emptyRow(4, `…and ${num(d.total - d.list.length)} more.`));
  }

  function paintActivity(a, dec, tk) {
    const c = a.counts || {};
    set("n-bytes", bytes(a.relayed_bytes_approx));
    set("n-relay-paid", `${ltx(a.paid_to_relays_atoms, dec)} ${tk} in ${num(a.relay_payments)} payments`);
    set("n-agent-paid", `${ltx(a.paid_to_agents_atoms, dec)} ${tk} in ${num(a.agent_payments)} payments`);
    set("n-other-paid", `${ltx(a.paid_to_others_atoms, dec)} ${tk} in ${num(a.other_payments)} payments`);
    set("n-txs", `${num(a.transactions)}: ${num(c.transfer || 0)} transfers, ${num(c.channel_open || 0)} channels opened, ` +
      `${num(c.channel_claim || 0)} payments settled, ${num(c.channel_refund || 0)} refunds, ${num(c.name || 0)} name actions`);
    set("n-since", a.since_ms ? new Date(a.since_ms).toISOString().slice(0, 10) : "the start");
    const tbody = $("n-recent");
    if (!tbody) return;
    const rows = (Array.isArray(a.recent) ? a.recent : []).map((e) => {
      const tr = document.createElement("tr");
      const age = cell("", "age");
      age.dataset.t = String(e.time_ms);
      age.title = `block ${e.height} · ` + new Date(e.time_ms).toISOString().replace("T", " ").slice(0, 19) + " UTC";
      const path = e.to ? `${who(e.from, e.from_role)} → ${who(e.to, e.to_role)}` : who(e.from, e.from_role);
      tr.append(age, cell(what(e)), cell(path, "mono"), cell(e.amount_atoms ? `${ltx(e.amount_atoms, dec)} ${tk}` : "—", "mono"));
      return tr;
    });
    tbody.replaceChildren(...(rows.length ? rows : [emptyRow(4, "No transactions yet.")]));
  }

  function paint(m) {
    const dec = m.coin && Number.isInteger(m.coin.decimals) ? m.coin.decimals : 8;
    const tk = (m.coin && m.coin.ticker) || "LTX";
    paintDevices(m.devices || {});
    paintActivity(m.activity || {}, dec, tk);
    paintAges();
  }

  async function load() {
    const ctl = new AbortController();
    const t = setTimeout(() => ctl.abort(), 15000);
    try {
      const r = await fetch("/api/v1/network", { signal: ctl.signal, credentials: "omit", referrerPolicy: "no-referrer" });
      const text = await r.text();
      if (text.length > 65536) throw new Error("oversized answer");
      const m = JSON.parse(text);
      if (r.status !== 200) throw new Error(m && m.error ? m.error : `status ${r.status}`);
      last = m;
      paint(m);
      set("n-status", `Updated ${new Date().toLocaleTimeString()} · block ${Number(m.height).toLocaleString("en-US")} · refreshes every 30 s`);
      const s = $("n-status"); if (s) s.className = "status";
    } catch (e) {
      set("n-status", last ? `Could not refresh (${e.message || "network error"}); showing block ${Number(last.height).toLocaleString("en-US")}.` : `Live numbers unavailable right now (${e.message || "network error"}). Try again in a minute.`);
      const s = $("n-status"); if (s) s.className = "status stale";
    } finally {
      clearTimeout(t);
    }
  }

  function tick() {
    clearTimeout(timer);
    if (document.hidden) return; // resumes on visibilitychange
    load().finally(() => { timer = setTimeout(tick, REFRESH_MS); });
  }
  document.addEventListener("visibilitychange", () => { if (!document.hidden) tick(); });
  setInterval(paintAges, 1000);
  tick();
})();
