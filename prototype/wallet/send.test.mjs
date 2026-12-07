// Offline, using the shipped Wasm, worker script, send form handlers and Pages Function.
import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import { onRequest } from "./functions/api/[[path]].js";

const asset = name => readFileSync(new URL("./site/wallet/" + name, import.meta.url));
const sendScript = asset("address-check.js").toString() + "\n" + asset("send.js").toString();
const seedHex = "2a".repeat(32);
const to = "12".repeat(32);
const base = "https://example.invalid";
function proxy(path, method = "GET", body, headers) {
  return onRequest({ request: new Request(base + "/api/" + path, { method, body, headers }),
    params: { path: path.split("?")[0].split("/") }, waitUntil() {}, env: { GATEWAY_ORIGIN: base } });
}

test("proxy refuses other writes, incorrect types and oversized bodies before forwarding", async () => {
  assert.equal((await proxy("v1/tip", "POST")).status, 405);
  assert.equal((await proxy("v1/submit")).status, 405);
  assert.equal((await proxy("v1/submit/extra", "POST")).status, 405);
  assert.equal((await proxy("v1/submit", "POST", "{}")).status, 415);
  assert.equal((await proxy("v1/submit", "POST", "x".repeat(32769), {"Content-Type":"application/json"})).status, 413);
});

test("load, review, sign, retry, replace the fee, confirm and forget through the shipped wallet", async t => {
  const elements = new Map();
  const html = asset("index.html").toString();
  function field(id) {
    assert.ok(html.includes('id="' + id + '"'), "missing control " + id);
    if (!elements.has(id)) elements.set(id, { value:"", textContent:"", files:[], reset() {} });
    return elements.get(id);
  }
  const posted = [];
  let submittedID, terminated = false, statusCalled = false;
  // Exercise the production worker entry, including instantiateStreaming. Its
  // only permitted fetch is the local Wasm file.
  const workerGlobals = {
    Uint8Array, WebAssembly, TextEncoder, TextDecoder, crypto:globalThis.crypto, performance,
    setTimeout, clearTimeout, console,
    fetch: async name => {
      assert.equal(name, "signer.wasm");
      return new Response(asset(name), { headers: { "Content-Type":"application/wasm" } });
    },
  };
  class Worker {
    constructor(script) {
      assert.equal(script,"signer-worker.js");
      const ctx = this.ctx = {...workerGlobals};
      ctx.self = ctx;
      ctx.importScripts = name => runInNewContext(asset(name).toString(),ctx);
      ctx.postMessage = data => this.onmessage({data});
      runInNewContext(asset(script).toString(),ctx);
    }
    postMessage(data, transfer) { this.ctx.onmessage({ data:structuredClone(data, { transfer }) }); }
    terminate() { terminated = true; }
  }
  t.mock.method(globalThis, "fetch", async (url, options) => {
    assert.equal(new URL(url).origin, base);
    assert.ok(!url.includes(seedHex));
    if (url.endsWith("/submit")) {
      posted.push(options.body);
      assert.equal(options.method, "POST");
      assert.equal(options.headers["Content-Type"], "application/json");
      assert.ok(!options.body.includes(seedHex));
      const tx = JSON.parse(options.body);
      assert.equal(tx.type, "transfer");
      assert.equal(tx.to, to);
      assert.equal(tx.from, field("sender").textContent);
      assert.ok(tx.pub && tx.sig);
      assert.match(options.body, /"nonce":9007199254740993/);
      assert.match(options.body, /"amount":9007199254740993/);
      submittedID = field("sentID").textContent;
      assert.match(submittedID, /^[0-9a-f]{64}$/);
      // The Go interop test verifies this exact outbound witness with the
      // native chain code. Preserve 64-bit JSON numbers byte-for-byte.
      if (posted.length === 1 && process.env.SRN_TEST_WASM_RECEIPT) {
        writeFileSync(process.env.SRN_TEST_WASM_RECEIPT,
          '{"txid":"' + submittedID + '","tx":' + options.body + '}', { flag:"wx", mode:0o600 });
      }
      if (posted.length === 1) throw Error("reply lost");
      if (posted.length === 2) return Response.json({error:"fee cap too low"}, {status:422});
      return Response.json({ txid:submittedID });
    }
    assert.equal(options.method, "GET");
    if (url.endsWith("/tip")) return Response.json({ chain_id:"srn-localnet-1" });
    if (url.includes("/account/")) {
      const address = new URL(url).pathname.split("/").pop();
      if (address !== field("sender").textContent) return Response.json({address,balance_atoms:"0",nonce_text:"0"});
      return Response.json({ address,
      balance_atoms:"18446744073709551615", nonce_text:"9007199254740993", base_fee_atoms:posted.length ? "2" : "1", has_public_key:false });
    }
    assert.equal(url, base + "/v1/tx/" + submittedID);
    statusCalled = true;
    return Response.json({ txid:submittedID, included:posted.length === 3, pending:false, height:42, confirmations:2 });
  });
  const page = new EventTarget();
  let forgotten = false;
  page.addEventListener("wallet-forgotten", () => { forgotten = true; });
  runInNewContext(sendScript, {
    document:{ getElementById:field }, window:page, Event, CustomEvent,
    navigator:{locks:lockFixture()}, localStorage:storageFixture(), Worker, Uint8Array, setInterval() {}, setTimeout, clearTimeout, AbortSignal,
    fetch:(url, opts) => proxy(url.replace(/^\/api\//, ""), opts.method, opts.body, opts.headers)
  });
  field("seedHex").value = seedHex;
  await field("loadKey").onclick();
  assert.match(field("sender").textContent, /^[0-9a-f]{64}$/);
  assert.equal(field("seedHex").value, "");
  assert.equal(field("sendBalance").textContent, "184467440737.09551615 LTX");
  field("recipient").value = seedHex;
  await field("transferForm").onsubmit({ preventDefault() {} });
  assert.match(field("sendMessage").textContent,/This looks like a private key/);
  assert.equal(field("reviewTo").textContent,"");
  field("recipient").value = to;
  field("sendAmount").value = "0.000000001";
  await field("transferForm").onsubmit({ preventDefault() {} });
  assert.match(field("sendMessage").textContent,/eight decimal/);
  field("sendAmount").value = "0.00000029";
  await field("transferForm").onsubmit({ preventDefault() {} });
  assert.equal(field("reviewAmount").textContent,"0.00000029 LTX");
  field("cancelTransfer").onclick();
  field("sendAmount").value = "90071992.54740993";
  await field("transferForm").onsubmit({ preventDefault() {} });
  assert.equal(field("reviewTo").textContent,to);
  assert.equal(field("reviewAmount").textContent,"90071992.54740993 LTX");
  assert.equal(posted.length,0);
  await field("submitTransfer").onclick();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(posted.length,1);
  const originalID = submittedID;
  await field("retryTx").onclick();
  assert.equal(posted[1],posted[0]);
  assert.equal(field("replaceTx").hidden,false);
  await field("replaceTx").onclick();
  assert.equal(field("reviewNonce").textContent,"9007199254740993");
  await field("submitTransfer").onclick();
  assert.equal(posted.length,3);
  assert.notEqual(submittedID,originalID);
  assert.ok(JSON.parse(posted[2]).max_fee > JSON.parse(posted[0]).max_fee);
  assert.equal(statusCalled,true);
  assert.match(field("txStatus").textContent,/Included in block 42/);
  field("forgetKey").onclick();
  assert.equal(terminated,true);
  assert.equal(forgotten,true);
  assert.equal(field("sender").textContent,"");
});

for (const outcome of ["included", "replaced", "declined"]) test("signed transfer reconciliation: " + outcome, async () => {
  const elements = new Map(), posts = [], ops = [];
  const field = id => {
    if (!elements.has(id)) elements.set(id, {value:"",textContent:"",files:[],reset() {}});
    return elements.get(id);
  };
  const owner = "34".repeat(32), id = "56".repeat(32);
  let nonce = 9007199254740993n, advanced = false, statusUnavailable = false;
  class Worker {
    postMessage(req) {
      ops.push(req.op);
      const data = req.op === "load" ? {address:Buffer.from(req.seed).toString("hex") === seedHex ? owner : "ba".repeat(32)} : req.op === "quote" ?
        {to,fee:"1",amount:"29",txid:id} : {txid:id,encoded:"signed fixture " + ops.length};
      this.onmessage({data});
    }
    terminate() {}
  }
  runInNewContext(sendScript, {
    document:{getElementById:field},window:new EventTarget(),Event,CustomEvent,Worker,Uint8Array,AbortSignal,navigator:{locks:lockFixture()}, localStorage:storageFixture(),
    setTimeout() {},clearTimeout() {},setInterval() {},
    fetch:async (url,opts)=>{
      if (url.endsWith("/tip")) return Response.json({chain_id:"srn-localnet-1"});
      if (url.endsWith("/account/"+"ba".repeat(32)+"?fresh=1")) return Response.json({address:"ba".repeat(32),balance_atoms:"0",nonce_text:"0"});
      if (url.split("?")[0].endsWith("/account/"+owner)) return Response.json({address:owner,balance_atoms:"10000",
        nonce_text:String(nonce),has_public_key:true,base_fee_atoms:"1"});
      if (url.endsWith("/submit")) {
        posts.push(opts.body);
        if (outcome === "declined") return Response.json({error:"fee cap too low"},{status:422});
        throw Error("reply lost");
      }
      assert.ok(url.endsWith("/tx/"+id));
      if (statusUnavailable) throw Error("offline");
      return Response.json({txid:id,included:advanced && outcome === "included",pending:false,height:22,confirmations:1});
    }
  });
  field("seedHex").value = seedHex;
  await field("loadKey").onclick();
  field("recipient").value = to;
  field("sendAmount").value = "0.00000029";
  const review = () => field("transferForm").onsubmit({preventDefault(){}});
  await review();
  await field("submitTransfer").onclick();
  if (outcome === "declined") await field("checkTx").onclick();
  await review();
  if (outcome === "declined") {
    assert.match(field("txStatus").textContent,/fee cap too low/);
    assert.equal(ops.filter(x=>x==="quote").length,2,"definitive rejection prevented a corrected quote");
    return;
  }
  assert.equal(ops.filter(x=>x==="quote").length,1,"pending nonce was quoted again");
  await field("retryTx").onclick();
  assert.equal(posts.length,2);
  assert.equal(posts[0],posts[1]);
  assert.equal(ops.filter(x=>x==="sign").length,1);
  nonce++; advanced = true; statusUnavailable = true;
  await review();
  assert.equal(ops.filter(x=>x==="quote").length,1,"signed again with unknown status");
  statusUnavailable = false;
  await field("checkTx").onclick();
  assert.match(field("txStatus").textContent,outcome === "included" ? /Included in block 22/ : /replaced/i);
  assert.equal(field("retryTx").hidden,true);
  await review();
  assert.equal(ops.filter(x=>x==="quote").length,2);
});

test("tx status is read fresh when reconciling a nonce change", async t => {
  const id = "ab".repeat(32);
  let reads = 0;
  t.mock.method(globalThis, "fetch", async () => Response.json({ txid:id, included:++reads === 2 }));
  for (const expected of [false, true]) {
    const response = await proxy("v1/tx/" + id);
    assert.equal((await response.json()).included,expected);
    assert.equal(response.headers.get("Cache-Control"),"no-store");
  }
});

test("fresh account reads bypass the Pages caches and request fresh upstream data", async t => {
  const path = "v1/account/" + "cd".repeat(32);
  let balance = "0", reads = 0, cacheReads = 0, cachedResponse;
  const original = Object.getOwnPropertyDescriptor(globalThis,"caches");
  Object.defineProperty(globalThis,"caches",{configurable:true,value:{default:{
    match:async () => { cacheReads++; return cachedResponse?.clone(); },
    put:async (_,response) => { cachedResponse = response; }
  }}});
  t.after(() => {
    if (original) Object.defineProperty(globalThis,"caches",original);
    else delete globalThis.caches;
  });
  t.mock.method(globalThis,"fetch",async (url,opts) => {
    reads++;
    if (reads > 1) {
      assert.equal(url,base + "/" + path + "?fresh=1");
      assert.equal(opts.cache,"no-store");
    }
    return Response.json({balance_atoms:balance});
  });
  assert.equal((await (await proxy(path)).json()).balance_atoms,"0");
  balance = "1";
  assert.equal((await (await proxy(path)).json()).balance_atoms,"0");
  const fresh = await proxy(path + "?fresh=1&discard=yes");
  assert.equal((await fresh.json()).balance_atoms,"1");
  assert.equal(fresh.headers.get("Cache-Control"),"no-store");
  assert.equal(cacheReads,1,"fresh read contacted the edge cache");
  assert.equal((await cachedResponse.json()).balance_atoms,"0","fresh read wrote to the edge cache");
});

function storageFixture() {
  const items = new Map();
  return {items, getItem:k=>items.get(k) ?? null, setItem:(k,v)=>items.set(k,v), removeItem:k=>items.delete(k)};
}

function lockFixture() {
  const queues = new Map(), active = new Set();
  return {active, request(name, work) {
    const next = (queues.get(name) ?? Promise.resolve()).then(async () => {
      active.add(name);
      try { return await work(); } finally { active.delete(name); }
    });
    queues.set(name, next.catch(() => {}));
    return next;
  }};
}

function walletFixture(storage, chain, locks = lockFixture(), id = "56".repeat(32)) {
  const elements = new Map(), ops = [], requests = [];
  const owner = "34".repeat(32), derived = "43".repeat(32);
  let quoted;
  const quotes = [];
  const field = key => {
    if (!elements.has(key)) elements.set(key,{value:"",files:[],textContent:"",reset(){}});
    return elements.get(key);
  };
  class Worker {
    postMessage(req) {
      ops.push(req.op);
      let result;
      if (req.op === "load") result = {address:Buffer.from(req.seed).toString("hex") === seedHex ? owner : derived};
      else if (req.op === "quote") {
        quotes.push(req);
        const [whole, fraction = ""] = req.coins.split(".");
        const amount = BigInt(whole) * 100000000n + BigInt(fraction.padEnd(8, "0"));
        quoted = {to:req.to, amount:String(amount), fee:req.baseFee, txid:req.baseFee === "1" ? id : "78".repeat(32)};
        result = quoted;
      } else {
        assert.equal(req.txid, quoted.txid);
        result = {txid:req.txid, encoded:`{"chain_id":"srn-test","type":"transfer","from":"${owner}","to":"${quoted.to}","nonce":${quotes.at(-1).nonce},"amount":${quoted.amount},"max_fee":${quoted.fee}}`};
      }
      this.onmessage({data:result});
    }
    terminate() {}
  }
  const ctx = {document:{getElementById:field},window:new EventTarget(),Event,CustomEvent,Worker,Uint8Array,AbortSignal,
    navigator:{locks}, localStorage:storage, setTimeout(){},clearTimeout(){},setInterval(){},
    fetch:async (url,opts)=>{
      requests.push(url);
      const {pathname,search} = new URL(url,base);
      if (pathname.endsWith("/tip")) return Response.json({chain_id:"srn-test"});
      if (pathname.includes("/account/")) {
        const address = pathname.split("/").pop();
        return Response.json({address,balance_atoms:address === owner ? "18446744073709551615" : search === "?fresh=1" ? chain.balance : "0",
          nonce_text:address === owner ? chain.nonce : "0",has_public_key:false,base_fee_atoms:chain.fee ?? "1"});
      }
      if (pathname.endsWith("/submit")) {
        chain.posts.push(opts.body);
        if (chain.lost) throw Error("reply lost");
        return chain.reject ? Response.json({error:"declined"},{status:422}) : Response.json({txid:quoted?.txid ?? id});
      }
      const txid = pathname.split("/").pop();
      assert.ok(pathname.endsWith("/tx/" + txid));
      return Response.json({txid,included:chain.includedID ? chain.includedID === txid : chain.included,pending:chain.pending,height:9,confirmations:1});
    }};
  runInNewContext(sendScript,ctx);
  return {field,owner,derived,id,ops,requests,quotes,
    async load() { field("seedHex").value = seedHex; await field("loadKey").onclick(); },
    async review(recipient=to, coins="0.00000029") { field("recipient").value = recipient; field("sendAmount").value = coins;
      await field("transferForm").onsubmit({preventDefault(){}}); }};
}

for (const own of [true,false]) test("recipient refuses " + (own ? "the loaded seed" : "a seed with a newly funded account"), async () => {
  const w = walletFixture(storageFixture(),{balance:own ? "0" : "1", nonce:"0"});
  await w.load();
  await w.review(own ? seedHex : to);
  assert.match(w.field("sendMessage").textContent,/This looks like a private key/);
  assert.ok(!w.ops.includes("quote"));
  assert.ok(!w.requests.some(url=>url.includes(own ? seedHex : to)));
  if (!own) assert.ok(w.requests.some(url=>url.endsWith(w.derived+"?fresh=1")));
});

for (const end of ["included","replaced","declined"]) test("reload reconciles and retires a signed receipt: " + end, async () => {
  const storage = storageFixture(), chain = {balance:"0",nonce:"7",pending:true,included:false,posts:[],reject:end==="declined"};
  const first = walletFixture(storage,chain);
  await first.load(); await first.review(); await first.field("submitTransfer").onclick();
  const saved = [...storage.items.entries()];
  assert.equal(saved.length,1);
  const record = JSON.parse(saved[0][1]);
  assert.equal(record.nonce,chain.nonce);
  assert.equal(record.owner,first.owner);
  assert.ok(Number.isSafeInteger(record.created) && record.created > 0);
  assert.ok(saved[0][0].includes(first.owner));
  assert.ok(record.encoded === chain.posts[0] && saved[0][1].includes(first.id) && !saved[0][1].includes(seedHex));
  const next = walletFixture(storage,chain);
  await next.load();
  assert.ok(next.requests.some(url=>url.includes("/tx/"+first.id)));
  assert.ok(next.requests.some(url=>url.endsWith(first.owner+"?fresh=1")));
  await next.review();
  assert.ok(!next.ops.includes("quote"));
  assert.equal(next.field("retryTx").hidden,false);
  if (end !== "declined") {
    await next.field("retryTx").onclick();
    assert.deepEqual(chain.posts, [record.encoded,record.encoded]);
    assert.ok(!next.ops.includes("sign"));
    chain.nonce="8";
  }
  chain.pending=false; chain.included=end==="included";
  await next.review();
  assert.ok(next.ops.includes("quote"));
  assert.equal(storage.items.size,0);
});

test("storage write failure prevents the first submission", async () => {
  const storage = storageFixture(), chain = {nonce:"0",balance:"0",posts:[]};
  const w = walletFixture(storage,chain);
  await w.load(); await w.review();
  storage.setItem = () => { throw Error("quota exceeded"); };
  await w.field("submitTransfer").onclick();
  assert.match(w.field("sendMessage").textContent,/browser storage/);
  assert.deepEqual(chain.posts,[]);
});

test("a receipt saved after key load blocks the next quote", async () => {
  const storage = storageFixture(), chain = {nonce:"0",balance:"0",posts:[],pending:true,included:false};
  const earlier = walletFixture(storage,chain), later = walletFixture(storage,chain);
  await earlier.load(); await later.load();
  await later.review(); await later.field("submitTransfer").onclick();
  await earlier.review();
  assert.ok(!earlier.ops.includes("quote"));
  assert.equal(earlier.field("retryTx").hidden,false);
});

test("two tabs sign and persist only the winner under the sender lock", async () => {
  const storage = storageFixture(), locks = lockFixture();
  const chain = {nonce:"7",balance:"0",posts:[],pending:false,included:false};
  const tabs = [walletFixture(storage,chain,locks), walletFixture(storage,chain,locks,"89".repeat(32))];
  const key = "srn-wallet-receipt:" + tabs[0].owner, writes = [];
  for (const method of ["setItem","removeItem"]) {
    const original = storage[method];
    storage[method] = (...args) => { writes.push([method,locks.active.has(key)]); original(...args); };
  }
  await Promise.all(tabs.map(t => t.load()));
  await Promise.all(tabs.map((t,i) => t.review(i ? "ab".repeat(32) : to)));
  await Promise.all(tabs.map(t => t.field("submitTransfer").onclick()));
  assert.equal(tabs.flatMap(t=>t.ops).filter(op=>op === "sign").length,1);
  assert.equal(chain.posts.length,1);
  const saved = JSON.parse([...storage.items.values()][0]);
  const winner = tabs.find(t=>t.id === saved.id);
  assert.equal(saved.encoded,chain.posts[0]);
  chain.included = true;
  await winner.field("checkTx").onclick();
  assert.equal(storage.items.size,0);
  assert.deepEqual(writes,[["setItem",true],["removeItem",true]]);
});

test("without Web Locks the wallet refuses to sign or submit", async () => {
  const chain = {nonce:"0",balance:"0",posts:[]};
  const tab = walletFixture(storageFixture(),chain,null);
  await tab.load(); await tab.review(); await tab.field("submitTransfer").onclick();
  assert.match(tab.field("sendMessage").textContent,/current browser/i);
  assert.ok(!tab.ops.includes("sign"));
  assert.equal(chain.posts.length,0);
});

for (const winner of ["original","replacement","nonce changed before signing"]) test("fee recovery: " + winner, async () => {
  const storage = storageFixture(), chain = {nonce:"9007199254740993",balance:"0",posts:[],pending:false,included:false,lost:true};
  const first = walletFixture(storage,chain);
  await first.load(); await first.review(to,"90071992.54740993");
  await first.field("submitTransfer").onclick();
  const original = chain.posts[0];
  chain.lost = false; chain.reject = true; chain.fee = "2";
  await first.field("retryTx").onclick();
  assert.equal(chain.posts[1],original);
  const tab = walletFixture(storage,chain);
  await tab.load();
  assert.equal(tab.field("replaceTx").hidden,false);
  await tab.review("ab".repeat(32));
  assert.equal(tab.quotes.length,0);
  chain.fee = "1";
  await tab.field("replaceTx").onclick();
  assert.match(tab.field("sendMessage").textContent,/higher fee/);
  assert.ok(!tab.ops.includes("sign"));
  chain.fee = "2";
  await tab.field("replaceTx").onclick();
  assert.equal(tab.quotes.at(-1).nonce,chain.nonce);
  assert.equal(tab.field("reviewTo").textContent,to);
  assert.equal(tab.field("reviewAmount").textContent,"90071992.54740993 LTX");
  assert.equal(tab.field("reviewFee").textContent,"0.00000002 LTX");
  assert.equal(tab.field("transferForm").hidden,true);
  if (winner === "nonce changed before signing") chain.nonce = "9007199254740994";
  chain.reject = false;
  await tab.field("submitTransfer").onclick();
  if (winner === "nonce changed before signing") {
    assert.ok(!tab.ops.includes("sign"));
    assert.equal(chain.posts.length,2);
    return;
  }
  assert.equal(chain.posts[2],original.replace('"max_fee":1','"max_fee":2'));
  const saved = JSON.parse([...storage.items.values()][0]);
  assert.notEqual(saved.id,first.id);
  assert.ok(JSON.stringify(saved).includes(first.id));
  const next = walletFixture(storage,chain);
  await next.load();
  chain.includedID = winner === "original" ? first.id : saved.id;
  if (winner === "original") {
    await first.field("checkTx").onclick();
    assert.equal(JSON.parse([...storage.items.values()][0]).id,saved.id,"stale tab retired the replacement");
  }
  await next.field("checkTx").onclick();
  assert.match(next.field("txStatus").textContent,/Included in block 9/);
  assert.equal(next.field("sentID").textContent,chain.includedID);
  assert.equal(storage.items.size,0);
});
