"use strict";
// Live LTX numbers for the home, LTX and tracker pages: reads /api/v1/supply (this site's
// read-only proxy to an SRN gateway) every 10 seconds. Text only, never HTML.
// Each page carries only some of the t-* elements; missing ones are skipped.
(() => {
  const REFRESH_MS = 10000;
  const $ = (id) => document.getElementById(id);
  let last = null, timer = 0;

  // Exact decimal from an atom count (BigInt): "1,076.32123174"; trim drops trailing zeros.
  function ltx(atoms, decimals, trim) {
    if (typeof atoms !== "string" || !/^\d+$/.test(atoms)) return "?";
    const unit = 10n ** BigInt(decimals), a = BigInt(atoms);
    const whole = (a / unit).toLocaleString("en-US");
    let frac = (a % unit).toString().padStart(decimals, "0");
    if (trim) frac = frac.replace(/0+$/, "");
    return frac ? `${whole}.${frac}` : whole;
  }
  function ageText(ms) {
    const s = Math.max(0, Math.round(ms / 1000));
    if (s < 90) return `${s} s ago`;
    if (s < 5400) return `${Math.round(s / 60)} min ago`;
    return `${(s / 3600).toFixed(1)} h ago`;
  }
  const short = (h) => (typeof h === "string" && h.length > 14 ? `${h.slice(0, 8)}…${h.slice(-4)}` : String(h));
  const set = (id, text) => { const n = $(id); if (n) n.textContent = text; };
  const setClass = (id, cls) => { const n = $(id); if (n) n.className = cls; };
  function cell(text, cls) { const td = document.createElement("td"); td.textContent = text; if (cls) td.className = cls; return td; }

  // Block ages against this device's clock.
  function paintAges() {
    const now = Date.now();
    document.querySelectorAll("#t-blocks [data-t]").forEach((n) => { n.textContent = ageText(now - Number(n.dataset.t)); });
  }

  function paint(m) {
    const d = m.coin && Number.isInteger(m.coin.decimals) ? m.coin.decimals : 8;
    const tk = (m.coin && m.coin.ticker) || "LTX";
    set("t-supply", `${ltx(m.supply_atoms, d)} ${tk}`);
    set("t-genesis", `${ltx(m.genesis_atoms, d, true)} ${tk}`);
    set("t-mined", `${ltx(m.issued_mining_atoms, d)} ${tk}`);
    set("t-settle-issued", `${ltx(m.issued_settlement_atoms, d)} ${tk}`);
    set("t-burn-fees", `${ltx(m.burned_fees_atoms, d)} ${tk}`);
    set("t-burn-names", `${ltx(m.burned_names_atoms, d, true)} ${tk}`);
    set("t-burn-settle", `${ltx(m.burned_settlement_atoms, d)} ${tk}`);
    set("t-height", Number(m.height).toLocaleString("en-US"));
    set("t-avg", m.avg_block_ms ? `${(m.avg_block_ms / 1000).toFixed(2)} s over the last ${m.avg_over_blocks} blocks` : "not enough blocks yet");
    if (/^\d+$/.test(m.base_fee_atoms || "")) set("t-basefee", m.base_fee_atoms === "1" ? "1 atom" : `${Number(m.base_fee_atoms).toLocaleString("en-US")} atoms`);
    const tbody = $("t-blocks");
    if (!tbody) return;
    const rows = (Array.isArray(m.blocks) ? m.blocks : []).map((b) => {
      const tr = document.createElement("tr");
      const age = cell("", "age");
      age.dataset.t = String(b.time_ms);
      age.title = new Date(b.time_ms).toISOString().replace("T", " ").slice(0, 19) + " UTC";
      const miner = cell(short(b.miner), "mono");
      miner.title = String(b.miner);
      tr.append(cell(Number(b.height).toLocaleString("en-US")), age, miner, cell(String(b.txs)), cell(ltx(b.reward_atoms, d), "mono"));
      return tr;
    });
    tbody.replaceChildren(...rows);
    paintAges();
  }

  async function load() {
    const ctl = new AbortController();
    const t = setTimeout(() => ctl.abort(), 9000);
    try {
      const r = await fetch("/api/v1/supply", { signal: ctl.signal, credentials: "omit", referrerPolicy: "no-referrer" });
      const text = await r.text();
      if (text.length > 65536) throw new Error("oversized answer");
      const m = JSON.parse(text);
      if (r.status !== 200) throw new Error(m && m.error ? m.error : `status ${r.status}`);
      last = m;
      paint(m);
      set("t-status", `Updated ${new Date().toLocaleTimeString()} · block ${Number(m.height).toLocaleString("en-US")} · refreshes every 10 s`);
      setClass("t-status", "status");
    } catch (e) {
      set("t-status", last ? `Could not refresh (${e.message || "network error"}); showing block ${Number(last.height).toLocaleString("en-US")}.` : `Live numbers unavailable right now (${e.message || "network error"}). Try again in a minute.`);
      setClass("t-status", "status stale");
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
