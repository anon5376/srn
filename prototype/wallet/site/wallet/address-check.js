"use strict";
const seedWarning = "This looks like a private key (.seed). Never paste it here. Use 'Load key' in the Send section.";
const knownWallets = new Set();

// A disposable worker cannot replace the loaded sending key.
async function derivedAddress(hex) {
  const worker = new Worker("signer-worker.js");
  try {
    return await new Promise((resolve, reject) => {
      worker.onmessage = ({data}) => /^[0-9a-f]{64}$/.test(data.address) ? resolve(data.address) : reject(Error());
      worker.onerror = reject;
      const seed = Uint8Array.from(hex.match(/../g), b => parseInt(b, 16));
      worker.postMessage({ op:"load", seed }, [seed.buffer]);
    });
  } finally { worker.terminate(); }
}
// Only the derived public address may leave this tab until this check succeeds.
async function checkPublicAddress(candidate, loadedAddress, readFresh) {
  try {
    const derived = await derivedAddress(candidate);
    const known = () => derived === loadedAddress || knownWallets.has(derived);
    if (!known()) {
      const body = await readFresh(derived);
      const decimal = value => typeof value === "string" && /^\d+$/.test(value);
      const nonce = body.nonce_text ?? (Number.isSafeInteger(body.nonce) ? String(body.nonce) : "");
      if (body.address !== derived || !decimal(body.balance_atoms) || !decimal(nonce)) throw Error();
      if (!known() && BigInt(body.balance_atoms) === 0n && BigInt(nonce) === 0n &&
          !body.has_public_key && !body.pending) return true;
    }
    return false;
  } catch {
    throw Error("Could not check this address for a private key. Try again when the gateway is available.");
  }
}
