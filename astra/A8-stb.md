# A8 · Canonical STB signing bytes

**For one fixed schema, every accepted record has exactly one encoding if its signed value includes field presence and every unknown odd field’s tag and payload.** An application that discards ignorable extensions can see the same thing in two different signed records. No codec can prove injectivity for that projection. Envelope v1 also needs an explicit rule for its unsigned suffix before this result applies to envelope signatures.

This is a local Go reference profile for the wire rules in [SRN-AP §§2.2–2.4 and 6.1](../spec/agent-protocol.md). The profile choices below fill gaps in the draft. The implementation accepts resolved, trusted schema descriptions. Schema loading, card-v2 field assignments and the signing migration are separate work. The current [card signing implementation](../prototype/internal/ident/ident.go) still calls `json.Marshal`.

## Wire grammar

Inputs are octet strings. Juxtaposition denotes concatenation. A subscripted type comes from the enclosing immutable schema, never from guessing the payload. An enclosing frame, a field length or an element length supplies an **exact** boundary.

```text
U(n)          = minimal little-endian base-128 encoding of n, 0 <= n < 2^64
LP(x)         = U(octet_count(x)) x
record(S)     = field*                         consumes entire supplied slice
field         = U(tag) LP(value)               tag in [0, 2^32-1]
struct(S)     = record(S)
list(T,N)     = U(k) LP(value_T){k}           0 <= k <= N
packed(P,N)   = U(k) fixed_P{k}               numeric P of schema-fixed width
enum(L)       = U(i)                           0 <= i < number of labels in L
union(T...)   = U(i) value_T[i]                selected branch consumes remainder
ref(S)        = record(S)                      resolve schema before validation
```

For U(n), take the base-128 digits from least significant to most significant. Set bit 7 on all except the last. Zero is exactly `00`. A multi-octet value has a nonzero last digit and the tenth digit, if present, is exactly 1. The tag width follows the u32 declaration in §6.1 and applies equally to unknown tags. Tag 0 is valid.

| Schema type | Accepted payload and value equality |
|---|---|
| u8, u16, u32, u64, i64 | Exactly 1, 2, 4, 8, 8 octets respectively, big-endian. Signed i64 is two’s complement. |
| f16, bf16, f32, f64 | Exactly 2, 2, 4, 8 big-endian octets respectively. Width and format belong to the schema. Reject every NaN and negative zero, including in packed lists. Positive zero, subnormals and both infinities are valid. |
| bool | Exactly `00` or `01`. |
| bytes, string | Zero through the declared maximum number of octets. Strings require valid UTF-8. Compare exact bytes, including case and Unicode composition. |
| struct | Strictly increasing numeric tags. Each required tag occurs once. Optional fields occur zero or one times. Absence differs from a present empty, false or zero value. No null, implicit default, duplicate or alternate ordering. |
| unknown field | Reject an even tag. Retain an odd tag and its exact opaque payload. Do not recursively interpret an unknown payload. |
| list, packed | Order and multiplicity matter. A repeated field has one tag whose payload is a list. The schema chooses ordinary or packed syntax. Every packed element passes the same scalar checks as a standalone value. |
| keyed list | A map is an ordinary list of entry structs. Each entry has its designated required key. Compare canonical key **payloads** in unsigned lexicographic byte order and require a strict increase. A prefix sorts before its extension. |
| enum, union | This profile uses zero-based declaration ordinals. Labels must be unique, and a union value includes the branch ordinal even if two branches have the same payload type. |

A well-formed schema has unique, ordered u32 field tags, at most 256 declared fields per struct, resolved imports, finite type descriptions, declared maxima and one encoding choice per field. A keyed list designates one known, required key field. These are preconditions on the `Type` API. The draft’s 64 KiB schema limit and limit of 64 transitive imports belong at schema ingestion. The decoder does not take peer-supplied Go type descriptions.

The codec caps a standalone input at 65,536 octets. Transport must cap the declared body **before reading it**, using the negotiated limit and the actual space left after the frame header inside its record (§1). A length or count is at most uint64 and must also fit its enclosing slice and the schema maximum. Struct, list, packed list and union each consume one nesting level, starting with the root at 1. Level 16 is valid. A primitive or resolved reference adds no extra wrapper level. An unknown payload is opaque even if it resembles a nested record.

## Decoder and encoder

1. Check the outer size. Keep immutable input and a cursor. For each varint, examine at most ten bytes. Reject incomplete input and overflow. Re-encode the decoded integer and compare the consumed bytes exactly. A plain `binary.Uvarint` success is insufficient.
2. For each field, read its tag and length. Compare the unsigned length with the bytes remaining **before** slicing or narrowing. Advance past exactly that slice. Track the previous tag separately from the empty-record state. Merge the incoming tags with the sorted schema, rejecting missing required fields, duplicates, reversals and unknown even tags.
3. For a known field, validate its entire slice against its type. For lists, read exactly the declared count and require an empty remainder. Every ordinary item costs at least one length byte, so even a list of empty elements cannot claim more items than remaining bytes. For packed values check `len(body) % width == 0` and `len(body) / width == count`, then validate each value. This avoids overflow in `width * count`. Keyed lists compare adjacent validated keys. Check depth before entering each container.
4. A struct ends only at its supplied boundary. A partial tag, partial length or short payload fails the whole record. **A complete, permitted extra field is a field.** For instance, a zero-length odd field at the end is legal. STB records alone are not prefix-free. A frame reader must supply the intended record boundary.
5. Expose fields only after every check succeeds. The Go decoder returns a replayable sequence of `(tag, immutable value bytes)`. Nested structs and lists can be opened with `Decode` and `DecodeList`. The encoder takes ordered fields, writes fresh minimal tags and lengths, and validates all typed payloads before returning bytes. `EncodeList` constructs counts and item framing. Unknown payloads pass through byte-for-byte. Validation precedes application callbacks or signing.

## Proof for a fixed schema

Let **V(S)** be the values in the table, subject to the schema, size and depth bounds. A struct value is a finite tag-indexed record of present known values and unknown odd byte strings. An omitted optional has no entry. A union value is an ordinal/value pair. Map keys use the specified byte order. Let **B(S)** be the byte strings accepted under S. Define D by the decoder above and E by the grammar, traversing structs by increasing tag and keyed lists by increasing key.

**Unique parse.** U has one terminating byte position and unique base-128 digits on its accepted domain. LP therefore determines exactly one slice and one following cursor. Each record iteration consumes at least a tag and length. Counts and widths determine list boundaries. Known field types, enum ordinals and union selectors each determine a single interpretation. Structural induction on the bounded nesting tree gives a unique parse or rejection.

**Left inverse on bytes, E(D(b)) = b.** For a scalar, width, format, allowed bit patterns and value equality determine the original octets. UTF-8 and opaque bytes are preserved exactly. For a list or union, the induction hypothesis restores each child. The decoded count, selector and child lengths have unique minimal encodings. For a record, every present tag survives, including unknown odd tags, with its exact payload restored by induction or opaque copying. Strict tag order supplies the original traversal. The reconstructed lengths and concatenation reproduce the entire original slice. The empty record and empty list are distinct, type-specific base cases.

**Right inverse on values, D(E(v)) = v.** Each allowed scalar encodes to its defining representation. The constructor for each container writes the uniquely selected tag, ordinal, count or length, and exactly its children. The parser recovers the same children by induction. The bounds in V exclude values too large to encode. Thus E and D are inverses between V(S) and B(S). In particular, if D(a) = D(b), applying E yields a = b. If E(x) = E(y), applying D yields x = y. The Go field view implements this result using validated canonical payloads as its representation of child values.

**Scope of the even/odd guarantee.** With the same schema and signed context, the same bytes cannot carry two different full signed values. A change to an odd tag or its payload changes that full value and its encoding. An older application can still deliberately project away the extension. Under the fixture schema, both the empty record and hex `01 00` project to an empty set of known fields. The latter has one signed extension. These are concrete distinct inputs with identical projected meaning. Extension-aware forwarding, signature verification, message IDs and exact deduplication must retain the full signed bytes. Two schema choices can also give one payload two interpretations, for example bool true and u8 one. Bind the version, schema and message purpose in the signed context. An optional extension must be safe for a receiver to ignore. Authorization, payment constraints or any required change of behavior need a mandatory field or a new negotiated schema/version.

## Signatures and resource bounds

- **Signature coverage.** §2.4 defines the envelope signature over tags 0–119 and assigns tags 120 and 122 to the suite and signature. Generic odd-tag acceptance beyond 119 would admit data outside that signature. Proposed v1 rule: require exactly the specified suite at 120 and signature at 122, reject **every other tag above 119** at the envelope layer, and pin the expected suite independently. Verify the exact retained signed prefix. Define the message-ID exclusion set explicitly and test it. The generic codec does not make an envelope signature-policy decision.
- **Length extension.** A canonical record can be a proper prefix of a longer one. A transcript signature must cover the entire intended message with a fixed context and length. The existing [session signing code](../prototype/internal/ident/ident.go) wraps the domain, purpose and message in [four-byte length-prefixed parts](../prototype/internal/pqc/pqc.go). Within the frame limit, appending any signed octet changes the message length and signed input. An accepted signature on that changed input would require a failure of the signature assumptions or verifier coverage. Canonicity alone proves neither cryptographic security nor replay resistance. Use the versioned purpose and the replay checks specified by the application.
- **Memory and CPU.** The validator borrows immutable string slices. It never reserves an array based on a peer count or copies a field based on a declared length. It holds a cursor, schema index and possibly one previous key per active container. Per call, scratch space is O(depth) plus bounded varint work. Returned views retain their input. Encoding requires O(output size) storage, with a byte limit checked before growth. Go allocation metadata and builder capacity are outside wire-byte accounting. For a record of B bytes with M struct instances and at most F declared fields per struct, validation is O(B + M·F) at the fixed depth limit, including comparisons of adjacent keys. F ≤ 256. A session must still bound input buffering, concurrent frames, retained views, schema resolution and signature-verification work. The codec only bounds individual supplied values.

## Draft decisions needed for interoperability

1. Define signed value equality with extension bytes and presence. Freeze the verifier’s accepted envelope suffix and its message-ID input. Schema-specific parsing is also needed for body tag 22, whose outer type is bytes.
2. Specify map-key comparison, enum/union representation, packed element eligibility and the depth convention. This profile uses wire-payload ordering, ordinal selectors, fixed-width numeric packing and a root depth of 1. §6.1 says packed primitive, while §2.2 says packed numeric. The profile excludes packed bool. The embedding-specific i8 and bit packing in §7.1 still need wire assignments and padding rules.
3. Make schema maxima and unknown extensions compatible. A bound derived solely from the *declared fields* omits arbitrary permitted odd fields. An independent byte cap on the whole message bounds them. Specify the cap for standalone signed cards and for each transport context. Define any exact-size or cross-field constraints, such as ID width or a constant version, in the message schema/validator.
4. Specify the card-v2 tag table, signed context and version dispatch before migrating existing cards. The proofs here concern serialization, not migration or schema equivalence.

## Reproduction

From `prototype/` and with module downloads disabled:

```sh
GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOMAXPROCS=2 go test -p 2 -parallel=2 ./internal/stb
GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GOMAXPROCS=2 go test -p 2 -parallel=2 -fuzz=FuzzCodec -fuzztime=5m ./internal/stb
```

The [vector file](../prototype/internal/stb/testdata/vectors.tsv) contains 14 accepted and 32 rejected cases. Its tags and maxima are defined in [the test fixture](../prototype/internal/stb/stb_test.go). The native fuzzer rebuilds each accepted record from its decoded fields, compares independent input pairs for field equality versus byte equality, and generates fresh opaque odd fields from arbitrary input. It checks a fixed schema. The proof covers the profile subject to its stated preconditions.

**Observed on 2026-12-06, Go 1.27.1, the reference platform.** All 46 vectors and the package tests passed. Final package statement coverage was 90.8%. Two fuzz workers completed 49,242,251 executions in five minutes with zero failures. After adding the list accessors and an assertion rebuilding accepted list elements, the final target completed another 5,274,993 executions in 30 seconds with zero failures. Project-wide `go vet -p 2 ./...` passed, and `go test -p 2 -exec=/usr/bin/true ./...` compiled all project test binaries. Only the STB package tests ran. The full runtime suite opens network listeners and was outside this offline run.
