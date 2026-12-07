# Loopback browser bridge authentication, version 1

Open one TCP connection to the launched bridge's loopback port for each HTTP exchange. For each child, generate 32 random bytes and encode them as 64 lowercase hex characters. Use the UTF-8 bytes of the resulting **token text** as the HMAC key. Windows launches `srn proxy -token-stdin -parent-stdin`, writes that text and one LF to the private stdin pipe, flushes, and keeps the pipe open. Closing it ends the child. Existing launchers may supply the token through `SRN_BRIDGE_TOKEN`.

## Authenticate the socket

The listener allows 10 seconds from accept through protocol selection and all three handshake frames, or through the legacy HTTP authentication headers. At 64 pending sockets, the next arrival evicts the oldest pending socket. Successful authentication releases the slot immediately. After a successful SRNAUTH handshake the exchange has one 95-second deadline, including resolution, dialing and forwarding.

All wire lines use ASCII, single spaces and a final CRLF. C and S are the client and server nonces. Generate each independently from 16 random bytes for every connection and encode it as exactly 32 lowercase hex characters. MAC means HMAC-SHA256. Derived keys are raw 32-byte values. Other MAC inputs below concatenate the indicated ASCII strings with no separators or line endings. Hex always means lowercase hex.

    Kc = MAC(token, "srn-bridge client v1")
    Ks = MAC(token, "srn-bridge server v1")

    client -> bridge   SRNAUTH1 C\r\n
    bridge -> client   SRNAUTH2 S hex(MAC(Ks, "s" || C || S))\r\n
    client -> bridge   SRNAUTH3 hex(MAC(Kc, "c" || S || C))\r\n
    client -> bridge   one HTTP/1.1 request on the same socket

Check the complete second-line syntax and compare the server MAC in constant time before writing the third line or any HTTP bytes. The bridge reads exactly the final authentication line and checks it in constant time before reading the HTTP request. Close on malformed input, failed proof or timeout. Never retry in legacy mode. Use separate authenticated connections for a first-use HEAD probe and its subsequent upload. Never replay an upload after connection loss.

## Verify the response

The bridge removes transfer framing and preserves content coding. Each final HTTP response on the authenticated path carries two ordinary headers. A response with body bytes carries Content-Length. HEAD, 204 and 304 use the digest of zero bytes even when the headers give a representation length.

    D = hex(SHA256(transmitted body bytes))
    P = hex(MAC(Ks, "r" || S || C || status || peer || name || D))
    Srn-Bridge-Digest: D
    Srn-Bridge-Proof: P

Use exactly three decimal digits for status. The peer is the 52-character lowercase base32 value of Srn-Verified-Peer. The name is the exact ASCII value of Srn-Verified-Name, or the empty string if absent. A verified raw-ID response omits the name. A bridge-local response, including a resolution failure, omits both identity headers and signs two empty fields. A pin mismatch returns a signed 412 with the actual authenticated identity and an empty body. An origin HTTP error carries its verified identity just like a successful origin response.

Require exactly one digest and proof. Reject duplicate identity fields. Before allocating a body, check each field's syntax, verify P in constant time, and match the claimed identity to the requested target. For a named target, compare the authenticated peer with the saved pin. Enforce a 64 MiB per-body limit and verify the actual bytes against D before handing anything to the renderer. Present bridge-local failures in browser chrome or a local error page, without a verified site identity.

The MAC covers the body, status, peer and name. Other HTTP headers are received over the authenticated socket and have no independent MAC. The handshake protects against a process taking over the port. It provides neither loopback encryption nor protection against a transparent on-path relay.

## Built-in wallet

Both browser apps bundle the page at `srn://wallet.self/`. Its top-level document can ask browser code to read the tip, look up one address or name, and manage a local list of public addresses. The browser validates each request and constructs one of these bodyless bridge requests.

    GET /.srn/chain/tip
    GET /.srn/chain/account/<64-hex-address>
    GET /.srn/chain/name/<valid-SRN-name>

The proxy accepts these requests only on authenticated loopback connections, including the legacy token path. Each route returns the corresponding gateway JSON from the configured pinned chain node. Name records use the bridge's configured resolver. SRNAUTH signs the response as bridge-local with empty peer and name fields. Network documents use the ordinary identity-prefixed bridge paths.

### Native transfer control

The browser opts in at child startup with `-wallet-keys` (an absolute local directory) and `-wallet-max` (a positive LTX limit, including the maximum miner fee). The native settings default to the friend-kit keys folder and 10 LTX. Site redirects and links into the wallet are blocked. Loading the bundled page makes no balance, directory or path lookup until the user acts.

Only SRNAUTH on loopback accepts these JSON POSTs. The bridge rejects browser-originated headers and bodies over 2 KiB. At most eight local wallet operations run at once. Closing the requesting document cancels its pending network work.

    /.srn/wallet/list     {}
    /.srn/wallet/quote    {"from":"<address>","to":"<address>","atoms":"<positive decimal integer>"}
    /.srn/wallet/send     {"id":"<quote id>","confirm":"<native proof>"}
    /.srn/wallet/status   {"id":"<transaction id>"}

A quote binds the sender, recipient, amount, fee ceiling, nonce and chain. The child generates a random 32-byte quote ID. One quote per child survives for up to two minutes. A newer quote supersedes it. Native code checks the quoted addresses, amount and arithmetic, then displays them in a browser-owned dialog with Cancel as the default.

After the Send button is chosen, native code computes lowercase hex HMAC-SHA256 over the ASCII string `srn-wallet-confirm-v1 ` followed by the lowercase hex quote ID, keyed by the UTF-8 bridge token text. The page receives neither the proof nor the quote ID. The child validates and consumes the quote before signing or submitting. A changed nonce, increased fee or insufficient funds requires a new review. The signed transaction caps its fee at the approved value. The quote includes the transaction ID computed from the fee-capped signing bytes. Native code can return it for a status query even if the bridge loses the submission response. Status is the pinned node's view of inclusion.

## Legacy HTTP

The proxy requires a configured token of at least 32 hexadecimal characters. Only exactly 64 lowercase hexadecimal characters enable SRNAUTH. Other accepted tokens select legacy-only mode and produce a startup warning. The explicit local diagnostic flag still permits an empty token.

The same listener accepts ordinary HTTP with the legacy Srn-Bridge-Token header or proxy Basic password. Legacy requests retain streaming responses. The obsolete Srn-Bridge-Nonce and Srn-Bridge-Auth headers grant no access. An authenticated client always selects the handshake before writing HTTP.

## Interoperability vector

For this public test vector the token text is 64 ASCII zeroes. The status is 200, the peer is xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a, the name is post and the body is the two ASCII bytes ok.

    SRNAUTH1 000102030405060708090a0b0c0d0e0f
    SRNAUTH2 101112131415161718191a1b1c1d1e1f 67f5106201dde9093a7c4fe73c15634073da4945e4a7500355429e8938b8f6f2
    SRNAUTH3 6b6c3864df499744858428ba371dc2a318ddaa9df6984f330c59392d613f7b9b
    Srn-Bridge-Digest: 2689367b205c16ce32ed4200942b8b8b1e262dfc70d9bc9fbc77c49699a4f1df
    Srn-Bridge-Proof: 7a74c9a7c554738eb0b0718b7aef9fb7af7861fd35424c407eee5519914f6401
