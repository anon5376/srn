"use strict";
(() => {
  const field = id => document.getElementById(id);
  const message = text => { field("sendMessage").textContent = text; };
  const hex = /^[0-9a-f]{64}$/i;
  let worker, address, quote, rejectCall, receipt, timer;
  const lastBySender = new Map();
  const storageKey = owner => "srn-wallet.unresolved.v1." + owner;
  const storageError = () => Error("Cannot access the saved transfer in this browser. Check browser storage before sending.");
  function locks() {
    if (!globalThis.navigator?.locks?.request) throw Error("Use a current browser with Web Locks to send a transfer.");
    return navigator.locks;
  }
  function withReceipt(owner, work) {
    return locks().request("srn-wallet-receipt:" + owner, () => work(stored(owner)));
  }
  function stored(owner) {
    try {
      const value = localStorage.getItem(storageKey(owner));
      if (value === null) return null;
      const r = JSON.parse(value);
      if (r.owner !== owner || !hex.test(r.id) || typeof r.nonce !== "string" || !/^\d+$/.test(r.nonce) ||
          (r.previous !== undefined && (!Array.isArray(r.previous) || !r.previous.every(id => hex.test(id)))) ||
          typeof r.encoded !== "string" || !r.encoded || !Number.isSafeInteger(r.created) || !Number.isSafeInteger(r.attempts)) throw Error();
      return r;
    } catch { throw storageError(); }
  }
  function persist(r) {
    try {
      const { id, encoded, owner, created, attempts, declined, previous } = r;
      localStorage.setItem(storageKey(owner), JSON.stringify({id, encoded, owner, nonce:String(r.nonce), created, attempts, declined, previous}));
    } catch { throw storageError(); }
  }
  async function retire(r, correction = false) {
    return withReceipt(r.owner, saved => {
      if (correction && !(saved?.id === r.id && saved.declined && saved.attempts === 1 && !saved.previous?.length)) return false;
      if (saved?.id === r.id) {
        try { localStorage.removeItem(storageKey(r.owner)); } catch { throw storageError(); }
      }
      r.done = true;
      return true;
    });
  }
  function restore(owner) {
    const saved = stored(owner);
    let r = lastBySender.get(owner);
    if (saved && saved.id !== r?.id) {
      r = { ...saved, nonce:BigInt(saved.nonce), until:Date.now()+180000,
        notice:"Checking saved transfer…", admission:saved.declined ? "Node rejected transfer." : "Submission unconfirmed." };
      lastBySender.set(owner,r);
    }
    if (saved && r) { r.declined = saved.declined === true; r.attempts = saved.attempts; }
    receipt = r;
    field("receipt").hidden = !r;
    field("replaceTx").hidden = !r?.canReplace;
    if (r) {
      field("sentID").textContent = r.includedID ?? r.id;
      field("txStatus").textContent = r.notice;
      field("retryTx").hidden = !!r.done;
      field("retryTx").disabled = !!r.submitting;
    }
  }
  const coinsText = atoms => {
    const n = BigInt(atoms);
    return (n / 100000000n) + "." + (n % 100000000n).toString().padStart(8, "0");
  };
  const display = atoms => coinsText(atoms) + " LTX";
  async function api(path, body) {
    const response = await fetch("/api/v1/" + path, {
      method: body === undefined ? "GET" : "POST", body,
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      credentials: "omit", redirect: "error", cache: "no-store", signal: AbortSignal.timeout(12000)
    });
    const result = await response.json();
    if (!response.ok) throw Object.assign(Error(result.error || "Gateway request failed."), { status: response.status });
    return result;
  }
  // UI transitions allow one worker operation at a time.
  function call(data, transfer = []) {
    return new Promise((resolve, reject) => {
      rejectCall = reject;
      worker.onmessage = ({ data }) => {
        rejectCall = null;
        data.error ? reject(Error(data.error)) : resolve(data);
      };
      worker.onerror = () => { rejectCall = null; reject(Error("Local signer failed to load.")); };
      worker.postMessage(data, transfer);
    });
  }
  function forget() {
    window.dispatchEvent(new Event("wallet-forgotten"));
    worker?.terminate();
    worker = null;
    rejectCall?.(Error("Key forgotten."));
    rejectCall = null;
    address = quote = receipt = null;
    clearTimeout(timer);
    field("replaceTx").hidden = field("retryTx").hidden = true;
    field("seedHex").value = field("seedFile").value = "";
    field("sender").textContent = field("sendBalance").textContent = "";
    field("funds").hidden = field("confirmation").hidden = field("forgetKey").hidden = true;
    field("transferForm").reset();
    field("transferForm").hidden = false;
    field("reviewTransfer").disabled = field("cancelTransfer").disabled = false;
    field("keyInputs").hidden = false;
    message("Key forgotten.");
  }
  async function account(owner, fresh = false) {
    const result = await api("account/" + owner + (fresh ? "?fresh=1" : ""));
    if (result.address !== owner || typeof result.nonce_text !== "string" || !/^\d+$/.test(result.nonce_text) ||
        typeof result.balance_atoms !== "string" || !/^\d+$/.test(result.balance_atoms)) throw Error("Unexpected account response.");
    if (owner === address) field("sendBalance").textContent = display(result.balance_atoms);
    return result;
  }
  async function refresh() {
    const owner = address;
    if (!owner) return;
    try {
      const acct = await account(owner);
      if (receipt?.owner === owner && !receipt.done && BigInt(acct.nonce_text) > receipt.nonce) await check(receipt);
    }
    catch { if (owner === address) field("sendBalance").textContent = "Unavailable"; }
  }
  field("loadKey").onclick = async () => {
    const file = field("seedFile").files[0];
    let raw = field("seedHex").value.trim();
    if (file ? file.size !== 32 || raw : !hex.test(raw)) {
      message("Choose one 32-byte .seed file or paste 64 hex characters.");
      return;
    }
    field("seedHex").value = field("seedFile").value = "";
    field("keyInputs").hidden = true;
    field("forgetKey").hidden = false;
    message("Loading key locally…");
    let session, seed;
    try {
      worker = session = new Worker("signer-worker.js");
      seed = file ? new Uint8Array(await file.arrayBuffer()) : Uint8Array.from(raw.match(/../g), pair => parseInt(pair, 16));
      raw = "";
      if (worker !== session) return;
      const loaded = await call({ op: "load", seed }, [seed.buffer]);
      if (worker !== session) return;
      address = loaded.address;
      window.dispatchEvent(new CustomEvent("wallet-loaded", {detail:address}));
      clearTimeout(timer);
      restore(address);
      field("sender").textContent = address;
      field("funds").hidden = false;
      field("sendBalance").textContent = "Checking…";
      message("");
      if (receipt && !receipt.done) await check(receipt);
      else await refresh();
    } catch (err) {
      if (!session || worker === session) { forget(); message(err.message); }
    } finally { if (seed?.byteLength) seed.fill(0); }
  };
  field("forgetKey").onclick = forget;
  window.addEventListener("pagehide", forget);
  setInterval(() => { if (!document.hidden) refresh(); }, 15000);

  // Read the original Go JSON without converting its uint64 values to JS numbers.
  // Existing receipts already contain these exact signed bytes.
  function transferTerms(r) {
    const tx = JSON.parse(r.encoded.replace(/("(?:amount|nonce|max_fee)"\s*:\s*)(\d+)(?=\s*[,}])/g, '$1"$2"'));
    if (tx.type !== "transfer" || tx.from !== r.owner || !hex.test(tx.to) || tx.nonce !== String(r.nonce) ||
        !/^\d+$/.test(tx.amount) || !/^\d+$/.test(tx.max_fee)) throw Error("Invalid saved transfer.");
    return tx;
  }
  async function review(replacing) {
    if (!address || quote || field("reviewTransfer").disabled || field("cancelTransfer").disabled) return;
    const session = worker;
    field("reviewTransfer").disabled = true;
    message("Checking balance and fee…");
    try {
      locks();
      restore(address);
      let to, coins, terms;
      if (replacing) {
        if (receipt !== replacing || !receipt.canReplace) throw Error("Check the saved transfer before replacing it.");
        terms = transferTerms(replacing);
        to = terms.to;
        coins = coinsText(terms.amount);
      } else {
        to = field("recipient").value.trim().toLowerCase();
        if (!hex.test(to)) throw Error("Enter the full 64-character recipient address.");
        coins = field("sendAmount").value.trim();
        const safe = await checkPublicAddress(to, address, derived => account(derived, true));
        if (worker !== session) return;
        if (!safe) { field("recipient").value = ""; throw Error(seedWarning); }
      }
      const [tip, acct] = await Promise.all([api("tip"), account(address, true)]);
      if (worker !== session) return;
      if (replacing) {
        if (tip.chain_id !== terms.chain_id || acct.nonce_text !== terms.nonce) throw Error("The saved transfer no longer matches this account.");
      } else if (receipt && (!receipt.done || BigInt(acct.nonce_text) <= receipt.nonce)) {
        await check(receipt, acct);
        if (worker !== session) return;
        if (!receipt.done || (BigInt(acct.nonce_text) <= receipt.nonce && !(receipt.canCorrect && BigInt(acct.nonce_text) === receipt.nonce))) {
          throw Error("Check the previous transfer below before reviewing another payment.");
        }
      }
      const nonce = terms?.nonce ?? acct.nonce_text;
      const next = await call({ op: "quote", to, coins, network: tip.chain_id, nonce,
        hasPublicKey: acct.has_public_key, balance: acct.balance_atoms, baseFee: acct.base_fee_atoms });
      if (worker !== session) return;
      if (terms && (next.to !== terms.to || next.amount !== terms.amount || BigInt(next.fee) <= BigInt(terms.max_fee))) {
        throw Error("Replacement requires the same payment and a higher fee quote.");
      }
      quote = { ...next, nonce:BigInt(nonce), replaces:replacing?.id };
      field("reviewNonce").textContent = nonce;
      field("reviewTo").textContent = quote.to;
      field("reviewAmount").textContent = display(quote.amount);
      field("reviewFee").textContent = display(quote.fee);
      field("reviewTotal").textContent = display(BigInt(quote.amount) + BigInt(quote.fee));
      field("transferForm").hidden = true;
      field("confirmation").hidden = false;
      field("submitTransfer").disabled = false;
      message("");
    } catch (err) { if (session === worker) message(err.message); }
    finally { if (session === worker) field("reviewTransfer").disabled = false; }
  }
  field("transferForm").onsubmit = event => { event.preventDefault(); return review(); };
  field("replaceTx").onclick = () => receipt?.canReplace && review(receipt);
  function cancel() {
    quote = null;
    field("confirmation").hidden = true;
    field("transferForm").hidden = false;
  }
  field("cancelTransfer").onclick = cancel;

  async function transferStatus(r) {
    let pending = false, allAbsent = true;
    for (const id of [r.id, ...(r.previous ?? [])]) {
      // An unavailable lookup cannot hide a confirmed sibling or establish absence.
      const status = await api("tx/" + id).catch(() => null);
      if (status?.txid === id && status.included === true) return status;
      if (status?.txid === id && status.included === false && status.pending === true) pending = true;
      if (status?.txid !== id || status.included !== false || status.pending !== false) allAbsent = false;
    }
    if (!pending && !allAbsent) throw Error("Transaction status unavailable.");
    return {included:false, pending};
  }
  async function check(received, acct, manual = false) {
    if (!received || receipt !== received || received.checking || (received.done && !manual)) return;
    clearTimeout(timer);
    received.checking = true;
    try {
      acct ??= await account(received.owner, true).catch(() => null);
      const status = await transferStatus(received);
      received.canReplace = false;
      if (status.included) {
        received.includedID = status.txid;
        received.notice = "Included in block " + status.height + " · " + status.confirmations + " confirmation(s).";
        received.canCorrect = false;
        await retire(received);
      } else if (received.done) {
        return;
      } else if (!status.pending && acct && BigInt(acct.nonce_text) > received.nonce) {
        received.notice = "Nonce already used. This transfer appears replaced according to the gateway.";
        await retire(received);
      } else {
        const rejected = !received.submitting && received.declined && !status.pending && acct && BigInt(acct.nonce_text) === received.nonce;
        received.canCorrect = !!rejected && await retire(received, true);
        received.canReplace = !!rejected && !received.canCorrect;
        received.notice = status.pending ? "Pending in the node’s mempool." : received.admission + " No inclusion reported yet.";
      }
    } catch (err) { received.canReplace = false; received.notice = err.message; }
    finally { received.checking = false; }
    if (receipt !== received) return;
    field("sentID").textContent = received.includedID ?? received.id;
    field("txStatus").textContent = received.notice;
    field("replaceTx").hidden = !received.canReplace || !address;
    field("retryTx").hidden = received.done || !address;
    if (!received.done && Date.now() < received.until) timer = setTimeout(() => check(received), 12000);
  }
  async function submit(received, approved) {
    if (!received || received.owner !== address || received.done || received.submitting) return;
    const session = worker;
    received.submitting = true;
    field("retryTx").disabled = true;
    try {
      await withReceipt(received.owner, async saved => {
        if (worker !== session) return;
        if (approved) {
          if (saved?.id !== approved.replaces) throw Error("The saved transfer changed. Check its status before sending.");
          if (saved) {
            const acct = await account(saved.owner, true);
            const status = await transferStatus(saved);
            if (!saved.declined || acct.nonce_text !== saved.nonce || String(approved.nonce) !== saved.nonce ||
                status.included || status.pending) throw Error("The previous transfer is no longer eligible for replacement.");
            received.previous = [saved.id, ...(saved.previous ?? [])];
          }
          if (worker !== session) return;
          const signed = await call({ op:"sign", txid:approved.txid });
          if (worker !== session) return;
          if (signed.txid !== approved.txid) throw Error("Unexpected signed transaction.");
          received.encoded = signed.encoded;
        } else if (saved?.id !== received.id || saved.encoded !== received.encoded) {
          throw Error("The saved transfer changed. Check its status before retrying.");
        }
        received.attempts = (saved?.attempts ?? 0) + 1;
        received.canReplace = received.canCorrect = received.declined = false;
        persist(received); // Save before any POST, including a replacement.
        receipt = received;
        lastBySender.set(received.owner, received);
        field("sentID").textContent = received.id;
        field("receipt").hidden = false;
        field("replaceTx").hidden = true;
        field("txStatus").textContent = "Submitting signed transfer…";
        try {
          const ack = await api("submit", received.encoded);
          if (ack.txid !== received.id) throw Error("Unexpected acknowledgement.");
          received.admission = "Accepted by the node.";
        } catch (err) {
          received.admission = err.message || "Submission unacknowledged.";
          received.declined = err.status === 422;
          if (received.declined) persist(received);
        }
      });
    } finally {
      received.submitting = false;
      if (worker === session) field("retryTx").disabled = false;
    }
    if (receipt === received) await check(received);
  }
  field("retryTx").onclick = () => submit(receipt).catch(err => message(err.message));
  field("checkTx").onclick = () => check(receipt, null, true);
  field("submitTransfer").onclick = async () => {
    if (!quote || field("submitTransfer").disabled) return;
    const session = worker, approved = quote;
    quote = null;
    field("submitTransfer").disabled = field("cancelTransfer").disabled = true;
    message("Signing in this tab…");
    try {
      const received = {
        id: approved.txid, owner: address, nonce: approved.nonce,
        created: Date.now(), done: false, attempts: 0, until: Date.now() + 180000, admission: "Submitting.", notice: "Submitting signed transfer…"
      };
      await submit(received, approved);
      if (worker === session) { field("transferForm").reset(); message(""); }
    } catch (err) { if (session === worker) message(err.message); }
    finally {
      if (session === worker) {
        field("cancelTransfer").disabled = false;
        cancel();
      }
    }
  };
})();
