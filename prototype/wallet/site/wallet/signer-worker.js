"use strict";
importScripts("wasm_exec.js");
const go = new Go();
const ready = WebAssembly.instantiateStreaming(fetch("signer.wasm"), go.importObject)
  .then(({ instance }) => { go.run(instance); });
self.onmessage = async ({ data }) => {
  try {
    await ready;
    self.postMessage(srnWallet(data));
  } catch {
    self.postMessage({ error: "Could not run the local wallet signer." });
  } finally {
    if (data.seed) data.seed.fill(0);
  }
};
