# Deploying the SRN web wallet (srn-wallet.pages.dev)

A free public site on Cloudflare Pages: a home page that explains SRN and the Lattice coin (LTX) with a live supply tracker, and a wallet that checks balances and sends locally signed testnet transfers.

```
browser ──HTTPS──▶ Cloudflare Pages ──HTTP──▶ srn gateway (testnet VM) ──SRN/0.1──▶ chain node
                   static site/  +            129-203-158-81.sslip.io:8880
                   functions/api (reads and signed transfers)
```

Upgrade the gateway first, then publish the matching Pages site and Function. The signer and its matching Go runtime are included in the static output.

## Files

| Path | What it is |
| --- | --- |
| `site/index.html`, `site/style.css`, `site/tracker.js` | Home page: what SRN and LTX are, where coins come from, mining, fees, downloads, safety, and the live tracker (polls `/api/v1/supply` every 10 s) |
| `site/wallet/` | Wallet, send UI, dedicated signing worker, `signer.wasm` and `wasm_exec.js` |
| `site/_headers`, `site/404.html` | Security headers for static files (strict CSP: no inline script or style, `connections to the site and loopback gateways`), and the not-found page |
| `functions/api/[[path]].js` | Pages Function for reads and signed transfers |
| `wrangler.toml` | Pages project `srn-wallet`, output dir `site/`, `GATEWAY_ORIGIN` |

The coin's name appears in two places that must match: `site/wallet/wallet.js` (`const WALLET.coin`) and `prototype/internal/gateway/gateway.go` (`CoinName`, `CoinTicker`). The home page text says "Lattice (LTX)" too.

## The proxy (functions/api)

- Read endpoints accept `GET` on `/api/v1/tip`, `/api/v1/blocks`, `/api/v1/supply`, `/api/v1/network`, `/api/v1/account/<64 hex>`, `/api/v1/name/<srn name>` and `/api/v1/tx/<64 hex>`.
- Only `POST /api/v1/submit` forwards a body. It accepts one signed transfer as `application/json` up to 32 KiB. Submission and transaction status responses bypass the caches. For a repeat spend, the request carries the sender’s public key in `sender_pub` alongside the signed transaction fields.
- Arguments are checked and lower-cased first. Read requests forward only the checked path and send requests add the signed body: fresh account reads add only the canonical `?fresh=1` flag. Client headers, cookies and other query parameters stay at the proxy.
- 8 s upstream timeout. The answer must be JSON and at most 64 KiB, otherwise 502.
- Caching: tip, blocks and supply 5 s, ordinary accounts 10 s (fresh account reads bypass the proxy and gateway caches), names 15 s, "not found" 3 s. Rate limits (429) and gateway errors are not cached. The proxy caches in memory per isolate and in the Cloudflare Cache API, so a busy page costs the gateway about one request per path every few seconds.

Workers refuse `fetch()` to a bare IP address, so the gateway is reached as `129-203-158-81.sslip.io`, a free wildcard DNS name that resolves to the IP. If sslip.io ever fails, change `GATEWAY_ORIGIN` in `wrangler.toml` (for example to `http://129.203.158.81.nip.io:8880`) and deploy again. Port 8880 is one of the HTTP ports Cloudflare proxies.

## Rebuild the signer

From `prototype/`, use the Go version in `go.mod` for both files and Node.js 22 or later for the headless check. Wrangler uploads the committed `site/` directory directly.

```sh
GOOS=js GOARCH=wasm go build -trimpath -buildvcs=false -ldflags="-s -w" -o wallet/site/wallet/signer.wasm ./cmd/srn-wallet-wasm
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" wallet/site/wallet/
node --test wallet/send.test.mjs
```

## Test locally

```sh
cd prototype/wallet
npx wrangler pages dev --port 8788 --ip 127.0.0.1     # uses wrangler.toml; needs no Cloudflare login
curl http://127.0.0.1:8788/api/v1/supply
```

Then open http://127.0.0.1:8788/ and http://127.0.0.1:8788/wallet/.

## Free-plan limits

Pages hosting is free. Each `/api` call is a Function invocation, and the free plan allows 100,000 a day. One tracker tab left open around the clock uses about 8,640 a day (one every 10 s, paused while the tab is hidden), and the wallet uses a few per lookup plus one every 15 s. When the daily limit is reached, `/api` calls fail until the next day; the static pages still load. There is nothing to pay on the free plan.

## Trust caveats

Put these in front of anyone you send the link to; the home page's Safety section says the same.

- **The numbers are one node's word.** The gateway asks one pinned chain node. The supply figures are replayed and checked against that node's own state roots, but the browser gets no proof.
- **The browser leg is classical.** Browser → Cloudflare is ordinary TLS, and Cloudflare → gateway is plain HTTP over the internet. Only gateway → chain node runs over SRN/0.1 (ML-KEM-1024, ML-DSA-65). Someone on the path between Cloudflare and the VM could alter answers.
- **Cloudflare sees every lookup.** Whoever controls the Cloudflare account can also change what the site shows.
- **The gateway port is public.** Anyone can query it directly. Reads and signed submissions share the gateway’s IP rate limiter.
- **Key custody.** A production `srn keygen` seed is 32 binary bytes. Paste accepts its 64 hexadecimal digits. It is also the master for node identities, so use a dedicated testnet wallet seed. Forget key terminates the worker and drops the Wasm heap. The browser, its extensions, and whoever publishes same-origin scripts are trusted while the key is loaded.
- **Receipts.** Save the transaction ID before closing the tab. After a timeout, “Retry same signed transfer” sends the original signed bytes. The browser stores the unresolved signed transfer under its sender address before submitting. Loading that key again checks the transaction status and confirmed nonce. Balances and “included” status are reports from the gateway. The testnet connection is not authenticated end to end because Pages reaches the gateway over plain HTTP. To double-check a transaction, get a trusted node address and root ID independently. Run `srn gateway -seed HOST:PORT -seed-id ROOT_ID` locally, then query `curl http://127.0.0.1:8090/v1/tx/TXID` in another terminal using your saved transaction ID.
- **Resets.** The chain ID `srn-localnet-1` is reused across testnet resets. An old signed transfer can be replayed if the account again has the matching nonce and sufficient balance.
- **Lookups.** Only enter public addresses or names. The wallet checks whether the address derived from a possible seed is known or has visible activity. An unused seed, or activity concealed by the gateway, can pass this check and be disclosed.
- **Testnet coins have no value.**
