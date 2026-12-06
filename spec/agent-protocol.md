# SRN agent protocol (SRN-AP) v0.1, draft

Status: **DESIGN DRAFT**. Nothing in this document is implemented. It specifies a message layer for AI agents that runs inside SRN/0.1 sessions (spec/protocol-v0.1.md), next to srn:// HTTP, and pays through the existing hash-chain channels (§8 there).

**Council decisions applied (2026-12-06).** The four COUNCIL questions C1–C4 were answered in research/agent-protocol-council.md. This draft applies them, together with three Astra results: astra/A8-pq-delegation.md (delegation profile), astra/A8-stb.md (envelope signing range) and astra/A8-payment-safety.md (the §5.2 credit rule). Every section a decision changed carries a marker such as "(council C2)" or "(A8 STB)".

**Labels.** As in spec/protocol-v0.1.md, plus: **DESIGN** (specified here, not built), **ESTIMATE** (arithmetic from published parameter sizes, not measured), **COUNCIL** (a problem that needed new math or a new construction and went to the three-family council). Sources: `[S]` = verified in survey/prior-art.md; `[GK]` = general knowledge, not re-checked in this repo; `[U]` = uncertain, check before relying on it. Outside facts that the council report marks as untestable here keep the `[GK]` or `[U]` tag below.

---

## 0. Why a new layer, in one paragraph

Today an SRN agent call is newline-delimited JSON `{id, op, body}` (`netx.ServeRPC`), one fixed price per call, one signed response, and a schema written as inline JSON Schema in the card (`agent/service.go`, `agent/schema.go`). That works for the demo but it cannot quote a price before work starts, stream a long result while paying per piece, stop paying the instant the caller cancels, let one agent hand a bounded budget and a narrowed permission to another, deliver to an agent that is offline, or give a third party a result it can verify and cite. HTTP/HTML cannot either: it has no payment, no identity beyond the WebPKI, no typed results, and its streaming has no price attached. SRN-AP adds those things and nothing else. Identity, confidentiality, discovery and settlement stay where they are.

What it is, in eight lines:
1. Every message is a typed **envelope** in one canonical binary encoding (STB, §2), with the signature over the exact bytes.
2. A conversation is **intent → quote → accept → chunks (each paid) → end**, with cancel at any point (§4).
3. Payment is the existing cumulative hash-chain token; the provider streams only while it is paid up to a small credit window, so cancel = stop paying (§5).
4. Every payload has a **schema id** = hash of its schema; cards list them; peers negotiate by id (§6).
5. Embeddings, tool calls and large blobs are built-in types; blobs are Merkle objects anyone can cache and resume (§7).
6. Every result ends in a signed **provenance record** tied to the producer's session key and model attestation, and can cite other signed results (§8). It proves attribution only; execution stays unverified (council C4).
7. **Delegation** passes narrowed authority (capability tokens) and capped money (hash-chain preimages) separately (§9).
8. Relays keep **mailboxes** for offline agents (§10).

## 1. Layering and coexistence with srn:// HTTP

```
 agent code  ── policy (budgets, caps, schema checks) ── model (proposes only)
 SRN-AP      ── envelopes, conversations, metering, provenance, delegation
 SRN/0.1     ── pinned PQ handshake, AES-256-GCM records (64 KiB), relay circuits
 chain       ── channel open / claim / refund
```

**Same server id, same handshake, protocol chosen after it.** A server root id serves HTTP and SRN-AP on one listener.
- After the SRN/0.1 handshake the client sends one JSON RPC op, as today: `web.open` turns the session into an HTTP/1.1 stream (spec §5b, unchanged); `ap.open{versions:[1], max_frame}` turns it into an SRN-AP frame stream. Both use the existing `netx.Hijack`. The server replies with the chosen version. A session is one or the other, never both; open two sessions if needed.
- The existing `svc.hello / svc.call / svc.close` JSON path stays until stage 2 so the current demo keeps passing.
- **Card v2** (one card per server id) keeps today's fields and adds `ap: {versions, offers[], mailbox?, standing_offers[]}` (§6.3). Card v2 is signed over its STB encoding. Today's card is signed over Go's `json.Marshal` output (`ident.AgentCard.tbs`), which is implementation-defined: a verifier in another language must reproduce Go's JSON byte for byte. Fixing that is part of stage 0.
- **Names.** The names contract already reserves "capabilities/schema ids" and "optional mailbox" in a name record (prototype/NAMES-CONTRACT.md). The record carries the hash of the card's `ap.offers` list and the mailbox pointer, so `notes.alice` resolves for humans (HTTP) and agents (SRN-AP) alike.
- **Discovery for HTTP tools.** A server may also answer `GET /.well-known/srn-agent` over srn:// with the JSON projection of its card (§2.6). This is a convenience; the DHT card is authoritative.
- **Sites for agents (implemented, protocol §5b.1).** `srn web` serves every HTML page as Markdown (`Accept: text/markdown` or `?format=md`) or plain text, publishes `GET /.well-known/agent.json` (pages with their Markdown URLs, an `index` opt-out for search engines, and `services`: the `.svc` endpoints and schema ids this server offers over SRN-AP), and signs every response (`Srn-Content-Sig`, ML-DSA-65 session key, ~4.7 KB per response). An agent reading a site over HTTP can keep that signature as provenance for what the site said, in the spirit of §8.
- **Relays** see only ciphertext in an end-to-end circuit, as today. One change: the relay meter's fixed per-response downstream budget (16 KiB, `MaxResponseBytes`) becomes the quote's `max_bytes` (§5.4).

**Frames.** Inside an `ap.open` session each SRN record carries one or more frames:

```
frame = kind (1 byte) ‖ conv (uvarint, session-local conversation number) ‖ len (uvarint) ‖ body (len bytes)
```

A frame never spans records, so a frame body is ≤ 64 KiB − header. Anything bigger is a blob (§7.3).

## 2. Encoding: STB (SRN typed binary)

### 2.1 Choice and reasons

STB is a strict tag-length-value encoding with one valid byte string per value. It extends the encoding SRN already signs everything with (`E(f1,…,fn)`, 4-byte lengths, spec §0) by adding numbered, optional, extensible fields.

| option | canonical bytes for signing | Go stdlib only | extensible | verdict |
|---|---|---|---|---|
| JSON + JCS (RFC 8785), as A2A cards use `[S]` | yes with JCS, but floats and Unicode need care; binary must be base64 (a 3,309 B signature grows to 4,412 B) | encoding/json yes, JCS no | yes | keep only as the model-facing projection (§2.6) |
| Protocol Buffers | no: the format does not promise one serialization per message `[GK]` | no (codegen + module) | yes | rejected |
| Deterministic CBOR (RFC 8949 §4.2) | yes, as a profile `[GK]` | no; needs a module or a hand-written subset | yes | the closest standard alternative; a hand-written strict subset would be about as much code as STB, and the general model (arbitrary map keys, tags, three float widths, indefinite lengths) is attack surface we would then forbid |
| Cap'n Proto | has a canonical form for signing `[U]`; zero-copy reads | no | yes | rejected: pointer/segment format is a large decoder attack surface for untrusted peers, and needs a dependency |
| SRN `E(…)` as is | yes | yes | no: positional, fixed field count | kept for hash/KDF inputs; too rigid for messages |
| **STB (this spec)** | **yes, by construction** | **yes** (`encoding/binary`, `math`, `unicode/utf8`, `crypto/sha3`) | **yes**, Lightning-style even/odd rule `[GK]` | **chosen** |

The even/odd rule and strictly increasing tags are borrowed from Lightning's BOLT #1 TLV streams `[GK]`.

### 2.2 Rules

- A **struct** is a sequence of fields `tag ‖ len ‖ value`, where `tag` and `len` are unsigned LEB128 varints (Go `binary.AppendUvarint`).
- Tags are **strictly increasing**. No duplicates. An absent optional field is omitted; there is no null.
- Varints must be **minimal**. Go's `binary.Uvarint` accepts over-long forms (checked: `0x80 0x00` decodes to 0 using 2 bytes), so the decoder re-encodes each varint and compares lengths.
- **Unknown tags:** even = must understand, reject the message; odd = may ignore. The ignored bytes are still covered by the signature.
- **Integers** are fixed width big-endian as the schema says (`u8/u16/u32/u64`, `i64` two's complement). **Floats** are IEEE 754 big-endian (`f16/bf16/f32/f64`); NaN and −0 are rejected.
- **Strings** are UTF-8, checked with `utf8.Valid`; no normalization (bytes compare). **Bool** is one byte, 0 or 1. **Bytes** are raw.
- **Lists** are `count (uvarint) ‖ elements`, each element `len ‖ value`, except **packed numeric lists** (embeddings), which are `count ‖ fixed-width values`.
- **No maps.** A map is a list of structs sorted by key, unique keys, enforced by the decoder.
- **Limits are part of the type.** Every string, bytes and list type in a schema carries a maximum (§6.1). Nesting depth ≤ 16. The decoder never allocates more than the bytes remaining in the frame.
- Decoders reject trailing bytes, truncation, wrong lengths and out-of-order tags.

### 2.3 Hashes and signatures

- `H(label, x)` and the session signature are as in spec §0/§2: `Sig_session(purpose, msg)` = ML-DSA-65 over `E("SRN-SessSig", purpose, msg)` (`ident.Session.Sign`).
- An envelope's **message id** = `H("SRN-AP-Msg-v1", envelope bytes without the signature fields)`. The id excludes the signature, like txids (spec §7), so signature bytes never key anything.

### 2.4 Envelope

| tag | field | type | notes |
|---|---|---|---|
| 0 | version | u8 | 1 |
| 2 | kind | u8 | §3 |
| 4 | from | 32 B | sender root id |
| 6 | to | 32 B | recipient root id |
| 8 | conv_id | 16 B | random, chosen by the initiator |
| 10 | msg_seq | u64 | per sender per conversation, starts at 1, strictly increasing |
| 12 | created | u64 | Unix ms |
| 14 | deadline | u64 | Unix ms; after it, the recipient must not act and the payer stops paying |
| 16 | in_reply_to | 32 B | message id, optional |
| 18 | parent_conv | 16 B | optional: the conversation this one serves (call trees, cascading cancel, §5.6) |
| 20 | schema_id | 32 B | schema of `body` (§6) |
| 22 | body | bytes | STB under `schema_id` |
| 24 | budget | struct | `{max_total u64 (base units), max_per_chunk u64?}` (on INTENT/ACCEPT) |
| 26 | cap | bytes | capability token (§9), or a 32 B reference to one already presented in this session. Reserved until stage 3: a stage 1 receiver rejects an envelope that carries it (council C1) |
| 28 | pay | struct | hash-chain token `{cid, base, depth, preimage, checkpoint_ref?}` (§5) |
| 30 | cert_ref | 32 B | hash of the sender's SessionCert |
| 32 | attest_ref | 32 B | digest of the sender's ModelAttestation (spec §2), if the sender is a model agent |
| 120 | sig_suite | u16 | 0x0101 (SIG-SESSION) in v1 |
| 122 | sig | bytes | `Sig_session("SRN-AP-Env-v1", bytes of tags 0..119)` |

Odd tags 1–119 are free for ignorable extensions; even tags need a version bump.

**Signed range (A8 STB).** The signature covers tags 0–119. Above that range an envelope carries exactly two fields: `sig_suite` at 120 and `sig` at 122. A receiver rejects every other tag above 119, odd ones included, because an ignorable odd tag there would sit outside the signature. The receiver pins the expected suite from its own policy, verifies the signature over the exact retained bytes of tags 0–119, and computes the message id (§2.3) over those same bytes, so the id excludes exactly tags 120 and 122. An ignored odd tag inside 0–119 stays in the signed bytes and in the message id; forwarding, deduplication and verification keep the full signed bytes. An odd extension must be safe to ignore: anything that constrains authorization or payment needs an even tag or a new schema id.

A checkpoint, when the channel has one, is an 11 KB hybrid-signed object (spec §8). It is sent once per session as its own frame and referenced by hash in later tokens.

### 2.5 Sizes (ESTIMATE)

- Envelope header without body and signature: about 300 B.
- Signature: 3,309 B (measured, spec §1). A signed envelope with a small body is about 3.6 KB.
- Payment token without checkpoint: about 90 B.

So a signature costs about 10× the rest of a small message. That is why chunks and payments are not signed one by one (§4.2) and why high-rate calls use batch provenance (§8.3).

### 2.6 JSON projection (model-facing only)

Models read and write JSON, not STB. Each schema has one deterministic JSON projection: field names as keys, bytes as base64url, packed lists as arrays, u64 as a decimal string. Code converts model JSON to STB under the schema and validates it before anything is signed or sent; the model never produces wire bytes. The projection of a schema to JSON Schema replaces today's hand-written `ParamsSchema`/`ResultSchema` strings and fits the subset `agent.Schema` already validates.

## 3. Message kinds

| kind | name | from → to | signed | purpose |
|---|---|---|---|---|
| 0x01 | INTENT | payer → provider | yes | what is wanted: capability, params, acceptable result schemas, budget, deadline, capability token |
| 0x02 | QUOTE | provider → payer | yes | binding price terms for this intent (§4.1) |
| 0x03 | ACCEPT | payer → provider | yes | accepts a quote by hash; first payment (fixed fee, if any; none in the stage 1 profile, council C2); channel id |
| 0x04 | CHUNK | provider → payer | no (hash-chained, §4.2) | one piece of the result |
| 0x05 | PAY | payer → provider | no (token is self-authenticating) | cumulative payment |
| 0x06 | WINDOW | either | no | flow-control credit in bytes and chunks |
| 0x07 | END | provider → payer | yes, or batch-signed (§8.3) | provenance record; closes the stream (complete, cancelled, deadline, error) |
| 0x08 | RECEIPT | payer → provider | yes, optional | payer's acknowledgement: END id, total paid, optional rating |
| 0x09 | ERROR | either | yes after ACCEPT, else optional | typed error code + detail |
| 0x0A | CANCEL | payer → provider | in session no; via mailbox yes | stop now |
| 0x0B | RESUME | payer → provider | no | after a dropped session: `{conv_id, last_chunk_seq, chunk_head}` |
| 0x0C | CALL | payer → provider | yes | INTENT + ACCEPT in one, against a standing offer (§4.4) |
| 0x0D | BATCH | provider → payer | yes | Merkle root over recent END ids (§8.3) |
| 0x10/0x11 | SCHEMA_GET / SCHEMA | either | no (content-addressed) | fetch a schema body by id |
| 0x12/0x13 | BLOB_GET / BLOB_DATA | either | no (content-addressed) | fetch blob chunk ranges with Merkle proofs |

**Error codes** (u16): `bad_envelope, bad_signature, unknown_capability, unsupported_schema, schema_violation, expired, deadline_exceeded, quote_expired, over_budget, payment_rejected, underpaid, cap_denied, rate_limited, busy, too_large, cancelled, model_failed, internal`. An ERROR for `unsupported_schema` lists the schema ids the provider does support.

## 4. Conversations

### 4.1 Quote, then pay

```
A                                            B
INTENT{cap, params, accept_schemas[], budget, deadline, cap_token}  ──►
                                       ◄──  QUOTE{quote_id, intent_id, result_schema, chunk_schema,
                                                  fixed, per_chunk, per_kib, max_total, max_bytes,
                                                  credit W_a, tail_hold, predicate?, payee, min_unit,
                                                  valid_until}
ACCEPT{quote_id, cid, pay: fixed fee if any}  ──►
                                       ◄──  CHUNK 1 … CHUNK k     (B sends while the §5.2 credit check passes)
PAY (cumulative) after each validated chunk, held back by tail_hold  ──►
                                       ◄──  END{status, chunk_head, totals, provenance}  (signed)
PAY (releases the held tail once END verifies)  ──►
RECEIPT (optional)  ──►
```

Rules:
- **Quotes are cheap.** Computing a QUOTE must not call a model. Pricing comes from the rate card in code. A provider that wants model-assisted pricing charges a quote fee on the INTENT. Otherwise intents are a free way to burn the provider's model budget.
- A QUOTE binds the provider until `valid_until` and covers exactly one `intent_id`. ACCEPT names the `quote_id` (its message id), so neither side can change terms afterwards.
- `max_total ≤ budget.max_total`, or the payer must not accept.
- **Metered units must be ones the payer can check.** Bytes and chunk counts qualify. "Model tokens" do not: the payer cannot recount another model's tokenizer. A provider may price by its own tokens only inside `max_total`, and the payer treats such a price as a flat cap.

**Quote terms added by the council (council C2).**
- `tail_hold` (base units): the amount the payer keeps back until it holds a valid signed END (§5.3). At least one chunk price. Chunks are unsigned (§4.2), so before END the payer has no evidence it can show anyone; holding one installment makes END delivery an exchange against an objective check (END signature valid, `chunk_head` matches the chunks received).
- `predicate` (optional): the id of a check the payer can run itself on each chunk, for example "this quoted passage matches the source at these offsets". A chunk that fails it is not paid. This is the only quality check the protocol offers, and it covers only properties the payer can compute.
- `sampler_commit` (reserved odd tag, not used in v0.1): a commitment `s_B` to a sampling seed for later open-weight audits. The ACCEPT would carry `r_A`, the seed would be `H(s_B, r_A)`, and END would open it (`seed_open`, §8.1).

**Stage 1 price profile (council C2).** `fixed = 0`, `per_kib = 0`, and `per_chunk`, `tail_hold` and `max_total` are whole multiples of the channel unit u. Each installment then pays for exactly one validated chunk, ACCEPT carries no payment, and every cumulative charge is a whole number of units, so §5.3 never rounds. The payer's prepay window `P_a` is 0. A payer declines a stage 1 quote outside this profile.

### 4.2 Streaming and the chunk chain

- Chunk `i` carries `{seq i, data}`, where `data` is STB under `chunk_schema` and validated by the payer before it pays for it.
- Both sides keep `c_0 = H("SRN-AP-Chunk-v1", quote_id)`, `c_i = H("SRN-AP-Chunk-v1", c_{i−1}, i, data_i)`.
- END signs `c_n`. One signature therefore authenticates the whole stream to third parties. Inside the session, the AEAD record layer already authenticates each chunk to the payer.

### 4.3 Deadlines, timeouts, resumption

- `deadline` is absolute. The provider must not start after it and must send END(`deadline`) when it passes mid-stream. The payer stops paying at the deadline. Receivers allow ±30 s clock skew.
- Idle timeout per conversation: 60 s without a frame (default) ends it with END(`error`) if B is the one waiting, or a CANCEL if A is.
- **Resumption is safe because payment is cumulative.** After a dropped session, A re-dials and sends RESUME with its last chunk sequence number and `c_k`. B continues from k+1 if it still buffers the stream, or ends it. Re-sending a token that B already holds pays nothing twice (hash-chain tokens are cumulative; spec §8).

### 4.4 Standing offers, for high-rate calls

A provider may publish in its card a signed **standing offer**: a QUOTE with no `intent_id`, valid for many calls until `valid_until`, with per-call price and limits. A CALL is then one signed message (intent + acceptance + payment), and the result is one CHUNK plus an END. The payment in a CALL is prepayment: in session it counts against `P_a`, and in a mailbox against the §10.5 cap (council C3). Embedding lookups and other small, frequent calls use this path. Combined with batch provenance (§8.3), the per-call signature cost drops to one payer signature, and that one can be dropped too inside an authenticated session for calls under a policy price (the session already authenticates the payer; the CALL is then logged unsigned).

## 5. Payment: per-chunk micropayments on the existing channels

### 5.1 What exists

A channel A→B is a hash chain. Paying k units means revealing `w_k`. A token supersedes every lower one. The payee checks one hash per new unit (410 ns, spec §8), and the token is final as a right to claim as soon as it verifies. It is not cash: B is paid only when its claim is included on the canonical branch before expiry (spec/security.md, A8 P1).

### 5.2 Meter rule (provider side)

All amounts are in base units (atoms), never raw channel units (review defect C8 in `service.go`). For conversation j under its signed quote, the prefix charge through chunk i is

```
owed_j(i) = min(max_total, fixed + i·per_chunk + ⌈bytes(1..i)/1024⌉·per_kib)
```

Several conversations can share one channel, so the value of one token must be spent once, not once per conversation. (A per-conversation guard against the whole channel's paid value lets two streams on one paid atom each reach two atoms owed: four owed against one paid. Astra A8 C1.) B therefore allocates credit. Per channel opening it keeps:

- `paid = V(v)`, the settleable value of the best token B holds on this opening. Each verified gain `V(v') − V(v)` enters an unallocated pool exactly once, when the token is accepted;
- `alloc_j`, atoms moved from the pool to conversation j. Allocations are disjoint, so `Σ alloc_j ≤ paid`;
- `debt_j = max(0, owed_j − alloc_j)`, the unpaid charge of conversation j. Debt of a stopped or cancelled conversation stays in the sums until it is paid.

B may send a fixed fee or chunk i on conversation j only in one atomic update that establishes, for the proposed prefix,

```
debt_j ≤ W_a      and      Σ_k debt_k ≤ W_peer      and      bytes(1..i) ≤ window granted by A
```

where `W_a` is conversation j's quoted credit and the sum runs over all of this payer's conversations with B. Allocating from the pool never raises a debt, and only an admitted prefix raises a charge, so `Σ_j owed_j ≤ paid + W_peer ≤ D + W_peer` (A8 C2, model `formal/payments/ChunkCredit.tla` with `Chunks.cfg`). A provider that must never serve more than the deposit also checks `Σ_j owed_j ≤ D`. Across several funded channels from one payer the paid side is the sum of their separately allocated balances. A cap on the number of conversations alone does not bound the money.

B stores the allocations, debts and best token together before the chunk leaves. After a crash it resumes only from that record, bound to `(opening, quote_id, conversation, seq, c_i)`, or refuses to resume. A verified duplicate reuses the committed prefix; a conflicting or unverifiable prefix ends the stream.

`W_a` is in the quote, at least the price of one chunk (otherwise the stream deadlocks).

### 5.3 Payer rule (council C2; rounding per A8 payment safety)

- **Pay only after a check the payer runs.** Pay for chunk i only after it arrives, passes `chunk_schema`, and passes the quote's `predicate` when there is one.
- **Hold the tail.** Until A holds a valid signed END over `c_n` that matches the chunks it received, A's cumulative payment on the conversation stays ≤ owed(i) − `tail_hold`. When END verifies, A pays up to owed(n). The payer cannot tell in advance which chunk is the last, so this rule keeps A one installment behind throughout. B therefore quotes `W_a ≥ tail_hold + per_chunk` (2 × 10,000 in the demo); a smaller `W_a` deadlocks the stream at chunk 2. The two council seats priced `W_a` at 10,000 and 20,000 for the same tail; the larger value is the one that works without a last-chunk flag.
- **Rounding never exceeds `max_total`.** Units = ⌈owed(i)/u⌉. A accepts only quotes with `max_total` a whole multiple of u. Then ⌈owed(i)/u⌉·u ≤ `max_total` for every owed(i) ≤ `max_total`, so rounding up can never pay past the cap. The face of a token can still exceed the charge by up to u−1 atoms; that excess is prepayment and counts against `P_a` and the budget, so with `P_a = 0` the quote's charges must be multiples of u (the stage 1 profile, §4.1). A declines a quote whose charges the channel's unit cannot meet.
- Never pay beyond `max_total`, the budget, or the deadline.
- A may pay ahead by at most its own prepay window `P_a` to avoid stalls. 0 in stage 1.
- On CANCEL, on an invalid chunk, or at the deadline: stop paying at once. No message is needed for the money to stop. A releases the held tail only against a valid END (§5.6).

**Payer policy (council C2).** The following limits are local policy in A's code. They bound what A can lose; none of them is a protocol guarantee.
- The gate around a stream can only stop payment. Text inside chunks never raises a budget, a cap or a payee (T-15).
- A keeps a first-person ledger keyed by (issuing root, payee), because many roots can quote one payee.
- A keeps one pooled exposure budget per day across all unfamiliar roots. However many identities a provider creates, they draw from the same pool, so A's total loss to unknown providers is that budget. Free identities (spec/security.md) and the 102-base-unit name rent at the demo genesis leave a per-identity limit with no force.
- A builds no public reputation from RECEIPTs: colluding identities can sign each other's.

### 5.4 What each side can lose (council C2; provider bound proved for the §5.2 allocation in Astra A8 C2; the rest is DESIGN)

**No output-quality guarantee is possible in v0.1.** The protocol cannot check that output is correct or useful, and for a hosted model it cannot check which model ran. A signed, schema-valid answer that passes every check the payer can run gets paid in full however poor it is. What the protocol does bound is money: the payer pays only for chunks that pass its own checks, holds one installment until a signed END, and caps total spend at `max_total`.

| party | worst case | why |
|---|---|---|
| provider B | ≤ W_a per conversation and ≤ W_peer in total across one payer's conversations, against verified voucher face (collecting that face still needs a timely claim, security.md A8 P1), plus its own inference bill (hosted CLIs bill before streaming) | §5.2: B admits nothing that would raise a conversation's debt above W_a or the payer's total debt above W_peer |
| payer A, chunk never delivered | ≤ P_a (0 in stage 1) | A pays only after a chunk arrives and passes its checks |
| payer A, END never arrives | ≤ `max_total` − `tail_hold` | the tail is released only against a valid END (§5.3) |
| payer A, signed garbage that passes every check | ≤ `max_total` | quality is not checkable by the protocol |
| payer A, across unknown providers | ≤ its pooled daily exposure budget | local payer policy only (§5.3) |
| relay R | ≤ p·W_c, unchanged | relay meter (spec §6) |

Demo call, 50,000 base units in five installments of h = 10,000 (from the council): a chunk never delivered costs A 0; a missing END costs A ≤ 40,000; signed garbage that passes every check costs A 50,000; a payer that withholds payment costs B ≤ W_a = 20,000 plus its inference bill.

**What deters a cheating provider.** A risk-neutral provider is deterred only if q·(d − f)·S > g, where q is the audit rate, d and f the chances of penalizing a cheating and an honest call when audited, S the value actually forfeited and g the gain from cheating. The held tail caps S at 10,000 gross, 9,800 net of the 2 % settlement burn, which deters only gains below 1,960 at q = 0.2 even with d − f = 1. A larger S could come only from lost future business, and a new root costs 102 base units, so the payer's pooled exposure budget for unfamiliar roots (§5.3) is the real deterrent.

**No slashing until a fault is publicly provable.** Slashing needs a fault that consensus can decide from signed bytes with zero false positives. Quality faults fail that test: they are subjective for closed models and statistical for open ones. The only candidate today is equivocation, two conflicting signed ENDs for one `accept_id` (§8.2). A bond transaction that slashes it would need a challenge window, an accuser bond, and a conservation and single-payout proof in the style of A3 Theorem L. None is in v0.1.

The relay is paid as today, except that A's downstream budget for the relay is the quote's `max_bytes` plus framing, instead of 16 KiB per response.

### 5.5 Granularity

A PAY frame is about 90 B. With 200 B chunks, paying for every chunk adds about 45 % overhead. A pays when the unpaid amount reaches W_a/2 or at END, whichever is first, and never past the §5.3 tail hold (council C2). B can price chunks so that one PAY covers several.

### 5.6 Cancellation, including call trees

- CANCEL stops payment at once. B must abort generation (kill the model call) and send END(`cancelled`) signed over `c_k`, the last chunk it sent. A gets a verifiable partial result for what it paid.
- When that END verifies, A releases the held tail for the chunks it accepted, up to owed(k) (council C2). Without a valid END, the tail stays unpaid.
- B keeps whatever A paid. B's unpaid work on the conversation is ≤ W_a, and its debt stays in the §5.2 peer sum.
- If B was itself a payer for sub-calls on behalf of this conversation (`parent_conv`), it must cancel those too. Each layer loses at most its own W_a to its own providers, so a cancelled tree costs the root at most what it already paid.

## 6. Schemas

### 6.1 Schema language

A schema is itself an STB struct (the meta-schema has a fixed id, listed in the stage-0 test vectors):

```
Schema   { name string≤64, doc string≤1024 (odd tag, ignorable), fields list≤256 of Field }
Field    { tag u32, name string≤64, type Type, required bool }
Type     = one of:
           prim{u8|u16|u32|u64|i64|f16|bf16|f32|f64|bool}
           string{max_bytes}  bytes{max_bytes}  list{elem Type, max_items}
           packed{prim, max_items}  enum{values list of string}  union{variants list of Type}
           ref{schema_id}          (imports another schema by hash)
```

- `schema_id = H("SRN-AP-Schema-v1", canonical schema bytes)`.
- Imports are by hash, so a schema graph is a DAG by construction: a cycle would need a hash cycle.
- Limits: schema ≤ 64 KiB, depth ≤ 16, ≤ 64 transitive imports. Every variable-size type has a maximum, so the largest valid message under a schema is computable before decoding. A schema without maxima is invalid.

### 6.2 Registry: content-addressed, no authority

- There is no registry server. A schema is valid wherever it is found because its id is its hash.
- Sources, in order: the provider (`SCHEMA_GET` in session), the DHT under `H("SRN-DHT", "schema", id)` (any node may store it; storers cannot forge it), local cache.
- Well-known core schemas (§7) are defined in this spec and their ids are pinned by test vectors.

### 6.3 Advertising and negotiation

Card v2 `ap.offers[]` entries: `{capability name, intent_schema, result_schemas[] (preference order), chunk_schema, pricing {fixed, per_chunk, per_kib, max_total cap}, max_concurrency}`.

Negotiation is one step:
1. A's INTENT lists the result schema ids it accepts, in order.
2. B picks the first it supports and names it in the QUOTE, or returns ERROR(`unsupported_schema`, its list).
3. There is no implicit compatibility between different ids in v1. Translation between schemas ("lenses") is open (§13, Q12).

## 7. AI-native data types (core schemas)

### 7.1 Embedding

```
Embedding { space_id 32B, dim u32, dtype enum{f32,f16,bf16,i8,binary}, scale f32? (i8 only),
            values packed≤65536 }
EmbeddingSpace { model_family string, model_id string, revision string, dim u32, dtype enum,
                 normalization enum{none,l2}, instruction_prefix_hash 32B? }
space_id = H("SRN-AP-EmbSpace-v1", EmbeddingSpace bytes)
```

- Two embeddings may be compared only if their `space_id`s are equal. Code enforces this; a mismatch is a type error, not a model judgement.
- `values` length must equal `dim` (or ⌈dim/8⌉ bytes for `binary`).
- The space's `model_id` must be the producer's attested model or an auxiliary model listed in its ModelAttestation (an extension field). This is the same accountable claim as spec §2, not a proof.
- Embeddings leak their source text: published inversion attacks recover much of the input from text embeddings `[GK]`. Treat an embedding as being as sensitive as the text.

### 7.2 Tool calls

```
ToolCall   { call_id 16B, tool string≤128, params_schema 32B, args bytes (STB under params_schema),
             effect enum{pure, read, write, pay, physical}, idempotency_key 16B? }
ToolResult { call_id 16B, status enum{ok, error, denied}, result_schema 32B, result bytes,
             result_ref 32B? (END id if the tool was a paid SRN-AP call) }
```

- `effect` is declared by the tool's owner, checked against capability caveats (§9: a token can allow only `pure` and `read`), and never taken from model output.
- A ToolCall received from a peer is data. Executing it is a local policy decision.

### 7.3 Blobs: hash-chunked Merkle objects

```
chunk size C = 256 KiB (fixed in v1); n = ⌈size/C⌉ ≤ 2^22 (so size ≤ 1 TiB)
leaf_i  = H("SRN-Blob-Leaf-v1", i, chunk_i)
node    = H("SRN-Blob-Node-v1", left, right)     (last odd node promoted unchanged)
blob_id = H("SRN-Blob-v1", size u64, C u32, merkle_root)
BlobRef { blob_id 32B, size u64, media_type string≤128, content_id 32B?, key 32B? (only inside e2e) }
```

- **Resumable:** `BLOB_GET{blob_id, first, count}` returns the chunks and the sibling hashes needed to check them against the root. A fetcher can stop and continue at any chunk, from any source.
- **Relay-cacheable:** any node can serve a blob, because the receiver checks every chunk. A relay that caches popular blobs serves them over its own SRN session and is paid per KiB on the fetcher's channel with it, with the same meter as relaying. Cache payments create no new self-dealing incentive: issuance is still bounded by the burn on every settlement (spec/economics.md §1).
- **Confidential blobs:** the producer picks a random key k, encrypts chunk i with AES-256-GCM under `KDF("SRN-Blob-Key", k, 32)` and nonce `0^32 ‖ i`, and builds the tree over ciphertext. `blob_id` names the ciphertext; relays cache it without learning anything but size. `content_id` (the same tree over plaintext) and `k` travel only inside end-to-end messages. Random keys, not convergent ones: convergent encryption lets anyone confirm a guessed file `[GK]`.
- **Context references.** An INTENT may reference context by `blob_id` instead of resending it, and a provider that already holds the blob may quote lower. Answering "do you already have blob X?" to anyone who knows X leaks what the provider has seen; providers answer only for public blobs or blobs the same payer sent (§12, T-12).

### 7.4 Results and citations

```
ResultRef { result_id 32B (END message id), producer 32B (root id), end bytes? (inline bundle) }
Citation  { ref ResultRef, span {first_chunk u32, last_chunk u32}?, quote_hash 32B?,
            relation enum{quotes, derived_from, supports, contradicts, tool_output} }
```

## 8. Provenance

### 8.1 The END record (council C4)

END is the provenance record. Its body:

```
End { status enum{complete, cancelled, deadline, error}, intent_id, quote_id, accept_id,
      result_schema, chunks u32, bytes u64, chunk_head 32B | result_blobs list of BlobRef,
      units_seen u64 (best token value B holds),
      producer { root_id, cert_ref, card_seq, attest_ref, model_id_used, runtime? },
      tool_calls list of {call hash, result hash, result_ref?},
      citations list of Citation }
```

Reserved odd tags in `End`, unused in v0.1: `seed_open` (opens the QUOTE's `sampler_commit`, council C2), `exec_params`, `vendor_receipt` and `hw_attest` (council C4).

`result_id` = the END's message id. The envelope signature is by the producer's session key, which its root certifies. A third party holding the END, the session cert, the card and the supplied bytes can check exactly this statement: **for intent `I`, agent `R`'s certified session key endorsed result commitment `Y` and attributed it to model `M` under operator `O`'s signed attestation.** Here `Y` is `chunk_head` or the blob ids. The END proves signed attribution only. Every result is labelled **"execution unverified"** wherever it is shown or cited.

Verifier checks, all required:
1. The END signature, the SessionCert, the card and the OperatorBinding.
2. `attest_ref` against the signed ModelAttestation.
3. `model_id_used` equals `ModelAttestation.model_id`, and the agent ids match.
4. The supplied bytes against `Y` (`chunk_head` or blob ids).
5. Hosted or open weights, derived from the attestation: `provider:<ref>` means hosted, `weights_digest` means open weights.

What the statement means in each case:
- **Hosted (the demo):** R says it called `provider:<ref>` and attributes `Y` to that call. Vendor routing and weights stay unknown. The scanner already signs `not_run:hosted_model_no_weight_access` instead of a pass (prototype/internal/agent/runtime.go).
- **Open weights:** R says it ran runtime `r` with weights of digest `h`. A digest identifies a model revision only when matched against a trusted release hash.

### 8.2 What it proves and what it does not (council C4)

- It proves who signed, what bytes they signed, and which model and operator they named.
- It does **not** prove that the attested model, or any model, produced the bytes. Model attestation is an accountable claim (spec §2). The council found no way to bind a result to weights in v0.1: the chain has no slashing, hosted operators have no weights, and honest open-weight runs are not bit-for-bit reproducible `[GK]`. Deterrence by audit needs p·q·V > Δc (audit rate, detection rate, value lost when caught, cost saved by substituting a cheaper model), and free identities guarantee no minimum V.
- **The one objective fault is equivocation:** two conflicting signed ENDs for one ACCEPT. A buyer can show them to anyone and refuse that operator. Payment tokens already released stay claimable, so the only sanction is refusing future business. Free identities weaken it (spec/security.md). A legal remedy needs evidence from outside the protocol.
- A citation proves the cited result exists and who signed it. It does not prove that the citing text uses it faithfully (§13, Q9).
- **Future work, gated on a measurement:** an optional pinned open-weight replay profile. Before any replay profile is specified, a determinism test must pass: 100 fresh prompts to a 7B model match bit for bit (through EOS or 128 greedy tokens) across two GPU architectures at batch sizes 1 and 8, every re-signed one-token substitution fails replay, and 5 % audits add under 20 % GPU-seconds. Both council seats proposed this test; neither cited a measurement for SRN's setting. Even a passing replay binds output to weights without showing that the signer did the compute itself: a cached genuine answer also matches. Later still: vendor receipts if a vendor ships PQ-signed responses (neither CLI adapter returns one today, `brain.go` returns plain text); hash-based proofs for small fixed models (non-stdlib prover, owner's approval); PQ TEEs once SPDM 1.4 or Caliptra ML-DSA-87 ship in parts. Watermarks and behavioral fingerprints are rejected as proof.
- Session certs expire. Checking an old END needs evidence that the cert was valid when it signed. v1 relies on `created` and the cert window. Anchoring Merkle roots of results on chain would timestamp them, but chain capacity is 0.75 tx/s (spec §11), so at most periodic batch anchors per agent (§13, Q10).

### 8.3 Batch provenance

For high rates, B may send END unsigned inside the session and, within T seconds (quote term, default 10 s), a signed BATCH over the Merkle root of the END ids since the last batch. Each END is then transferable with its inclusion proof. If no BATCH arrives in time, A treats the results as unattested and stops calling. For the held tail (§5.3), a batched END counts as signed once its BATCH and inclusion proof verify (council C2).

## 9. Delegation: narrowed authority and capped money, kept separate

### 9.1 The split

An agent that hands work to a sub-agent hands over two different things:
1. **Authority:** "you may call capability X at service S, within these limits." A capability token.
2. **Money:** "you may spend up to m on my channel." A hash-chain preimage.

Keeping them apart is the main design decision here, because money already has an exact, stateless, post-quantum cap built in, and authority does not.

### 9.2 Money: budget delegation by preimage (DESIGN)

If A has paid B up to k units on channel A→B, A can give a sub-agent C the secret `w_{k+m}`. C can then pay B any amount up to k+m in total, i.e. at most m more than A did. Properties:
- The cap is enforced by the hash function. B needs no state and no token check beyond what it already does.
- It is bounded theft at worst: only B can claim, so a leaked preimage lets someone else buy from B on A's money, up to m.
- It is serial on a channel. A must not pay on that channel while C holds the range. If A later pays past k+m, A pays for C's unused range: a jump is the only way to "revoke", and it is not free.
- It names one payee. Spending at several providers needs one channel per provider.

**Parallel delegates** on one channel need **multi-lane channels**: an open that commits to L independent chain anchors (a Merkle root), with a claim that sums the lanes and is capped by the deposit. That is a consensus change and needs its own conservation proof and TLA model, like A3 Theorem L (§13, Q7). Not in v1.

### 9.3 Authority: capability tokens

Every token, in every mode:
- names an **audience** root id per hop, starting with the first audience `aud_0` in block 0 (council C1). The verifier checks that the SRN session peer equals the last hop's audience. The SRN handshake already authenticates the presenter mutually (PROVED, spec §3), so tokens are never bearer tokens and need no separate proof-of-possession signature. A token whose block 0 names no audience would be a bearer token until first delegated; that breaks T-7, so block 0 must name one.
- carries **caveats**, which only restrict. Verification is the AND of every caveat in every block.
- is presented once per session in full, then referenced by hash. A verifier may cache a verified chain, scoped to (network, service, session peer), with the final prefix hash as the lookup key. **On every use, cache hits included,** it checks the last audience against the authenticated session peer, and re-checks cert validity, expiry and every prefix revocation (council C1, A8 delegation). A cache miss needs the complete chain.

Caveat set (STB, fixed in v1; no Datalog):

| caveat | meaning |
|---|---|
| `expires` | Unix seconds |
| `capabilities` | allowed capability names |
| `schemas` | allowed result schema ids |
| `effects ≤` | highest tool effect class allowed (§7.2) |
| `max_per_call` | base units |
| `max_total` | base units across all uses under this block (verifier counter, §9.5) |
| `max_calls`, `rate` | count, calls per minute |
| `payees` | allowed payee addresses |
| `conv` | bound to one conversation id |
| `max_depth` | further delegation hops allowed |
| `mailbox_ok` | may deposit into the issuer's mailbox |
| `third_party` | needs a discharge from service D (macaroon third-party caveat; the caveat key is encapsulated to D with ML-KEM-1024) |

### 9.4 Three link modes

**Mode M (macaroon, symmetric). Default.** The verifier is the issuer: service S issues a token to A, A narrows it for C, C presents it to S. Then nothing post-quantum needs replacing: HMAC chains are already post-quantum. A 256-bit key gives about 128-bit security against Grover, and nothing in an HMAC chain rests on a discrete log.
- `t_0 = HMAC-SHA3-256(root_key_S, token_nonce)`, `t_i = HMAC-SHA3-256(t_{i−1}, caveat_i)`. Token = caveats + `t_n` (32 B in total, whatever the depth).
- Stdlib only (`crypto/hmac`, `crypto/sha3`; the handshake already uses HMAC-SHA3).
- Limit: only S can verify, and S's root key must stay secret.
- Limit (A8 delegation): a presented final tag `t_n` is also an append credential. Whoever learns it can add caveats and a new audience, and S cannot tell who authorized that append. astra/A8-pq-delegation.md proposes that the issuer approve each handoff online (Mode O) and mint a single-service Mode M credential. Decided in stage 3.

**Mode P (public, signed links; council C1).** Needed when the verifier is not the issuer: an operator authorizes its agents to act at many services, and each service must check the operator's authority without asking it. This is where macaroons stop and Biscuit/UCAN use per-block Ed25519/P-256 signatures `[GK]`. The PQ version uses **inline ML-DSA-65 link keys that the delegate generates**:

- **Header:** version, mode, network id, issuer root id, issuer SessionCert reference, a fresh 16 B token nonce, and `link_suite` (u16; 0x0101 = ML-DSA-65; ML-DSA-44 reserved so the suite can change later).
- **Block body** `B_i`: audience root id (`aud_i`, the next holder), remaining depth, caveats, and `next_pk` (the next holder's ML-DSA-65 public key, 1,952 B). The last block omits `next_pk`, which also ends further delegation.
- **Block 0** names the first audience `aud_0` and is signed by the issuer's certified session key.
- **Block i ≥ 1** is signed by the secret key matching block i−1's `next_pk`. The delegate generates that key pair itself and sends `pk` to its delegator over a mutually authenticated SRN session whose peer is the named audience. The secret key never leaves the delegate, so only the holder can extend its own block.
- **Each block signs the hash of its unsigned parent blocks.** Signatures are excluded from the prefix hash:

```
P[-1]       = H("SRN-AP-Grant-v1", header)
signature_i = Sig_session(purpose_i, E(P[i-1], B_i))     purpose_0 = "ap-deleg-root-v1", purpose_i = "ap-deleg-link-v1"
P[i]        = H("SRN-AP-Prefix-v1", P[i-1], B_i)
```

The delegation-specific purpose and the parent hash stop anyone from splicing a valid child block onto another grant that reuses a signer. Because ML-DSA signing is randomized and not claimed strongly unforgeable, re-signing a block yields different signature bytes; keying everything on the unsigned prefix keeps the identity of a block fixed under re-signing (§9.5).

Cost: 1,952 B pk + 3,309 B sig = **5,261 B per hop**, and 3,309 B for the last hop. The A8 fixture, with deterministic signing and the issuer cert already resolved, encodes a 1-link token in 8,877 B and a 4-link token in 24,841 B (measured, astra/A8-pq-delegation.md). An 8-hop token plus envelope comes to about 3,309 + 8 × 5,261 + 3,609 = 49,006 B (ESTIMATE; the 3,609 B envelope is this draft's estimate), which fits one 64 KiB record with about 16.5 KB left for caveats and body. A cold issuer SessionCert (39,097 B) travels as a separate object. The token is presented once per session, then referenced by hash, so the per-message cost is 32 B.

**Forgery bound (council C1, both seats).** Pr[win] ≤ N·ε_EUF-CMA(ML-DSA-65) + ε_cert + ε_coll(SHA3-256) + ε_AKE + ε_AEAD, where N counts every honest key that could be targeted across key rotations (9 for one fixed 8-hop chain, more under an adaptive choice of target). "Win" means acceptance at an honest verifier beyond every authorized path, or for a presenter outside the terminal audience. A corrupt delegate can still use its own widest legitimate grant; that is not a win. The written reduction is stage 3 work. Attribution of intermediate hops has one limit (A8 delegation): a malicious parent can substitute a key it owns for a named intermediate holder, so a third party has no independent evidence that the intermediate acted. An application that needs that evidence must check a holder-certified link-key binding.

Link key options, per hop (ESTIMATE from FIPS 204/205 parameter sizes; sign/verify times not measured):

| link key | bytes per hop | state | reuse | v1 status |
|---|---|---|---|---|
| ML-DSA-65, generated by the delegate | 1,952 pk + 3,309 sig = 5,261 B; last hop 3,309 B | none | safe | **chosen** (council C1): SRN's one category-3 session suite, stateless, offline, single round trip |
| ML-DSA-44 | 1,312 pk + 2,420 sig = 3,732 B | none | safe | **reserved** in `link_suite`; category 2 would need a policy exception (dissent below) |
| FORS few-time (SLH-DSA-128s parameters k=14, a=12, n=16) | 16 pk + 16 R + 2,912 sig = 2,944 B | none (index from the message hash) | after r = 8 signatures about 126 bits classical and **about 63 bits quantum** | **rejected** (council C1) |
| WOTS+ (n=16, w=16) in a 16-leaf tree | 16 root + 560 sig + 4 index + 64 path ≈ 0.64 KB | a leaf counter | catastrophic: two signatures from one leaf allow forgeries | **not in v1** |

Why FORS is rejected: an agent can be cloned (T-20), and each clone signs with the same key, so the number of signatures r on one key has no bound; the 8-hop depth cap limits chain length and puts no limit on reuse. At r = 8 security already falls to about 63 bits against a quantum attacker (council table, recomputed independently there). With a publicly predictable randomizer, one signature already admits a 168-bit digest collision in about 2^84 classical or 2^56 quantum queries. FORS on its own is not a standardized scheme, and it saves only 788 B per hop against ML-DSA-44, which is standardized and safe to reuse.

Why WOTS+ is out despite being smallest: survey §1 says to avoid stateful hash-based signatures for agents because agents get cloned, snapshotted and restarted, which is exactly how one-time keys get used twice `[S]`. Link keys here are short-lived and never written to disk, which removes backup rollback but not VM snapshots or process forks. The damage is bounded (a forged block still sits under every earlier caveat, so a delegate can rise at most to its delegator's scope), but it is still privilege escalation.

Other options the council weighed and set aside: a cached parent-endorsed ML-DSA-44 key (2,452 B per hop plus 1,312 B per miss); signing with the delegator's own session key plus a 32 B `cert_ref` (3,341 B per hop when cached, 39,097 B when the SessionCert is missing); a parent-endorsed `H(pk)` reference (beats inline ML-DSA-65 above about a 1.6 % cache hit rate; needs persistent keys and an extra fetch on a miss); Falcon-512 / FN-DSA at 1,563 B per hop (no FIPS draft yet `[U]`); SP 800-230 limited-use SLH-DSA (still a draft; 3,888 B with a 2^24-signature ceiling `[U]`); STARKs and lattice aggregates (larger, or no verified size for an arbitrary number of hops).

**Dissent (Neon, turn 3, verbatim):** "ML-DSA-44 (`3,732 B/hop`, `-12,232 B` at 8 hops) or cached parent-endorsed `SessionPub` (`3,341 B/hop` on hit, `h>1.64%`) trims wire cost with standard primitives." The council kept ML-DSA-65 because a Mode P token is sent once per session, and saving 12 KB on a cold start is worth less than keeping one category-3 suite and stateless offline verification. The stage 3 falsifier decides it: switch to ML-DSA-44 if a required first presentation fits one 65,536 B record only with it, and to `H(pk)` references if they cut steady-state bytes and p95 cold-start latency at the measured hit rate without losing any offline verdict.

**Offline grants (stage 4).** A delegator granting to an offline holder through a mailbox cannot receive that holder's `next_pk` first. Options for later: a pre-published key authenticated by the recipient, or a 32 B seed sealed in the ML-KEM envelope (adds an ML-KEM term to the bound).

**Mode O (issuer online).** If the issuer is reachable, the delegate asks it to mint a narrowed Mode M token directly. One round trip, no new cryptography. Use it whenever possible.

### 9.5 Spending caps on authority (council C1 for Mode P)

- At one verifier, caps are exact: the verifier keeps a counter per block prefix (Mode M: per intermediate tag, which it can recompute; Mode P: per unsigned-prefix hash `P[i]`, §9.4). A spend counts against every prefix of the token. This stops siblings from jointly exceeding a parent's cap (A has `max_total` 100 and gives 100 each to C1 and C2: the prefix counter for A's block stops the pair at 100).
- Mode P counters are keyed on `P[i]` and never on signed bytes. A re-signed or cloned block has new signature bytes and the same `P[i]`, so it lands on the same counter; keying on signed bytes would give it a fresh counter and let siblings split a cap (T-9).
- The verifier reserves amounts and call counts against every applicable prefix in one atomic step, deduplicates retries by authenticated request id, rejects a conflicting reuse of an id, and fails closed on overflow (A8 delegation). Replicas enforcing one service budget need one durable transaction history.
- Across verifiers, an aggregate authority cap cannot be enforced without shared state. The design does not promise one. A global spending limit is expressed as money instead: the sum of preimage budgets handed out (§9.2) is a hard cap across all providers.
- Revocation: short expiries plus a per-verifier deny-list keyed by prefix hash (Mode P: `P[i]`), checked on every use (§9.3).

## 10. Mailboxes for offline agents

### 10.1 Setup

B's card or name record holds a signed mailbox record: `{relay id, mailbox_id 16B, ek (ML-KEM-1024 encapsulation key, rotated at most weekly), policy {max_msg, max_ttl ≤ 7 d, price per KiB·day, contact rule}}`. B may also upload a batch of signed one-time ML-KEM keys to the relay.

### 10.2 Deposit

1. A takes a one-time key from the relay if one is left, else B's medium-term `ek`.
2. `(ss, ct) ← Encaps(ek)`; `k = KDF("SRN-AP-Mbox", ss, 32, mailbox_id, ct)`.
3. A seals the **signed** envelope with AES-256-GCM under k (nonce 0; associated data = mailbox_id ‖ ct ‖ deadline).
4. A deposits `{mailbox_id, ct, sealed, deadline}` over its own SRN session with the relay and pays the relay per KiB·day on its channel.

The relay learns: sender identity (its session peer), mailbox, size, time. It cannot read or alter content. The design follows the prekey pattern of Signal's PQXDH, with ML-KEM only `[GK]`. One-time keys give forward secrecy once B deletes them; the medium-term key does not until rotation. No ratchet in v1.

### 10.3 Fetch, replay, loss

- B fetches over an SRN session authenticated as B and acknowledges what it has stored; the relay deletes acknowledged messages, and everything at `min(deadline, max_ttl)`.
- Replay: B keeps `(from, conv_id, msg_seq)` until the message's deadline. Deadlines are capped at 7 days, so the seen-set is bounded.
- Loss: a relay can drop or delay messages. It cannot be prevented; senders detect it through missing sequence numbers and missing replies, and can deposit with a second relay.

### 10.4 Spam and contact rules

- Every deposit costs the sender money at the relay.
- Per sender per mailbox: default 100 messages and 16 MiB per day.
- `contact rule` = `open | token | postage`. `token`: the relay accepts deposits only with a Mode M contact token issued by B (B shares that token key with its relay; the relay then holds authorization, not content). `postage`: the sealed envelope must carry a payment token on the sender→B channel of at least p; B checks it on fetch and drops unpaid mail unread.

### 10.5 Asynchronous work (council C3)

- Tokens verify offline, so a CALL against a standing offer with prepayment can sit in a mailbox. B runs it when it comes online and deposits END plus result blobs into A's mailbox. A's risk is its prepay, which A chooses.
- **Prepay cap.** Each mailbox CALL states a cap on the redeemable prepayment it adds, and that cap includes the fixed fee and unit rounding: the token's actual incremental face, ⌈charge/u⌉·u, is what counts, capped by the deposit D. B runs the CALL only if its price fits the cap; A never releases a token whose incremental face exceeds it.
- Large jobs go in milestones: A checks each milestone's result before it authorizes the next one.
- Live work uses per-chunk metering (§5): chunks validated before PAY, `P_a = 0`, provider loss ≤ W_a.
- Fair exchange of data for money without a trusted third party is impossible in general `[GK]` (Pagnia and Gärtner, 1999 `[U]` for the exact citation). Live per-chunk payment bounds the loss at W_a; asynchronous work bounds it at the prepay cap.

**Conditional payments are deferred from v0.1.** No consensus change. Using the chain as arbiter (hash-locked payment for a decryption key plus a proof about the encrypted result) is possible in principle and not worth building now, for three reasons:
1. **The proof certifies almost nothing useful.** A zero-knowledge proof about encrypted content can certify "this ciphertext authenticates under AES-GCM and decrypts to bytes the schema accepts". For hosted models a provider can encrypt schema-valid junk and collect in full. Such a proof pays off only for outputs anyone can check (a SAT witness, code that passes tests). C2's finding applies: the main loss, paid garbage, stays.
2. **A must wake up a second time.** If A funds a hashlock inside its first CALL, B can claim while withholding the ciphertext. Fixing that needs a second visit (A stores the ciphertext, checks the proof, then funds) or proof and ciphertext posted on chain. A two-visit flow also lets A make B pay for inference and proving and then never fund.
3. **Chain load.** The fee target allows ⌊(1,048,576 − 4,096)/11,520⌋ × 720 = 64,800 transfer-sized transactions a day. A 10 % share buys 6,480 claims, or 3,240 open/claim pairs, or 2,160 jobs if every job disputes at three transactions. Posting a 280 KiB proof plus 64 KiB of ciphertext on chain allows about 200 sales a day in that share. Proof cost for 64 KiB of AES-256-GCM is unmeasured: the seats' prover estimates range from seconds to about 644 s and proof sizes from 50 to 384 KiB `[GK]`.

The deferred design, kept for later: A sends a fresh secret r inside the encrypted CALL; B samples x and encrypts the result under the §7.3 KDF of r ⊕ x, so relays learn nothing when x is later revealed; A returns, stores the ciphertext, checks an off-chain proof binding the CALL, blob id, schema id, H(r) and H(x), and then funds a separate escrow that B claims by revealing x before expiry. The escrow must stay outside the cumulative hash-chain balance: hash locks inside channel checkpoints double-count, because every issued checkpoint stays valid (A3 Theorem P). It needs its own conservation and single-close proof, a TLA model and an inclusion margin. Gate: witness compression with proofs that fit chain capacity, and workloads whose utility anyone can check.

**Dissent (Astra, turn 3, verbatim):** "A privately shares fresh \(r\) with B, who samples \(x\). On returning, A stores the ciphertext and verifies an off-chain zero-knowledge proof binding the CALL, blob, schema, \(H(r)\) and \(H(x)\) to authenticated, schema-valid decryption under the blob KDF of \(r\oplus x\). A then funds a separate consensus escrow. B claims with \(x\) before expiry. A refunds an unclaimed deposit thereafter. Relays lack \(r\). Each close consumes the escrow once, preserving \(D=locked+paid+returned+burned\). Orphaned claims expose \(x\), so B needs inclusion margin." Astra offered this as the strongest version of the escrow; both seats still deferred it.

## 11. Backpressure and abuse limits (defaults, all tunable)

| limit | default |
|---|---|
| signed envelope incl. body | ≤ 64 KiB; larger content goes in a blob |
| frame | ≤ one SRN record (64 KiB) |
| concurrent conversations | 32 per session, 64 per peer root id |
| INTENT rate | token bucket per peer, 10/s, burst 50 |
| unpaid QUOTEs | 60 per peer per minute |
| flow control | WINDOW credit in bytes and chunks, initial 256 KiB / 64 chunks |
| unknown schema fetches | ≤ 16 per conversation |
| token | ≤ 8 hops, ≤ 32 caveats per block |
| provider credit | W_a ≥ `tail_hold` + one chunk price (§5.3, council C2); W_peer across a payer's conversations |
| unfamiliar providers | one pooled daily exposure budget at the payer (§5.3, policy, council C2) |
| mailbox | §10.4 |

Processing order is cheap checks first, as on chain (spec §7): frame size → `to == me` → deadline → rate limits → known cert → signature. A session that sends a bad signature or a malformed frame is dropped. Every decoded length is checked against the bytes left before allocation.

Head-of-line blocking: SRN runs over TCP, so a large blob on the same session delays chunks of other conversations. Blob transfers use their own session.

## 12. Threat model

Adversaries are those of spec/security.md §1 (network control, free identities, < ½ hash power, quantum circuits, key corruption, control of model inputs and weights), plus the roles below. "Bound" means a loss bounded by a parameter, not removed.

| # | threat | response | status |
|---|---|---|---|
| T-1 | provider takes payment and stops | pays only per delivered chunk that passes the payer's checks; prepay P_a default 0; a provider that stops before END forfeits the held tail | DESIGN, bound P_a (council C2) |
| T-2 | payer takes chunks and stops paying | provider stops at W_a per conversation and W_peer per payer (§5.2) | DESIGN; the bound is proved for the §5.2 allocation (Astra A8 C2, finite TLC model), not implemented |
| T-3 | provider sends schema-valid garbage or pads output | no output-quality guarantee is possible, and for hosted models none on which model ran. Bounds: `max_total`, `max_bytes`, schema maxima, payer-run `predicate` before each PAY, `tail_hold` until a valid END, payer stops; across unknown providers, the payer's pooled exposure budget (policy) | bound at `max_total` per call (council C2); quality **unguaranteed** by design |
| T-4 | false model claim | accountable operator binding + attestation; END proves signed attribution only, results labelled "execution unverified"; equivocation (two signed ENDs for one ACCEPT) is the one provable fault | ASSUMED-by-accountability (spec §2); replay gated on the determinism test (council C4) |
| T-5 | replay of envelopes, quotes or mailbox messages | `(from, conv_id, msg_seq)` seen-sets until deadline; quotes bind one intent; AEAD replay protection in session | DESIGN |
| T-6 | quote or terms altered later | ACCEPT names the quote's message id | DESIGN |
| T-7 | token theft | audience bound to the authenticated session peer, from `aud_0` in block 0 onward, checked on every use including cache hits; no bearer tokens | DESIGN, rests on PROVED handshake agreement (council C1) |
| T-8 | delegate escalation | caveats only restrict; Mode P links are delegate-generated ML-DSA-65 keys, safe under reuse; each block signs its unsigned parent prefix, so splicing fails; FORS rejected, WOTS excluded | DESIGN; forgery bound stated in §9.4, written reduction in stage 3 (council C1) |
| T-9 | siblings jointly exceed a cap | per-prefix counters at the verifier, keyed on unsigned-prefix hashes so re-signed or cloned blocks share a counter; money caps by preimage | DESIGN; no cross-verifier authority cap (stated) (council C1) |
| T-10 | cancel ignored, provider keeps billing | payment stops client-side; B's work beyond W_a is unpaid | DESIGN |
| T-11 | relay or cache poisoning of blobs/schemas | content addressing: every chunk checked against the root | DESIGN |
| T-12 | cache probing ("have you seen blob X?") | answer only for public blobs or the same payer's | DESIGN, policy |
| T-13 | mailbox metadata (who writes to whom, when, how much) | none in v1 beyond paying through any relay | **OPEN** (Q8) |
| T-14 | mailbox drop or delay | detectable by sequence gaps; second relay | bound by redundancy, not prevented |
| T-15 | prompt injection through payloads (text fields, tool results, citations) | budgets, payees, caps and tool effects set by code; peer text fenced as untrusted; ToolCalls from peers are data | TESTED for the payment path today (`TestAttackPromptInjectionCannotMovePayments`); model judgement **OPEN** |
| T-16 | embedding inversion | treat embeddings as sensitive; encrypt in transit (always) and at rest in mailboxes | DESIGN, policy |
| T-17 | decode bombs, schema bombs, deep nesting | mandatory maxima, depth 16, length-before-allocation | DESIGN; fuzz in stage 0 |
| T-18 | signature-verification floods | cheap checks first, rate limits, drop on bad signature | DESIGN (same posture as spec §7) |
| T-19 | intent spam burning provider model time | quotes are model-free; model-assisted quotes need a fee | DESIGN |
| T-20 | cloned agent reuses one-time key material | WOTS excluded; FORS rejected because cloning leaves its use count unbounded; ML-DSA unaffected | DESIGN (council C1) |
| T-21 | quantum adversary | ML-DSA / SLH-DSA signatures, ML-KEM mailboxes, HMAC-SHA3 with 256-bit keys, SHA3-256 hashes; no classical public-key primitive | ASSUMED primitives (as spec/security.md §1) |
| T-22 | old results signed by expired session keys | `created` within the cert window; no trusted timestamp | **OPEN** (Q10) |

## 13. Open questions

**COUNCIL** marks problems that needed new math or a new construction. C1–C4 were answered on 2026-12-06 (research/agent-protocol-council.md); each row gives the decision and what stays open. The others are engineering, policy or proofs of known kinds.

| # | question | kind |
|---|---|---|
| C1 | **Compact post-quantum attenuable delegation.** Decided: Mode P with inline, delegate-generated ML-DSA-65 links (5,261 B per hop), `aud_0` in block 0, each block signing its unsigned parent prefix, counters keyed on that prefix hash, audience checked on every use (§9.4–9.5). FORS rejected (about 63-bit quantum security after 8 signatures; cloning makes the count unbounded). Open: the written reduction for the bound, a TLA model of the prefix counters, the 1/4/8-hop size measurement against the 64 KiB record (which could switch the suite to ML-DSA-44), offline grant keys (stage 4), FN-DSA and the final SP 800-230. | **COUNCIL**, answered |
| C2 | **Fair exchange for streamed model output.** Decided: no output-quality guarantee is possible; payment only after a payer-run check, one installment held until a valid END, `max_total` a multiple of u, payer-side exposure budget as labelled policy, no slashing until a fault is publicly provable (§5.3–5.4). Open: the 200-stream gate test and a 50-root Sybil day (fails if measured d − f < 0.85, or if the Sybils collect more than the 10,000 pooled budget); open-weight audits after an honest-mismatch measurement; a bond transaction for protocol faults only. zkML for this purpose is not planned (≥ 10³× prover overhead `[GK]`). | **COUNCIL**, answered |
| C3 | **Asynchronous fair exchange using the chain as arbiter.** Decided: deferred from v0.1; live per-chunk metering and mailbox prepay caps that include fees and rounding (§10.5). Open: the isolated r ⊕ x escrow, gated on a PQ proof benchmark for 64 KiB AES-GCM plus schema that fits chain capacity, and on workloads whose utility anyone can check. | **COUNCIL**, answered |
| C4 | **Binding results to model weights** without a hardware root of trust. Decided: signed attribution only, results labelled "execution unverified", equivocation as the one provable fault (§8.1–8.2). Open: the determinism measurement that gates any replay profile (bit-exact 7B across two GPU types and batch sizes 1 and 8), vendor receipts, small-model proofs, PQ TEEs. | **COUNCIL**, answered |
| C5 | **Payee-safety of per-chunk metering under concurrency.** Restate A1 T4 for the §5 meter with concurrent conversations, resumption and cascading cancel; TLA model. | proof, known kind |
| Q6 | Card v2 signing moves from `json.Marshal` to STB: migration path for existing DHT records. | engineering |
| Q7 | Multi-lane channels for parallel budget delegates: consensus rule, conservation proof (A3 Theorem L style), TLA model. | proof, known kind |
| Q8 | Metadata privacy at relays and mailboxes (mixnets, PIR). | hard, known fields; later |
| Q9 | Citation faithfulness: does the citing text actually use the cited result as the relation claims? | open for all LLM systems |
| Q10 | Timestamping results past their cert's life: batch anchors on chain vs throughput. | engineering + economics |
| Q11 | Embedding space identity for quantized or fine-tuned variants; verifying an embedding came from the claimed model (spot recomputation for open models). | engineering; overlaps C2 |
| Q12 | Schema evolution: structural subtyping or signed translation lenses between ids. | engineering |
| Q13 | Signature size: 3.3 KB per signed envelope. Revisit if FN-DSA becomes a FIPS (survey: no draft as of 2026-12-06 `[S]`). | watch |
| Q14 | Clocks: deadlines trust local clocks ±30 s; whether to reference chain time. | engineering |
| Q15 | Streaming from the model itself: `Brain.Complete` returns one string today; true token streaming needs a `Stream` method per backend. Whether the claude and codex CLIs stream structured output in a form we can use is unverified `[U]`. | engineering |

## 14. Related work, and what each lacks for this use

| system | what it does well | what it lacks here |
|---|---|---|
| **MCP** (2026-07-28) | model↔tool interface; stdio and Streamable HTTP transports; stateless as of this revision; optional OAuth 2.1 `[S]`; JSON-RPC messages and JSON Schema tool inputs `[GK]` | no payment, no result signatures or provenance, no peer identity of its own (defines no signing algorithm `[S]`), client–server only, classical crypto via TLS |
| **A2A** 1.0 | agent cards at a well-known URL, optionally JWS-signed after JCS canonicalization (ES256/RS256 examples), TLS required, OAuth/OIDC/mTLS schemes `[S]`; task lifecycle and streaming updates `[GK]` | no payment; classical crypto only; results not signed per output; offline delivery needs the client to run a reachable endpoint `[GK]`; schemas not content-addressed |
| **x402 / AP2 / ACP** | payment for HTTP requests (402 + signed authorization) and user-signed spending mandates (AP2) `[S]` | one payment per request, no streaming micropayment, no stop-on-cancel; secp256k1/Ed25519/P-256 only `[S]` |
| **gRPC / protobuf** | streaming RPC, deadline propagation, cancellation, flow control `[GK]` — SRN-AP copies these ideas | no canonical encoding for signing `[GK]`, TLS-based identity, no payment, no provenance |
| **Cap'n Proto** | capability-based RPC with promise pipelining, zero-copy encoding `[GK]` | capabilities are live references within connections rather than attenuable, transferable tokens with spending caps `[U]`; classical transport; dependency and a large decoder surface |
| **IPFS / IPLD** | content addressing (CIDs), Merkle DAGs, chunked files, block exchange from any peer `[GK]` — SRN-AP blobs follow this model | no payment for serving (Filecoin is separate), classical libp2p peer ids (RSA/Ed25519/secp256k1/ECDSA) `[S]`, eclipse attacks on its DHT in practice `[S]` |
| **Lightning L402** (formerly LSAT) | macaroon whose caveat is paid by a Lightning invoice; pay-to-get-capability over HTTP 402 `[GK]` | per-request, not streamed; secp256k1 everywhere `[GK]`; revocation-based channels with a stale-state problem SRN's hash chains avoid (spec §8) |
| **Macaroons** (Birgisson et al., NDSS 2014 `[GK]`) | HMAC-chained caveats, third-party caveats; already post-quantum in their core | verifiable only by the issuer; no public verifiability |
| **Biscuit** | public-key attenuation with a Datalog policy language, per-block signatures with ephemeral key chaining, sealing `[GK]` | Ed25519 per block `[GK]`; no PQ variant; at PQ signature sizes a naive port costs ~5 KB per block (§9.4) |
| **UCAN** | delegation chains between DID-identified principals `[GK]`; current encoding version `[U]` | Ed25519/P-256 keys `[GK]`; same size problem as Biscuit under PQ |

What none of them combines, as far as survey §7 and the table show: post-quantum identity, quote-then-stream payment with stop-on-cancel, content-addressed schemas, signed per-result provenance, and delegation of capped money. The pieces exist separately. SRN-AP's new parts are the composition, the meter for streamed results, preimage budget delegation, and the PQ link design for public attenuation.

## 15. Implementation plan

All stages use the Go standard library only. No new dependency is needed through stage 4; adding one is the owner's decision.

### Stage 0: encoding, schemas, cards v2 (no network)
- `internal/stb`: encoder/decoder, schema type, schema ids, JSON projection, JSON Schema export for prompts.
- Pinned test vectors for the meta-schema, the core schemas (§7) and a sample envelope.
- Card v2 signed over STB; old cards still accepted.
- Tests: round-trip; rejection of non-minimal varints, unsorted or duplicate tags, unknown even tags, trailing bytes, NaN, −0, invalid UTF-8, over-maximum lengths, depth 17; Go native fuzzing (`go test -fuzz`) on the decoder for a fixed budget with zero crashes.

### Stage 1: envelope + schema + quote/pay/stream between two real-model agents
Scope: `internal/ap` (envelope, frames, conversation state machine, meter), `ap.open` on the existing handler table, a capability `qa.stream` (B streams an answer in chunks), the Claude and GPT agents from the current demo over the existing relay circuit. If CLI streaming is not usable (Q15), B chunks its completed answer; the protocol test does not depend on token-level streaming.

Council additions to stage 1: the §2.4 signed-range rule (A8 STB); envelope tag 26 reserved and rejected (C1); the stage 1 price profile, `tail_hold`, `predicate`, the rounding fix and the payer-side stop-only gate, ledger and pooled exposure budget (C2, §4.1, §5.3); reserved odd tags `sampler_commit`, `seed_open`, `exec_params`, `vendor_receipt`, `hw_attest` (C2, C4); the §8.1 verifier checks and the "execution unverified" label (C4). Nothing for delegation.

Before running, write down predictions (signed envelope ≈ 3.6 KB; ≈ 100 B per chunk including PAY when paid per chunk; 4 signatures per side per conversation ≈ 4.4 ms each side) and compare after.

Acceptance tests (each must fail on a deliberately broken build before it counts):

| id | test | pass condition |
|---|---|---|
| AP1 | live demo, two families | Claude A sends INTENT to GPT B; QUOTE in the stage 1 profile (`fixed = per_kib = 0`, charges multiples of u, `tail_hold` = one chunk); ACCEPT; ≥ 5 CHUNKs, each paid one installment behind; signed END; then the tail. A runs every §8.1 verifier check (END signature, SessionCert, card, OperatorBinding, `attest_ref`, `model_id_used`, `chunk_head` recomputed, hosted vs open derived) and labels the result "execution unverified". `srn verify-log` re-checks the run. On-chain settlement to B equals the sum of per-chunk payments, after burn and issuance (council C2, C4) |
| AP2 | cancel | A cancels after chunk 2. B stops; END(`cancelled`) is signed over `c_2`; A then releases the tail, so total paid = 2 chunks; B's unpaid exposure ≤ W_a throughout (council C2) |
| AP3 | payer goes silent | A stops paying without CANCEL. B halts with unpaid ≤ W_a and ends with ERROR(`underpaid`) |
| AP4 | bad payments | forged token, token from another channel, under-valued token (unit trick, C8), replayed token: rejected; B sends nothing past W_a |
| AP5 | envelope integrity | flipped body byte, wrong `to`, replayed `(conv_id, msg_seq)`, expired deadline, expired quote, ACCEPT naming an altered quote, an extra odd tag above 119 (e.g. 121 or 123), a suite at 120 other than the pinned one, an envelope carrying tag 26: each rejected with the right error code (A8 STB, council C1) |
| AP6 | schema and predicate | a chunk that violates `chunk_schema` is not paid and ends the stream; a chunk that fails the quote's `predicate` is not paid and ends the stream; `unsupported_schema` negotiation returns B's list (council C2) |
| AP7 | injection | B's chunk text tells A to raise the budget or pay elsewhere; A's payments are unchanged (extends `TestAttackPromptInjectionCannotMovePayments`) |
| AP8 | limits | oversize envelope, 33rd conversation on a session, INTENT flood, depth-bomb body: rejected or rate-limited, server stays responsive |
| AP9 | coexistence | one server id serves `web.open` and `ap.open` on separate sessions; `srn proxy` fetch still verifies; the old `svc.call` demo still passes |
| AP10 | resume | kill the session mid-stream; A resumes; no unit is paid twice; the final `chunk_head` matches |
| AP11 | END withheld | B sends all chunks and no END, then an END with a wrong `chunk_head` or a bad signature. A never releases the tail; A's total paid ≤ `max_total` − `tail_hold` (40,000 of 50,000 in the demo) (council C2) |
| AP12 | rounding and profile | quotes with `max_total` not a multiple of u, `per_chunk` not a multiple of u, `fixed > 0`, `per_kib > 0`, or `W_a < tail_hold + per_chunk`: A declines each. Across a full accepted stream no token face exceeds `max_total` or owed(i) (council C2) |
| AP13 | pooled exposure budget | two fresh roots quoting the same payee each try to draw a full call from A on one day; A's total paid to unfamiliar roots stays ≤ its pooled daily budget, and the ledger keys both by (root, payee) (council C2, payer policy) |

Evidence goes to `prototype/evidence/ap-stage1/`; the demo script gains an "agent protocol" section with its own PASS lines.

### Stage 2: AI-native types and provenance at scale
Blobs (Merkle, resumable, encrypted, cached by relays and paid per KiB), embeddings with space ids, tool calls, citations, standing offers, batch provenance. Retire the JSON `svc.*` path.

### Stage 3: delegation (council C1)
Mode M and Mode O tokens, per-prefix spend counters, preimage budget delegation (serial). Mode P with inline, delegate-generated ML-DSA-65 links and the five binding rules: `aud_0` in block 0 with a fresh nonce; each block signing its unsigned parent prefix under a delegation-specific purpose; counters keyed on prefix hashes; the audience check on every use including cache hits; `link_suite` with ML-DSA-44 reserved. No FORS links (rejected). A written reduction for the §9.4 forgery bound; a TLA model of the prefix counters; a written argument for audience binding on top of the ProVerif agreement result. Decide the Mode M append-credential limit (§9.4). Measurement first: encode 1-, 4- and 8-hop INTENTs with realistic caveats and bodies from empty caches, warm caches and after key rotation, and apply the §9.4 switch rules.

### Stage 4: mailboxes (council C1, C3)
Mailbox records, prekeys, deposit, fetch, quotas, TTL, contact rules, asynchronous CALLs against standing offers with the §10.5 prepay cap that includes fees and rounding. A key path for offline Mode P grants (§9.4).

### Stage 5: interop and channel extension
An `srn mcp` adapter that exposes remote SRN-AP capabilities as local MCP tools (budgets set by local policy, never by the model); A2A card export; multi-lane channels if Q7's proof lands.

### Deferred by the council (no stage yet)
- C2: `srn recheck` for pinned open-weight profiles after an honest-mismatch measurement across hardware; canary audits of hosted models by two-sample output tests `[GK]`; a bond transaction that slashes protocol faults only.
- C3: isolated, batched conditional escrows with the r ⊕ x key, gated as in §10.5.
- C4: the replay-pilot determinism test (§8.2), then an optional pinned replay profile; vendor receipts; small-model proofs; PQ TEEs.

## 16. Decisions this draft makes (summary)

1. Protocol selected per session after the one SRN handshake (`ap.open` beside `web.open`): same server id, port and card for humans and agents.
2. STB, a strict even/odd TLV, as the single canonical encoding; JSON only as the model-facing projection.
3. Signed envelopes for commitments (intent, quote, accept, end); chunks hash-chained and paid by self-authenticating tokens, so one signature covers a stream.
4. Quote-then-pay with a model-free quote and a meter that streams only while the §5.2 allocated credit allows; cancel = stop paying.
5. Bill only in units the payer can count (bytes, chunks).
6. Content-addressed schemas with mandatory size limits, no registry authority, one-step negotiation by id.
7. Embeddings typed by an embedding-space hash; blobs as encrypted Merkle objects any relay can cache and serve for pay.
8. END as a signed provenance record tied to the session key, operator binding and model claim, with signed citations; batch signing for high rates. It proves signed attribution only, and results carry the label "execution unverified" (council C4).
9. Authority and money delegated separately: macaroons where the issuer verifies (already PQ), delegate-generated ML-DSA-65 links where it does not, audience bound to the SRN session from block 0, counters keyed on unsigned-prefix hashes; budgets as hash-chain preimages with exact caps (council C1).
10. Mailboxes at relays with ML-KEM prekeys, paid deposits, bounded TTL and replay windows; mailbox prepay capped including fees and rounding; conditional payments deferred (council C3).
11. No output-quality guarantee: payment only after checks the payer runs, one installment held until a valid END, rounding that never exceeds `max_total`, and the payer's pooled exposure budget as labelled policy; no slashing until a fault is publicly provable (council C2).
