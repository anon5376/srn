import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";

const script = ["address-check.js","wallet.js"].map(name => readFileSync(new URL("./site/wallet/"+name, import.meta.url), "utf8")).join("\n");
const candidate = "11".repeat(32), derived = "22".repeat(32);
const warning = "This looks like a private key (.seed). Never paste it here. Use 'Load key' in the Send section.";

function page({ balance = "0", nonce = "0", known = false, source = "form", status = 200, cachedZero = false, extra = {} } = {}) {
  const requests = [], urls = [], saves = [], elements = new Map(), events = {};
  function element() {
    return { value:"", textContent:"", nodeType:1, style:{}, children:[],
      setAttribute() {}, addEventListener(k,f) { this[k] = f; },
      replaceChildren(...c) { this.children = c; }, append(...c) { this.children.push(...c); } };
  }
  function field(id) {
    if (!elements.has(id)) elements.set(id,element());
    return elements.get(id);
  }
  if (known) field("sender").textContent = derived;
  const location = { hash:source === "fragment" ? "#" + candidate : "", hostname:"test.invalid", pathname:"/wallet/", search:"" };
  const watched = source === "storage" ? [{ q:candidate,kind:"account" }] : [];
  let derivations = 0;
  class Worker {
    postMessage({ op, seed }) {
      assert.equal(op,"load");
      assert.equal(Buffer.from(seed).toString("hex"),candidate);
      derivations++;
      this.onmessage({ data:{address:derived} });
    }
    terminate() {}
  }
  const context = { document:{ getElementById:field, createElement:element, createElementNS:element, querySelectorAll:()=>[] },
    localStorage:{ getItem:()=>JSON.stringify({watched}), setItem:(_,v)=>saves.push(v) },
    window:{ addEventListener:(k,f)=>events[k]=f }, history:{ replaceState:(_,__,url)=>{ urls.push(url); location.hash = url.startsWith("#") ? url : ""; } },
    location, Worker, setTimeout, clearTimeout, setInterval() {}, AbortController, Uint8Array,
    fetch:async url=>{
      requests.push(url);
      if (url.endsWith("/tip")) return Response.json({ height:1, hash:derived });
      if (url.endsWith("/blocks")) return Response.json({ blocks:[] });
      const address = new URL(url,"https://example.invalid").pathname.split("/").pop();
      if (cachedZero && !url.endsWith("?fresh=1")) return Response.json({address,balance_atoms:"0",nonce_text:"0"});
      return Response.json({ address,balance_atoms:balance,nonce_text:nonce,...extra },{status});
    } };
  runInNewContext(script,context);
  return {field, requests, urls, saves, location, context, events, derivations:()=>derivations};
}

const settle = () => new Promise(resolve => setImmediate(resolve));
for (const [label, config] of Object.entries({
  funded:{balance:"1"}, staleZero:{balance:"1",cachedZero:true}, pending:{extra:{pending:true}}, registered:{extra:{has_public_key:true}}, spent:{nonce:"9007199254740993"}, loaded:{known:true},
  fragment:{source:"fragment",balance:"1"}, storage:{source:"storage",nonce:"1"}, unavailable:{status:502}, malformed:{nonce:["0"]}
})) {
  test("lookup protects candidate before disclosure: " + label, async () => {
    const p = page(config);
    await settle();
    if (!config.source) {
      p.field("q").value = candidate;
      p.field("lookup").submit({preventDefault(){}});
    }
    await settle();
    assert.equal(p.derivations(),1);
    assert.ok(!p.requests.some(url=>url.includes(candidate)));
    assert.ok(!p.urls.some(url=>url.includes(candidate)));
    assert.ok(!p.saves.some(value=>value.includes(candidate)));
    assert.equal(p.location.hash,"");
    assert.equal(p.field("q").value,"");
    if (!config.source && !config.status && label !== "malformed") assert.ok(JSON.stringify(p.field("result").children).includes(warning));
  });
}

test("inactive derived account permits lookup and watch", async () => {
  const p = page();
  await settle();
  await runInNewContext("go('" + candidate + "')",p.context);
  assert.equal(p.location.hash,"#" + candidate);
  assert.deepEqual(p.requests.filter(url=>url.includes("/account/")), ["/api/v1/account/" + derived + "?fresh=1", "/api/v1/account/" + candidate]);
  const watch = p.field("result").children[0].children.find(e=>e.children?.includes("Watch"));
  await watch.click();
  assert.ok(p.saves.some(v=>v.includes(candidate)));
});

test("forget cancels an in-flight lookup before it can write the URL", async () => {
  const p = page();
  await settle();
  p.field("q").value = candidate;
  const lookup = runInNewContext("go('" + candidate + "')",p.context);
  p.events["wallet-forgotten"]();
  await lookup;
  assert.equal(p.field("q").value,"");
  assert.equal(p.location.hash,"");
  assert.ok(!p.requests.some(url=>url.includes(candidate)));
});

test("both wallet guides explain gateway trust, txid verification and reset replay", () => {
  for (const path of ["./site/wallet/index.html","./DEPLOY.md"]) {
    const guide = readFileSync(new URL(path,import.meta.url),"utf8");
    for (const term of ["Balances", "included", "not authenticated end to end",
      "srn gateway -seed HOST:PORT -seed-id ROOT_ID","127.0.0.1:8090/v1/tx/TXID","srn-localnet-1","replayed"]) {
      assert.ok(guide.includes(term),path + " missing " + term);
    }
  }
});

test("the documented local gateway passes both wallet connection policies", () => {
  const html = readFileSync(new URL("./site/wallet/index.html",import.meta.url),"utf8");
  const headers = readFileSync(new URL("./site/_headers",import.meta.url),"utf8");
  for (const policy of [html,headers]) {
    const sources = policy.match(/connect-src ([^;]+)/)[1].split(/\s+/);
    assert.deepEqual(sources, ["'self'", "http://127.0.0.1:8090"]);
  }
});
