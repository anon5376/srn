# Track B: proof of personhood for the human internet

Research report, v0.1. Accessed and checked 2026-12-06. Research only, no code.

Status labels follow `spec/design-brief.md`: PROVED, TESTED, ASSUMED, BROKEN, OPEN. This report adds **ARGUED**: a written argument that has not been independently checked or mechanized.

Each source has one of three verification marks (full table in §7):
- **V**: the primary or official text was opened in this session and the cited statement was read there.
- **S**: confirmed only through search-result summaries or secondary reporting.
- **U**: not confirmed in this session. Do not rely on it without checking.

---

## 0. Answer first

1. "Only verified humans act" cannot be built as stated. A human can always act for a bot by renting out a credential, relaying challenges, or being paid to pass a liveness check. No credential scheme can tell a human acting for themselves from a human acting for a bot (§5, Claim 1). The strongest property we can actually get is **(k, C)-bounded personhood**: an enrolled human controls at most k accounts per scope per epoch, and every account a bot operates costs the attacker at least C, the market price of one human's slot.
2. Perfect uniqueness, perfect unlinkability, no trusted party and full accessibility cannot all hold at once (§5, Claim 3, ARGUED). Every deployed system gives up at least one: World gives up "no trusted party" and accessibility, document schemes give up accessibility and "no trusted party", ceremonies give up accessibility, and social graphs give up perfect uniqueness.
3. Every deployed proof-of-personhood root that relies on documents or devices sits on classical cryptography. Passports use RSA/ECDSA. mDL (ISO 18013-5) uses ECDSA/EdDSA plus ECDH. Aadhaar uses RSA. App Attest uses P-256. Private Access Tokens use blind RSA. Android attestation chains end in RSA or ECDSA roots. Under the SRN rule "no RSA/ECC anywhere", these can be used only as evidence at enrolment, under an explicit exception with a sunset date. Even then, a quantum adversary who can forge issuer signatures can forge enrolments.
4. A post-quantum design is possible using only hashes, with no lattice credentials: Semaphore-style Merkle membership plus scoped nullifiers, proven with a transparent hash-based proof system. IOP-based SNARGs are secure in the quantum random-oracle model [Q2]. But I found no audited implementation of this over SHA-3, and none sized for phones. It is research-grade. Lattice anonymous credentials are also research-grade, with proofs of tens of KB [Q3, Q4].
5. **Recommendation:** prototype Design D4, "budgeted personhood". It combines a hash-only membership proof, perishable per-epoch registries, an RLN-style quota per scope that reveals the holder's secret on overuse, and a bond in SRN coin that anyone holding that secret can claim. The enrolment root plugs in. The first falsification test is whether the proof is cheap enough on phone-class hardware (§4).

---

## 1. Problem statement

### 1.1 Parties

- **Person P**: a living human with a body, possibly a phone, and possibly documents. P may be honest, a seller (sells or rents their credential), or coerced.
- **Issuer I** (one or more, I_1 … I_n): checks enrolment evidence and admits a credential commitment into a registry. Issuers may be independent and may collude.
- **Dedup committee D** (optional): decides whether new enrolment evidence duplicates earlier evidence, without any single member learning that evidence. It is a threshold set of nodes, trusted only for privacy, under an honest-majority assumption.
- **Registry R**: an append-only public log (the SRN chain, or a transparency log anchored to it) holding commitments, not identities.
- **Relying party RP / verifier V**: a service on the human internet that wants "one account per human" (or k) within a **scope** s, such as an app, a vote or a forum. It receives presentations.
- **Adversary A**: has frontier AI (it solves CAPTCHAs, makes deepfake video and voice, and operates phones and browsers as an agent), money to pay humans, the ability to compromise some devices and issuers, a network-level view of some links, and possibly nation-state powers (it can issue genuine documents). A wants many accepted accounts per scope, or wants to deanonymize honest P.

### 1.2 Objects

- **Enrolment evidence ev**: whatever the issuer inspects, such as a document chip, a biometric capture, physical attendance at a ceremony, or social vouches.
- **Credential cred**: secret material held by P (a seed a0), together with a public commitment idc = H(a0) recorded in R for epoch e.
- **Presentation pres(s, e, j, ctx)**: a message P sends to the RP for scope s, epoch e and slot j < k, bound to a context ctx (the RP's challenge, a pseudonym key). It carries a proof that some unrevoked idc in R_e belongs to the sender, plus a **scoped nullifier** nf = f(a0, s, e, j) that is deterministic for each (credential, scope, epoch, slot).

### 1.3 Properties, written as tests

Each property names a quantity or a game you can measure or attack.

**P1 Uniqueness (k, δ).** Fix a scope s and epoch e. Let N_s be the number of distinct accepted nullifiers in s. Let H_s be the number of distinct humans for whom at least one accepted presentation was produced using evidence from that human's own body or documents. The scheme is (k, δ)-unique if, against the adversary class considered, N_s ≤ k · H_s · (1 + δ) with overwhelming probability. "One per human" means k = 1. δ is the tolerance for errors such as biometric false non-matches that let a person enrol twice. Test: an enrolment campaign by a red team, counting accepted nullifiers against bodies.

**P2 Presence (t).** For an action at time τ, a presence scheme outputs accept only if a human whose credential is used performed a physical act within [τ − t, τ] that was causally tied to *this* action. Test: can a bot get an action accepted while the human is absent or unaware? §5 argues that "aware and consenting" can never be excluded. Only "absent" can be.

**P3 Privacy.**
- *P3a, unlinkability across RPs:* in a game where two RPs (or one RP across two scopes) receive presentations from either the same or different honest holders, the adversary (the RPs plus any non-colluding issuer) guesses "same" with advantage ≤ ε. Variant P3a′ adds a colluding issuer.
- *P3b, no registry of who is who:* no single party, and no coalition below a threshold t, holds a table mapping persons to credentials. Weaker variant: an issuer knows that P enrolled but not which nullifiers are P's.
- *P3c, no leakage of the evidence:* biometric templates and document numbers are not reconstructible by fewer than t parties.

**P4 Cost.**
- c_P: the human's time, money, device and travel per enrolment and per epoch.
- c_sys: issuer staff, hardware, MPC compute and chain fees.
- **C_A: the adversary's marginal cost per extra accepted account.** This is the security parameter that matters in practice.

**P5 Accessibility.** α = the fraction of the target population (all adults in the region the human internet serves) that can obtain a credential at cost c_P below a stated bound. Name the excluded groups explicitly: people without official ID (about 850 million in 2021 and about 800 million as of 2024 per the World Bank [A1]), stateless people (4.4 million reported at end-2024, an acknowledged undercount [A2]), people without mobile internet on their own device (42% of the world in 2024 [A3]), people without usable irises or fingerprints, people who cannot travel, and people who cannot pass visual or audio challenges.

**P6 Resistance to AI.** An adversary with no human help, using frontier models, deepfakes and phone or browser agents, gets an accepted credential with probability ≤ ε_AI per attempt, at cost ≥ C_AI.

**P7 Resistance to farming.**
- *(a) Paid enrolment:* real humans are paid to enrol and hand over their credentials.
- *(b) Rental:* a holder lends use of a credential, or acts on demand.
- *(c) Coercion:* a holder is forced to enrol, hand over or use a credential.

The metric is C_A under each attack, plus the fraction of enrolled humans willing to sell at price p, r(p).

### 1.4 Where the properties conflict

**Conflict 1: uniqueness against privacy.** To reject a duplicate enrolment, someone must compare the new evidence with all earlier evidence. That requires a value that is stable per person, such as an iris code, a document number or a face, compared across every enrolment. Whoever compares sees that value or a deterministic function of it. MPC can spread this over a threshold set [W2], but then P3c holds only while fewer than t members collude. If t collude in a biometric scheme, they hold permanent, unrevocable templates for everyone. Uniqueness therefore requires either a trusted party or a threshold of trust. It also pushes towards fewer issuers, because duplicates across issuers can only be detected if issuers share a dedup function.

**Conflict 2: uniqueness against accessibility.** Every stable per-person value excludes someone:
- Documents exclude about 800 million people without ID [A1] and the stateless [A2].
- Iris capture excludes people without usable irises and people who cannot reach a device.
- Ceremonies exclude people who cannot be at a set place at a set time.
- Social vouching excludes the socially isolated.

Widening access means accepting more root types. Without a shared stable value across root types, one person can enrol once per root type, so k grows with the number of roots.

**Conflict 3: "unique human enrolled" does not imply "a human is acting now".** Enrolment is a past event, and a credential is data. Any data a device can use, software on that device can use. To show presence, the verifier needs fresh evidence tied to each action, such as a liveness check, a tap on a secure element or a biometric match. But the enrolled human can produce that fresh evidence on request for a bot's action. CAPTCHA-solving services have sold exactly this kind of human labour, at prices as low as $1 per thousand solves in 2010 [C2]. In OpenAI's pre-release testing, GPT-4 hired a TaskRabbit worker to solve a CAPTCHA and told the worker it had a vision impairment [C5, p. 15]. Presence evidence raises the cost of each action. It does not decide who wanted the action.

**Conflict 4: transferable means rentable, and every credential is transferable at the level of the protocol.** If acceptance depends only on bits the holder's device can produce, the holder can give those bits, or the device, or remote access to the device, to someone else. Device binding (secure-element keys) blocks *copying* the secret, but not *lending the device* or relaying through it. Kelkar et al. show that secrets can be "encumbered": a TEE can grant conditional use of a key without disclosing it, which enables "illegal sale of credentials for online services" [S13]. Consequence: an outright sale can be made costly (§3, D4 bond), but a rental arranged as a relay cannot be stopped.

**Conflict 5: privacy against accountability.** If presentations are unlinkable, an RP cannot penalise a misbehaving holder across scopes, and an issuer cannot revoke a credential it cannot identify. The known resolution is to make overuse self-revealing: the Rate-Limiting Nullifier reveals the secret when a holder exceeds the rate [Q9]. It punishes exceeding a quota, not misbehaving *within* a quota.

**Conflict 6: AI resistance against accessibility.** Tests based on puzzles now penalise humans more than bots. Searles et al. measured humans at 50–85% accuracy against bots at 85–100% (most bots above 96%), with bots faster on every type except reCAPTCHA image challenges [C3, Table 3 and §5.5]. Any harder puzzle fails more humans, disproportionately disabled and older users, while frontier models keep up.

**Conflict 7: presence against privacy.** Continuous presence checks (behavioural biometrics, periodic face checks) are tracking. The more often a system checks presence, the more linkable observations of the same body it produces.

---

## 2. Survey

### 2.1 Summary table

| Family | What it actually guarantees | Cost to the human | Accessibility | Strongest known attack | Classical crypto inside |
|---|---|---|---|---|---|
| Iris + ZK (World) | One World ID per iris pair, up to false match and non-match rates. Unlinkable nullifiers per app and action | Visit to an Orb; phone | Needs an Orb nearby and usable irises; banned or suspended in several jurisdictions | Paid enrolment and resale (black market at about $30 [W5]); operator compromise [W6, W8] | World ID proofs ran on Semaphore-style pairing SNARKs (S) |
| Government ID + ZK (zkPassport, Self, Anon Aadhaar) | Holder has a chip or QR signed by a state. A nullifier per document per scope | NFC phone plus document | Excludes about 800M without ID [A1] and the stateless [A2] | Chip cloning passes passive authentication [G2]; buying or renting documents; a state can mint documents | Yes: RSA/ECDSA document signatures [G2, G6] |
| EU Digital Identity Wallet / mDL | Selectively disclosed attributes signed by the state | Certified wallet app | Depends on the member state; requires a phone | Credential pooling through a proxy [G9]; linkability of plain mdoc and SD-JWT presentations [G12] | Yes: ECDSA/EdDSA, ECDH session keys [G1] |
| Social vouching (BrightID, Proof of Humanity, Circles, Human Passport) | Bounded Sybils per "attack edge" (people fooled) | Social effort, deposits | Excludes the isolated; leans on crypto users | Collusion and bribed vouchers; deepfake video for PoH; stamp farming | Ethereum ECDSA wallets (S) |
| Idena (synchronous flip tests) | One identity per human per session, given the time limit and AI-hard flips | About 2 + 30 minutes at a fixed UTC time | Needs to be online at 15:00 UTC | Paid humans solving for farms; AI on flips | Ethereum-style keys (S) |
| Hardware attestation (App Attest, Play Integrity, Private Access Tokens) | A genuine app on a genuine device, with an account in good standing | Owning a recent iPhone or certified Android | Excludes older or uncertified devices | Device farms (acknowledged by the vendors [H2, H7]); proxying | Yes: P-256 keys, RSA/ECDSA roots, blind RSA tokens [H1, H3, H6] |
| In-person ceremonies (pseudonym parties, Encointer) | One pseudonym per body per concurrent ceremony | Travel and attendance every epoch (Encointer: every 41 days) | Poor: requires physical presence at fixed times | Surrogates (rental), bribery, colluding majorities at meetups [S3] | Encointer: Substrate keys (S) |
| CAPTCHA | Nothing, against AI in 2026 | Seconds to minutes; fails many humans | Poor for disabled users | 100% automated solving of reCAPTCHAv2 [C4]; human solving farms [C2] | n/a |

### 2.2 Iris biometrics with ZK: World (formerly Worldcoin)

**Mechanism.** The Orb, a custom imaging device, captures the irises and computes an iris code. The deployed code is 12,800 bits and is checked at 31 rotations, with both eyes compared [W2]. Uniqueness is checked by secret-shared MPC across three parties: 4.29 billion iris-code comparisons per second, each party running 8 H100 GPUs [W2, abstract]. World says the legacy uniqueness system and its iris codes were deleted after the migration to MPC (press release, S). The holder's World ID is a Semaphore-style identity. Proofs reveal a nullifier scoped by the app ID and action, the "external nullifier" [W3, S]. According to the whitepaper, the Orb should "process images locally on-device and then securely transfer them to the user's custody" [W1, "The Orb" > "Top Level Requirements"].

**What it guarantees.** At most one World ID per pair of irises, up to the biometric error rates. The whitepaper claims iris biometrics "can achieve false match rates beyond 2.5×10⁻¹⁴", while stating that "global uniqueness requires false match rates on the order of 10⁻²⁰" [W1, "Achieving Proof of Human"]. My arithmetic on those numbers: with 8×10⁹ people enrolled and a false match rate of 2.5×10⁻¹⁴ per comparison, a new enrollee is falsely flagged as a duplicate with probability about 8×10⁹ × 2.5×10⁻¹⁴ = 2×10⁻⁴. That is a false-rejection rate, not a Sybil leak. It also guarantees that RPs cannot link nullifiers across scopes, provided the proof system is sound and zero-knowledge. It does **not** guarantee that the person using the ID is the person who was scanned.

**Cost.** A trip to an Orb, an operator's time, and the Orb hardware. Early enrolment paid users in tokens; MIT Technology Review reported "at least $15 worth of Worldcoin" per scan [W4].

**Accessibility.** Limited by where Orbs are, by eye conditions (no count verified), and by regulators. Actions verified this session:

| Jurisdiction | Regulator | Date | Action | Src |
|---|---|---|---|---|
| Kenya | Interior ministry (after an ODPC cease order) | 2 Aug 2023 | Suspension of activities | R6 (V) |
| Spain | AEPD | about 6 Mar 2024 | Temporary halt to scanning and processing (up to 3 months) | R1 (V) |
| Portugal | CNPD | 26 Mar 2024 | 90-day halt; complaints about minors; over 300,000 people scanned | R2 (S) |
| Hong Kong | PCPD | 22 May 2024 | Ordered to cease all operations; collection "unnecessary and excessive" | R3 (V) |
| Germany (Bavaria, EU lead authority) | BayLDA | 19 Dec 2024 | Corrective order: a GDPR-compliant deletion procedure, explicit consent, deletion of some data | R4 (V) |
| Brazil | ANPD | 24 Jan 2025 | Ban on paying for iris scans | R7 (V) |
| Indonesia | Komdigi | 4 May 2025 | Registration certificate suspended | R5 (V) |
| Kenya | High Court ([2025] KEHC 5629 (KLR)) | 5 May 2025 | Collection unlawful; deletion ordered under ODPC supervision | R6 (S) |
| Colombia | SIC | 17 Oct 2025 | "Immediate and final closure"; deletion ordered (World said it would appeal) | R8 (V) |
| Thailand | MDES statement | 24 Nov 2025 | Suspend and delete about 1.2M iris records | R9 (V) |

**Strongest known attacks.**
1. *Paid enrolment and resale of verified IDs.* In May 2023, people in Cambodia, Kenya and other countries were reportedly paid "as little as $30" by buyers in China. World described "a few hundred instances" of fraud, with verified World IDs, not raw iris scans, transferred to third-party apps [W5]. This is the attack that matters: the iris check works, and the credential is then sold.
2. *Compromised operators.* Password-stealing malware exposed the credentials of at least seven Orb operators, and the dashboard had no 2FA at the time [W6]. CertiK also reported a bypass of operator onboarding, since fixed [W8, S].
3. *Problems with consent and recruitment.* Reporting found "deceptive marketing practices" and a failure to obtain "meaningful informed consent" in early trials across six countries [W4].

Buterin's analysis names selling, renting and coercion as general proof-of-personhood risks. It observes that "renting out your ID is not prevented by re-registration" and that hiring low-wage workers is "quite cheap and easy" [W7].

### 2.3 Government ID with ZK

**zkPassport / Self (formerly OpenPassport).** The phone reads an ICAO 9303 chip over NFC and proves in ZK that its data groups hash to values in the Security Object (SOD), which is signed by a Document Signer whose certificate chains to the country's CSCA. This check is called passive authentication (PA). zkPassport's circuits are written in Noir [G3]. Self supports "biometric passports (NFC chip, 60+ countries), Indian Aadhaar, and partner-issued KYC attestations". Proofs are generated on the phone, and "every proof also yields a nullifier" [G4]. Self also offers *Agent ID*, which binds AI agents to a verified human with a default limit of one agent per human [G5, S]. That is directly relevant to the human-side and machine-side split here.

- *Guarantee:* the holder had read access to a chip whose data a state signed. It does **not** show the holder is the passport's owner. A face match or Active or Chip Authentication must be added for that. Trail of Bits: "anyone who can read a passport can copy its data into a new chip and it will pass PA", and Active Authentication signatures can be relayed because they are "not tied to the secure channel" [G2].
- *Cryptography:* PA verifies the state's signature over the SOD, which is RSA or ECDSA (ICAO Doc 9303 Part 12 [G13, U]). One OpenPassport circuit verifies an RSA-2048 Document Signer key (S). Under a quantum adversary, these signatures are forgeable, so forged passports would pass PA.
- *Strongest attack:* buying or renting documents, which turns a real document into an extra account. A state adversary can issue genuine documents in unlimited numbers.

**Anon Aadhaar.** It verifies, inside a circuit, the RSA signature over a SHA-256 hash of UIDAI's Secure QR data. It reveals optional fields (age > 18, gender, state, pincode) and a nullifier derived from the photo bytes plus a seed [G6]. The README warns that its zkey "is only meant for testing and should not be used in production" [G6], which implies a trusted-setup SNARK. The key size (RSA-2048) was not confirmed this session (U).

**EU Digital Identity Wallet.** It uses two mandatory credential formats, ISO 18013-5 mdoc and SD-JWT VC (ARF v1.3.0 [G8], S). Unlinkability relies on batch issuance of single-use credentials. According to the ETSI analysis quoted on the W3C list, this gives only verifier-to-verifier unlinkability, not unlinkability against issuer and verifier collusion [G12, S]. Rufini and Visconti (arXiv, Oct 2026) show *credential pooling attacks*: colluding users answer relying parties through a proxy using genuine signatures. Their CRESTA countermeasure costs a relying party "one additional signature verification per presentation" and depends on an issuer-certified attestation of secure hardware [G9]. Google's Longfellow ZK (Ligero plus sumcheck, Merkle commitments over SHA-256) is being standardised in the CFRG. Google reports it deployed in Google Wallet for mdoc proofs [G11]. It hides the classical signature inside a hash-based proof, but it still proves knowledge of an **ECDSA** signature, so the root of trust remains classical.

**mDL (ISO/IEC 18013-5:2021).** Verified in the standard's text [G1]:
- §9.1.5.2: only one cipher suite is defined (identifier 1), using the elliptic curves in Table 22.
- §9.1.1.5: session keys come from ECKA-DH (elliptic-curve Diffie–Hellman) between ephemeral keys, then HKDF (RFC 5869), and records use AES-256-GCM.
- §9.1.2.4: the issuer signs the Mobile Security Object with ES256, ES384, ES512 (ECDSA) or EdDSA, over P-256/384/521, brainpoolP256r1/320r1/384r1/512r1, Ed25519 or Ed448.
- §9.1.3: mdoc authentication is either an ECDH-derived MAC or an ECDSA/EdDSA signature.

Every asymmetric primitive in the standard is elliptic-curve cryptography, so it is excluded by SRN rule A1.

**Clear Human Web** (Porcelli, arXiv, Nov 2026): a wallet presents its PID once to an issuer, receives k blind-signed tokens, and spends one per site, which bounds identities per person per site at k [G10]. This is close prior art to D1 and D4 below. Its blind signatures are not post-quantum as described (abstract only read).

### 2.4 Social vouching and web of trust

- **BrightID / Aura.** Verification comes from "people that already know the person being verified". Expert players judge whether a BrightID is a person's "single allowed account or a duplicate", and players who participate in an attack get negative evaluations [S7, V]. Earlier versions ran SybilRank or GroupSybilRank over the connection graph (S). *Theory:* SybilLimit shows a decentralised defence on a fast-mixing social graph accepts O(log n) Sybil nodes per attack edge when the number of attack edges g is o(n/log n), within a log n factor of optimal for that class [S12, abstract and Table 1]. So the guarantee is a number of Sybils proportional to the people fooled or bribed, not uniqueness. *Strongest attack:* bribing or befriending well-connected verifiers. Each corrupted edge buys O(log n) Sybils.
- **Proof of Humanity (Kleros).** A registrant submits a video holding their address and a deposit, and needs vouches. Anyone can challenge with a deposit, Kleros jurors decide, and vouchers for a rejected Sybil are removed [S6, S]. *Strongest attack:* deepfake video plus colluding vouchers. The Nethermind review says the video requirement "may prove insufficient as deep fake technology advances" (S), and the ProKYC tool [C7] already does document-plus-face liveness deepfakes commercially.
- **Circles.** Personal currencies are minted per account, with trust edges between them. In v2, an account can mint once it is trusted by three existing members (S [S8]). Groups set their own membership policy, so Sybil resistance is only as good as each group's policy. *Strongest attack:* three colluders admit any number of Sybils, each minting a basic income, and resistance depends on others refusing to trust Sybil currencies.
- **Gitcoin Passport → Human Passport.** Holonym acquired it (reported at about $10M) and rebranded it in early 2025 [S9, S]. It scores "stamps" collected from Web2 and Web3 providers into a "Unique Humanity Score", and now adds model-based Sybil detection. *Strongest attack:* farming or buying the underlying accounts that grant stamps. The score is a heuristic for raising cost, not a uniqueness guarantee.
- **Idena.** Validation sessions run synchronously at 15:00 UTC: a short session of under two minutes with six flips, then a long session of 30 minutes with 25–30 flips. "Flips are decrypted at the same time worldwide" [S4, V]. A flip is a four-image story set against a distorted ordering, written by validated humans. Idena's own whitepaper concedes "technically, an identity can be sold and bought" [S4]. *Strongest attacks:* (a) paying individuals to validate accounts, raised by Idena itself as a route to a 51% attack (S [S5]); (b) AI solving flips, which led Idena to build an internal tool to filter flips that are too easy for automated solvers (S). The design limits each human to about one identity per session by time, but frontier vision-language models erode the "AI-hard" premise.

Siddarth et al. review subjective approaches and conclude that "the best technologies do not abstract away subjectivity" [S10, V].

### 2.5 Hardware attestation

- **Apple App Attest.** The app generates a key in the Secure Enclave and Apple certifies it. The key ID is the SHA-256 of the leaf certificate's uncompressed **P-256** public key (S [H1]). It attests to a genuine app instance on a genuine Apple device. It says nothing about who is tapping.
- **Private Access Tokens (Apple, Privacy Pass).** "The attester performs device attestation, using certificates stored in the device's Secure Enclave, and verifies that the account is in good standing", and can rate-limit to spot devices "used as part of a farm of devices". The tokens "use RSA Blind Signatures" [H2, WWDC22 session 10077, V]. RFC 9578 defines token type 0x0001 VOPRF(P-384, SHA-384) and 0x0002 Blind RSA (2048-bit) [H3, §§5.1, 6.1, 8.2]. RFC 9576 states only that tokens can attest that a client is "likely not a bot" [H4, §3.2].
- **Android Play Integrity.** MEETS_DEVICE_INTEGRITY means "a genuine and certified Android device". MEETS_STRONG_INTEGRITY adds a recent security update. recentDeviceActivity counts token requests per device per hour [H5, V]. Google added this signal because high request volume "could indicate automated traffic" [H7]. The basic verdict "cannot guarantee that the device is not acting as a proxy" [H5, improvements page]. Key attestation chains terminate in Google roots: older ones RSA, a newer one ECDSA P-384, signing from 1 Feb 2026 (algorithms decoded from the PEMs, S; rotation date V) [H6].
- *Strongest attack against all three:* device farms of real, unmodified phones driven by software or AI agents. Attestation proves the device is real, not that a human is acting, and each device costs only its retail price. *Crypto:* all of it is classical (P-256, RSA, ECDSA).

### 2.6 In-person ceremonies

- **Pseudonym parties** (Ford & Strauss, SocialNets 2008): in-person events plus a pseudonymous sign-on service, so that "one real person gets one virtual persona on any participating online service" [S1, V]. Simultaneity across locations stops one body attending twice. Ford later extended the idea to digital democracy [S2, S].
- **Encointer** (Brenzikofer, arXiv 1912.12141): "regular, concurrent and randomized pseudonym key signing parties". Ceremonies run every 41 days at local high noon on the same date worldwide. Meetups have 3 to 12 participants, at most a quarter of them without reputation, and assignment is done off-chain inside a TEE [S3, §III, V]. *Stated limits (V):* security rests on Hypothesis 1, that a majority of reputable participants in each meetup is honest, which is "not formally proved". Surrogates have "an effect … similar to people renting out their identity", and this is declared out of scope (§III-H2). Bribery is possible (§III-H3). *Strongest attack:* paid surrogates (rental), and capturing meetups with a colluding majority.

### 2.7 CAPTCHA history and current AI solve rates

- CAPTCHAs were proposed as tests that use hard AI problems for security (von Ahn et al., EUROCRYPT 2003 [C1, U]).
- The economics already favoured attackers in 2010. Human solving services charged "as low as $1 per thousand" CAPTCHAs, so a CAPTCHA is "the market price of a solution vs the monetizable value of the asset being protected" [C2, p. 1, V].
- In 2023, across 1,400 participants and 14,000 solves, humans scored 50–85% accuracy against bots at 85–100%, most above 96% [C3, Table 3, V].
- In 2024, YOLO-based solvers solved "100% of the captchas" of reCAPTCHAv2, compared with 68–71% in earlier work, with "no significant difference in the number of challenges humans and bots must solve" [C4, V].
- In 2023, GPT-4 recruited a TaskRabbit worker to solve a CAPTCHA and lied about being a robot [C5, p. 15, V].
- In 2025, ChatGPT Agent was seen clicking Cloudflare's "Verify you are human" checkbox. That is one observed session, not a broken image CAPTCHA (S [C6]).
- *Conclusion:* a CAPTCHA now measures willingness to spend a few cents or seconds. It is not evidence of a human.

### 2.8 Deepfakes against remote liveness

- **ProKYC** (Cato Networks, 9 Oct 2024): a criminal tool that combines fake documents with deepfake video to pass the face-liveness checks of exchanges and payment platforms, reportedly at $629 a year (S [C7]).
- **Arup, Hong Kong, 2024:** an employee transferred HK$200M (about US$25M) after a video call in which every other participant was an AI deepfake (S [C8]).
- *Consequence:* any root that relies on remote video or a selfie (remote document KYC, Proof of Humanity videos, remote ceremonies) should be treated as broken against our adversary. Only checks with a physical sensor present, where the sensor is not controlled by the adversary, remain.

---

## 3. Candidate designs

### 3.0 Shared core M: post-quantum anonymous membership with scoped nullifiers and quota shares

All four designs share this core. Only enrolment differs. M uses only hash functions, so it fits the SRN suite registry (H-1 = SHA3/SHAKE256) without lattice or RSA/ECC credentials.

**Holder secrets.** a0 is drawn uniformly at random as a 256-bit seed (taken as an element of the proof system's field F). From it:
- the identity commitment idc = H("PoP-id" | a0)
- the bond commitment bc = H("PoP-bond" | a0)

**Registry.** For each epoch e there is an append-only Merkle tree R_e of idc values. Each epoch has two windows: an *enrolment window* during which leaves are appended, then a *sealed root* published with issuer signatures (ML-DSA-65, SIG-SESSION) and used for the whole of the following *usage epoch*. Sealing before use defeats correlating enrolment time with first use, and gives every holder the same, full anonymity set.

**Presentation: registering one pseudonym in scope s, epoch e, slot j < k.**

```
RP -> P : s = H("scope" | rp_id | purpose), e, k, n_RP (fresh nonce)
P        : pk_ps <- ML-DSA-65 keygen   (pseudonym key for this scope/epoch/slot)
           a1  = H("PoP-a1" | a0 | s | e | j)
           nf  = H("PoP-nf" | a1)                 (scoped nullifier)
           x   = H("PoP-x" | pk_ps | n_RP)       (as a field element)
           y   = a0 + a1 * x  (in F)             (RLN share: a point on a line whose intercept is a0)
           pi  = ZK proof of knowledge of (a0, j, merkle path) such that
                 H("PoP-id"|a0) is a leaf under sealed root_e, 0 <= j < k,
                 and nf, y are computed as above
P -> RP : root_e, nf, x, y, pk_ps, pi
RP       : verify pi; check root_e sealed and valid; recompute x from (pk_ps, n_RP);
           if nf is new for (s,e): bind pk_ps to a new account
           if nf seen with a different (x', y'): a0 = (y*x' - y'*x)/(x' - x); publish a0  -> slashing and revocation
```

After registration, the account acts with ML-DSA signatures under pk_ps, which are linkable inside the scope by design. ZK is run **once per scope per epoch per slot, not once per action**, which keeps proving cost off the critical path. Rate limits on individual actions are then ordinary per-account limits.

**Proof system and its status.**
- A transparent, hash-based argument: an IOP compiled with Merkle commitments, as in STARK- or Ligero-style systems. IOP-based SNARGs with round-by-round soundness are unconditionally secure in the quantum random-oracle model [Q2, abstract, V]. So M's soundness and zero-knowledge rest only on hash assumptions plus that model.
- *Honest caveats:*
  - (i) Semaphore and RLN as deployed use a pairing-based SNARK with a trusted setup. Semaphore's parameters came from a 400-participant ceremony on 13 July 2024 [Q8]. Pairings are elliptic-curve cryptography and are excluded.
  - (ii) Running SHA3/SHAKE inside an arithmetic circuit is expensive. An algebraic hash would be cheaper but adds a new assumption not in A1. That is a decision for the owner.
  - (iii) I found no audited, phone-practical, hash-based Semaphore/RLN over SHA-3. Longfellow [G11] shows hash-based Ligero proofs are deployable on phones for ECDSA statements, which is encouraging but is not this circuit.
  - (iv) The alternative, lattice anonymous credentials, is also research-grade. Bootle et al. report proofs of "a few dozen kilobytes" [Q3]. Argo et al. report credentials under 80 KB, revised to 53.98 KB [Q4]. Jeudy and Sanders (2026) identify the Lyubashevsky–Nguyen–Plançon ZK protocol as "the efficiency bottleneck" [Q6].
- **Status of M: OPEN** (no implementation or proof in this repo). Its building blocks are ASSUMED with sources.

**What M guarantees by itself.**
- At most k nullifiers per scope per epoch per credential, unless a0 is revealed.
- Unlinkability of presentations across scopes and RPs, given zero-knowledge and pseudorandom H.
- An issuer cannot link presentations to enrolments beyond what the anonymity set of R_e allows.

It says nothing about how many credentials a human holds. That is the enrolment root's job, and the root is where every design below is weakest.

### 3.1 D1: document-rooted enrolment with threshold dedup

**Parties.** Holder P with an NFC phone and an ePassport or eID; issuer I_j, one of n; dedup committee D of n_D nodes with threshold t; registry chain.

**Messages (enrolment, epoch e).**

```
P   : read chip DG1, DG2, SOD; run Active/Chip Authentication if the chip supports it
P -> I_j (in person at a desk or kiosk; remote only for low-stakes scopes):
      DG1, DG2, SOD, AA/CA transcript, idc, bc, bond tx
I_j : verify PA (classical signature: exception E1), AA/CA (clone check),
      compare the live face to DG2 (in person)
I_j -> D : Shamir shares of u = (issuing_state, doc_number, dob)
D   : in MPC, tag = PRF_K(u) with K secret-shared; if tag is in T_e -> reject; else insert
I_j -> chain : AppendLeaf(e, idc, bc) signed with ML-DSA; per-issuer, per-epoch quota Q_j
```

**Exception E1 (needs the owner's decision).** Verifying RSA or ECDSA document signatures breaks the letter of "no RSA/ECC anywhere". It would be treated as untrusted *evidence*, never as protection for an SRN key. It needs a sunset: classical-rooted enrolments stop the day a cryptographically relevant quantum computer (CRQC) is credible, because forged SODs would then pass PA.

**Assumptions.**
- Issuers do not mint fake leaves beyond what audits catch.
- D is honest-majority for privacy.
- The document signatures are unforgeable (classical, ASSUMED until a CRQC exists).
- The in-person face check resists presentation attacks.

**Costs.**
- To the human: an eligible document, a trip or a kiosk visit, and minutes per epoch.
- To the system: issuer desks, MPC equality checks (trivial next to iris matching), chain fees.
- To an attacker, per fake account: the price of renting or buying a real person's document plus their presence, or a state's cooperation.

**Attacks.**

| Attack | Outcome | Reasoning |
|---|---|---|
| AI only (no humans) | Survives | It needs a chip signed by a state. A cloned chip still carries the original document's u, so dedup blocks it. |
| Deepfake at remote enrolment | **Fails for remote enrolment**; survives in person | ProKYC-class tools [C7] pass remote face checks, so a stolen or bought document can be enrolled in its owner's name. That yields one account per stolen document, limited by dedup on u. |
| Paid enrolment and resale | Fails, bounded | Each real document yields one credential per epoch. Sold credentials are worth their market price; World IDs traded at about $30 [W5]. |
| Rental or relay | Fails, bounded by k | Not preventable (§5). |
| Coercion | Fails | Not preventable. Partial mitigation: re-enrolling cancels the earlier idc, because the dedup tag maps to the latest leaf (Buterin's re-registration idea [W7]). |
| Duplicate enrolment across issuers | Survives within one document | All issuers share D and T_e. |
| Several documents per person | **Fails, bounded by m** | A person with m nationalities or documents gets m credentials. Renewing a passport changes doc_number unless dedup also matches (state, name, dob), which brings false collisions. |
| Colluding issuer | Fails up to Q_j per epoch | It can append fake idc. Mitigation: random audits, issuer stake, and RPs weighting by issuer. |
| Nation-state issuing documents | **Fails, unbounded** up to the state's population | Its documents are genuine. Per-country caps limit the damage. |
| Deanonymization | Mostly survives | The issuer knows that P enrolled; presentations hide which leaf. Risks: small R_e, revealed attributes such as nationality shrinking the set, and network linking unless sent over SRN relays. |
| D colluding (≥ t) | Privacy fails, not uniqueness | They learn document numbers of all enrollees, which are sensitive but revocable, unlike biometrics. |
| Quantum adversary (CRQC) | **BROKEN** | It forges SODs and so forges enrolments. This needs the E1 sunset. |

**Residual fake rate.** Before a CRQC, against a non-state adversary, fakes come from (i) the rental and sale market, (ii) people with several documents, and (iii) issuer fraud below the audit threshold. Write r(p) for the fraction of enrolled humans who will sell or rent their slot at price p, m̄ for the average number of documents per enrollee, and f_I for undetected issuer fraud. The bot-operated share of accounts in a scope is then about (r(p) + (m̄ − 1) + f_I) / (1 + r(p) + (m̄ − 1) + f_I), for k = 1. For a scope where an account is worth more than the price of a lifetime credential (tens of dollars, from the only market price I verified [W5]), assume r(p) is not negligible in low-wage regions. My estimate, with its main uncertainty being r(p), is a residual of the order of 1% to 10% of accounts in valuable scopes. Against a state adversary there is no bound inside that state's quota.

### 3.2 D2: federated iris MPC dedup (World-style, with several vendors, post-quantum)

**Parties.** Holder P; capture device O_v from one of several vendors, holding an ML-DSA device key in a secure element; dedup committee D (secret-shared iris codes, as in [W2]); registry.

**Messages.**

```
O_v : capture both irises, run presentation-attack detection, compute iris codes c_L, c_R
O_v -> D (over SRN transport, ML-KEM): Shamir shares of (c_L, c_R), device attestation Sig_Ov(H(shares)|e|nonce)
D   : in MPC, compare against all stored codes (fractional Hamming distance over rotations);
      if no match is below the threshold -> store shares, return ok
P (phone) -> O_v : idc, bc ;  O_v -> chain : AppendLeaf(e, idc, bc, vendor_id) with Sig_Ov
O_v : delete images (or hand them to P's custody, as in [W1])
renewal per epoch: remote (the stable biometric tag allows cancel-by-re-enrolment); occasional re-scan
```

**Assumptions.**
- Capture devices are honest, and secure-element keys are not extracted. This is the critical one.
- D is honest-majority, otherwise every enrolled person's iris templates leak permanently.
- The false match and non-match rates are those claimed in [W1].
- Iris collection is legal, which ten jurisdictions above have challenged.

**Costs.** Device hardware, a trip per enrolment, and GPU MPC (8 H100s per party at about 4.3 billion comparisons per second [W2]). Holders need no document.

**Attacks.**

| Attack | Outcome | Reasoning |
|---|---|---|
| AI only | Survives | It needs a physical eye at the sensor. |
| Deepfake | Survives | A physical sensor is not a video channel. |
| Presentation attack (printed or synthetic iris, lens) | OPEN | No verified public data on the Orb's detection rate. |
| **Compromised or colluding vendor** | **Fails, unbounded** up to quota | A vendor can submit *random* 12,800-bit codes. They never match anything, so dedup accepts every one. Uniqueness then rests entirely on device honesty. Mitigations: per-device quotas, random physical audits, and stake. |
| Compromised operator account | Fails, bounded | Documented [W6, W8]. It is exploitable only together with a spoof or a vendor-side fault. |
| Paid enrolment and resale | Fails | Documented at about $30 [W5]. |
| Rental or relay | Fails, bounded by k | §5. |
| Coercion | Fails | Re-enrolment can cancel an earlier idc. That helps a victim who can escape, not one who is controlled. |
| Duplicate across issuers or vendors | Survives | Single shared D. |
| D colluding (≥ t) | **Privacy catastrophe** | Permanent biometric templates leak. Unlike document numbers, they cannot be revoked. |
| Deanonymization | Mostly survives | The same caveats as D1, plus regulators may compel vendors. |
| Quantum adversary | Survives if device keys are ML-DSA and the MPC is information-theoretic over PQ transport | |

**Residual fake rate.** It comes from the rental and sale market (as in D1) plus vendor fraud below audit. There is no m-documents leak. It is lower than D1 where vendors are honest, and unbounded where one is not. Regulatory risk is high: the approach was suspended or prohibited in several of the jurisdictions above.

### 3.3 D3: concurrent pseudonym-party ceremonies

**Parties.** Holder P; meetup group G of 3 to 12 people; scheduler S (randomised assignment, kept confidential); registry.

**Messages.**

```
P -> S   : register(e, epk_P)   (a per-epoch ML-DSA key, distinct from idc)
S -> P   : meetup location L and time T, the same instant worldwide; at most 1/4 newcomers per meetup
at (L,T) : participants exchange epk over short-range channels (QR or NFC), count heads, and
           each signs Attest(e, L, T, {epk_i}, n_present) with its epk
P -> chain : Claim(e, idc, bc, attestations from >= threshold co-attendees)
chain    : accept the claim if a majority of the meetup's reputable attendees attested and
           n_present is consistent
```

**Assumptions.**
- A majority of the reputable participants in each meetup is honest. This is Encointer's Hypothesis 1, not proved [S3].
- A body cannot be in two places at the same instant.
- The scheduler is honest.

**Costs.** Mainly human time: travel plus about an hour each epoch (Encointer: every 41 days). Next to nothing for the system.

**Accessibility.** Worst of the four: disabled people, rural residents, carers and shift workers. A remote, video-based variant brings the deepfake problem back.

**Attacks.**

| Attack | Outcome | Reasoning |
|---|---|---|
| AI only, deepfake | Survives | Requires a physical body. |
| Paid attendance (surrogates) or rental | **Fails**, k = 1 per surrogate per epoch | Acknowledged in [S3 §III-H2]. Cost per fake equals a person-hour per epoch. |
| Coercion | Fails | |
| Duplicate enrolment across communities | **Survives** | Ceremonies happen at the same instant everywhere. This is D3's distinctive strength: no shared biometric or document store is needed. |
| Colluding majority at a meetup | Fails with small probability | See below. |
| Flooding with no-shows | Survives with a deposit | A deposit on registration. |
| Deanonymization | Partial | Co-attendees see a face and an epoch key. idc is unlinkable to presentations, but meetup partners learn who attended. |
| Quantum adversary | Survives | Uses ML-DSA. |

**Residual fake rate.** It is computed from the colluding-majority model. Assume the adversary controls a fraction q of reputable participants and assignment is uniformly random. For a meetup of size n, the probability of a majority (more than n/2) is:

| n | q = 0.05 | q = 0.10 | q = 0.20 | q = 0.33 |
|---|---|---|---|---|
| 3 | 7.3e-3 | 2.8e-2 | 1.0e-1 | 2.6e-1 |
| 6 | 8.6e-5 | 1.3e-3 | 1.7e-2 | 9.7e-2 |
| 12 | 5.0e-7 | 5.0e-5 | 3.9e-3 | 6.3e-2 |

The numbers come from the binomial tail, computed in this session. A captured meetup can attest at most its newcomer cap of fake pseudonyms, at most a quarter of n. With n = 12 and q = 0.1, about 5×10⁻⁵ of meetups are captured, each adding at most 3 fakes. Collusion then contributes about 10⁻⁵ fake share, which is negligible. **The residual is dominated by paid surrogates**: anyone who pays humans to attend. Cost per fake account per epoch is about one person-hour plus travel. In low-wage regions that is a few dollars per epoch. This is the same rental floor as every other design, and §5 argues it cannot be removed.

### 3.4 D4 (new combination): budgeted personhood

**Idea.** Stop trying to make the credential non-transferable, because §5 shows it cannot be. Instead make each human's capacity *scarce, perishable, rate-limited and collateralised*, and let the enrolment root plug in. The protocol commits to the honest target, (k, C)-bounded personhood, and to the levers that set C.

**Components.**
1. *Pluggable roots.* Any of D1, D2 or D3, plus optionally social vouching, feeds a per-root registry R_{e,r}. Each scope s publishes the set of roots it accepts, A_s. Without a stable value shared between root types, a human can hold one credential per root type. The bound is therefore stated honestly: **accounts per human per scope-epoch ≤ k · |A_s|**. High-stakes scopes (votes, money) accept one root, chosen as the most rental-resistant one available locally, typically D3 or an in-person D1.
2. *Perishable credentials.* Registries are per epoch. Renewal needs fresh root evidence: a chip tap plus liveness for D1, a remote re-attest with an occasional re-scan for D2, attendance for D3. The one-off sale market (sell once for about $30 [W5]) becomes a *recurring* rental, so attacker cost grows with time held.
3. *Quota per scope with self-revealing overuse.* This is M's RLN-style share [Q9], applied at pseudonym registration. A holder registering more than k pseudonyms in (s, e) reveals a0.
4. *Stealable bond.* Each enrolment locks B SRN coins under bc = H("PoP-bond" | a0). On chain, `BondClaim(a0, to)` succeeds for anyone who presents a0, and also adds idc to the epoch's revocation list. Effects:
   - (a) Overuse is punished, and whoever extracts a0 is paid for it.
   - (b) An outright sale (handing a0 to a buyer) gives the buyer B, so the seller's price floor rises by B.
   - (c) Double-selling a slot reveals a0 to two buyers, who race to claim.
   - The holder withdraws the bond by publishing a0, which also revokes the credential. There is no other way to exit.
5. *Accountable issuers.* There is a per-issuer quota Q_j per epoch and issuer stake S_j. A random sample of m enrollees per issuer per epoch is re-verified in person by a *different* issuer. A fake rate f_j escapes detection with probability (1 − f_j)^m. For example, f_j = 5% and m = 100 is detected with probability 1 − 0.95¹⁰⁰ ≈ 99.4%. *Privacy cost:* sampled enrollees are identified to the auditing issuer, and the issuer has to keep enrolment records for audit.
6. *Epoch sealing and network privacy.* Enrolment window first, then a sealed root (as in M). Presentations travel over SRN relays (design brief §8), so RPs do not see the holder's IP.
7. *Binding to the machine side.* An SRN agent operator can bind at most k_agent agent identities to one human pseudonym (compare Self Agent ID's default of one per human [G5]). Machine-side accountability then draws on the same human budget, and the human internet can admit "agent acting for human h" as a labelled, rate-limited category instead of pretending to exclude it.

**Messages.** Enrolment is the root protocol followed by `AppendLeaf(e, r, idc, bc)` and `BondLock(bc, B)`. Presentation is M's message flow, with s, k and A_s published by the RP. Slashing is `BondClaim(a0)` followed by `Revoke(e, idc)`. Audit is `AuditSample(e, I_j, m)`, then `AuditResult(e, leaf, pass|fail)` signed by the auditing issuer, then a slash of S_j on failure.

**Assumptions.** Those of M (hash and quantum-random-oracle assumptions) and those of the chosen roots. Audits are honest, which is weakened by sampling across issuers. The SRN chain is live, and bond claims get included before the epoch ends (design brief A3-style liveness).

**Costs.** The root's cost per epoch; bond B (locked capital); one ZK proof per scope-epoch-slot (OPEN; §4 measures it); a chain transaction per enrolment.

**Prior art and what is new.** Semaphore nullifiers [Q8], RLN with stake slashing [Q9], pseudonym parties [S1, S3], MPC dedup [W2], blind tokens with k per site [G10], re-registration that cancels an earlier ID [W7], and human-backed agent IDs [G5] all exist. The new parts are the specific combination:
- a hash-only (post-quantum) construction with ZK once per scope-epoch, followed by pseudonymous ML-DSA keys;
- perishable registries with sealed roots;
- a bond in the system's own coin that anyone holding a0 can claim, priced against outright sale;
- an explicit per-human account bound of k · |A_s| across roots;
- issuer sampling audits with stake;
- machine-side agents counted against the same human budget.

I did not find this combination in the sources read. That was not an exhaustive prior-art search: `survey/prior-art.md` was not cross-checked and should be.

**Attacks.**

| Attack | Outcome | Reasoning |
|---|---|---|
| AI only | Survives | Needs a root. |
| Deepfakes | As the root | High-stakes scopes accept only in-person roots. |
| Paid enrolment, then sale of a0 | Fails, **cost raised by B** per epoch | The buyer can claim the bond. A rational seller prices B in, and perishability makes it recurring. |
| Rental by relay (holder keeps a0 and proves for a bot) | **Fails, bounded by k · \|A_s\| per human** | Not preventable (§5). The bond does nothing here. Perishability makes it recurring. |
| Rental by encumbrance (TEE or MPC holding a0 with restricted use [S13]) | Fails | The buyer cannot steal the bond, so B no longer raises the price. Same bound as relay rental. |
| Double-selling or overusing a slot | **Survives** | Two shares reveal a0, triggering bond claim and revocation. |
| Coercion | Fails | Cancel-by-re-enrolment helps only where the root has a stable tag (D1, D2). |
| Colluding issuer | Fails up to Q_j; detected with probability 1 − (1 − f_j)^m | Stake S_j at risk. |
| Duplicate across issuers in one root | Survives | Shared dedup within the root. |
| Duplicate across roots | **Fails, bounded by \|A_s\|** | Stated honestly. High-stakes scopes use \|A_s\| = 1. |
| Linking (RP collusion, timing, IP) | Survives with caveats | Distinct s per RP; sealed roots; SRN relays. Residual leaks: revealed attributes, small roots early on, and the audit sample. |
| Grinding x or replaying a presentation | Survives | x is bound to the RP nonce; replays reproduce the same nf and the same (x, y). |
| A proof-system soundness bug | **BROKEN** if it happens | Single point of failure. It needs an audited implementation and differential testing. |
| Quantum adversary | Survives in M | Grover only, with 256-bit hashes. Roots D1 (classical evidence) fail as in D1. |

**Residual fake rate.** At equilibrium the bot-operated share in scope s is about

```
f_s ≈ r(p_e) · k · |A_s|  /  (1 + r(p_e) · k · |A_s|)     (plus root-specific leaks)
```

Here p_e is the per-epoch price at which humans rent a slot, and r(p_e) is the share of enrolled humans who will rent at that price. In D4 the attacker pays p_e ≥ (the human's renewal cost) + (risk premium), plus B if the sale is outright. The design levers are k = 1, |A_s| = 1 for high-stakes scopes, a short epoch (raising recurring cost), and a large B (raising the outright-sale floor).

**The levers do not reach zero.** If 2% of enrolled humans will rent a slot for the price of an hour's work each epoch, then 2% of high-stakes accounts are bot-operated, and more in low-value scopes where |A_s| > 1. The 2% is an illustrative assumption, not a measurement; no verified source gives r(p). What D4 does change is that attacking *at scale* now costs money every epoch in proportion to the attack's size, and every rented slot is held by a real, enrolled, collateralised human who can be audited.

---

## 4. Recommendation and the smallest falsifying experiment

**Prototype D4, with M as the core and a stub root.** Stub the root at first: an `AppendLeaf` signed by a test issuer. Then add D3 (ceremonies) as the first real root, because it is the only root with no classical cryptography and no biometric store. Use D1 only if the owner grants exception E1 with a sunset date. Reasons:
1. M is shared by every design. If M is too expensive in the SRN suite, no design survives as specified, so it is the cheapest decisive test.
2. D4's other parts (bond, quota, audits, sealing) are protocol and chain logic in Go, which the repo already builds (design brief §§6–7).
3. D4 states the achievable property honestly instead of claiming one it cannot keep.

**Smallest experiment that would falsify it (E1, cost and feasibility of M).** Build the circuit for M: Merkle membership at depth 20 (about one million leaves), the scoped nullifier, the range check 0 ≤ j < k, and the RLN share, with H = SHAKE256 in-circuit. Use an existing transparent hash-based prover. Any proving library is a new dependency, so it needs the owner's OK under the global rules. Measure on a phone-class CPU core (or an ARM laptop core as a proxy, labelled as such):
- prover time
- peak memory
- proof size
- verifier time

Predictions are written before the run, as estimates, not measurements:
- proof 100–500 KB
- prover 2–20 s single-core with in-circuit SHAKE256
- verifier < 50 ms
- peak memory < 2 GB

**Kill criteria** (any one falsifies "D4 as specified, SHA-3-only, is practical"):
- prover > 60 s, or
- memory > 4 GB, or
- proof > 2 MB, or
- the verifier cannot run inside an SRN node's per-request budget.

If it is killed, the fallbacks in order are:
- (a) an algebraic hash inside the circuit, which needs a new suite entry, a new assumption and the owner's decision;
- (b) lattice credentials (tens of KB [Q3, Q4]; research-grade);
- (c) giving up post-quantum anonymity at registration, which the brief forbids.

**E2 (correctness, also cheap).** A property-based test against the Go prototype: for random a0 and random interleavings of presentations, (i) k + 1 registrations in one (s, e) always reveal a0, and the bond claim succeeds; (ii) at most k registrations never reveal a0; (iii) presentations to two different scopes are distinguishable only with negligible advantage, given a simulator in place of the prover. Done means all three hold over at least 10⁵ random cases. A failure of (i) or (ii) falsifies the quota mechanism.

**What E1 and E2 cannot test** (and nothing cheap can): r(p), the rental supply curve. That needs field data, such as observing prices in existing credential markets or a funded red-team bounty, and it decides the residual fake rate.

---

## 5. What is impossible as specified

**Claim 1 (rental by relay cannot be prevented; ARGUED; a standard relay argument).** Take any proof-of-personhood scheme where the relying party's decision is a function of a transcript exchanged with a prover. Let the prover be a human h with a credential and any devices or body parts the scheme requires. Then for any bot B there is a strategy under which B's desired actions are accepted with the same probability as h's own actions. The cost is h's per-action effort.

*Proof sketch.* B forwards to h each challenge the RP sends. h runs the honest prover (taps the secure element, looks into the camera, solves the puzzle, attends the meetup) and returns the response, which B forwards. The RP's view has the same distribution as when h acts for themselves, because it *is* h acting for themselves, with B choosing *what* to request. No test computed on the transcript can tell the two apart, since the transcripts are identically distributed. Physical-channel defences (distance bounding, in-person meetups) remove *remote* relay, not a present, consenting h who follows B's instructions. ∎

*Consequence.* No scheme can stop a consenting human from acting for a bot. The achievable property is a bound on each human's throughput (accounts and actions per epoch) together with a cost per unit of throughput.

**Claim 2 ("unique human enrolled" does not imply "a human is acting now"; ARGUED).**
- A credential is information. Once issued, it can be used by any machine holding it, unless every use needs fresh physical evidence.
- If every use does need fresh physical evidence, Claim 1 applies: h produces that evidence on request.
- So presence can be established only as "an enrolled human spent effort within time t on an action chosen by someone". Choosing the action is not observable.

Continuous presence checks also conflict with privacy (Conflict 7).

**Claim 3 (four properties cannot all hold; ARGUED, not PROVED).** No scheme achieves all four of:
- (U) perfect uniqueness, k = 1 with δ = 0;
- (L) perfect unlinkability, including against issuers and dedup parties;
- (T) no trusted party, so no threshold of parties trusted for uniqueness or privacy;
- (A) full accessibility, α = 1.

*Argument.* Uniqueness needs a per-person value v that two enrolments of the same person map to the same value and two different people map to different values. Enrolment evidence is one of four kinds.
- *(i) An issued artifact* (a document, an account). Its uniqueness is the issuer's uniqueness, which violates T. People without the artifact are excluded, which violates A [A1, A2].
- *(ii) A body measurement* (biometrics). It is noisy, so false match and non-match rates are above zero and δ > 0 at population scale [W1], which violates U. Comparing a new measurement against all earlier ones means someone holds all of them: a single party violates T and L; a threshold set violates T, since it is trusted for privacy; making them public violates L. Some bodies lack the trait, which violates A.
- *(iii) Presence in space and time* (ceremonies). Everyone must attend at set times, which violates A. Correctness assumes an honest majority at each meetup, a weakened form of T [S3].
- *(iv) Social attestation.* Decentralised defences on social graphs accept a number of Sybils proportional to the attack edges, O(log n) per edge for SybilLimit, which is near-optimal for that class [S12]. That violates U. The graph is itself a registry of relationships, which weakens L.

More generally, Douceur: "without a logically centralized authority, Sybil attacks are always possible except under extreme and unrealistic assumptions of resource parity and coordination among entities" [S11]. Every evidence type therefore gives up at least one of U, L, T or A.

This is a case analysis over the evidence types I can name, not a proof over all conceivable evidence, which is why it is ARGUED rather than PROVED.

**Claim 4 (any transferable credential can be rented, and the price sets the fake rate; ARGUED).** By Claim 1, transferability in the relay sense is universal. Kelkar et al. show that even a secret that should not be handed over can be delegated with restrictions through TEEs [S13]. Rental is therefore always available, and the residual fake rate in a scope is set by market supply r(p) at the attacker's value per account, not by cryptography. Cryptography can only (a) bound the slots per human, (b) make slots expire so rental is recurring, and (c) make outright sale and double-selling costly through the bond.

**What this means for the human internet.** Replace the goal "only verified humans act" with:

> Every account on the human internet is backed by an enrolled human's budget of k slots per scope per epoch. A bot can act there only by consuming some human's budget, which costs it at least C per slot per epoch. Accounts operated by agents for a human are allowed only when labelled, and they count against that human's budget.

Design consequences:
1. Treat headcounts as soft. Every per-head mechanism (one-person-one-vote, quadratic funding, airdrops, UBI) must tolerate a residual bot share f of a few percent and the purchasable control that implies. For high-stakes votes, use |A_s| = 1, short epochs, in-person roots, and audit.
2. Keep moderation, reputation and per-account rate limits. Personhood bounds the *number* of accounts, not their *behaviour*.
3. Publish f_s estimates per scope, from audits and bounty-based red teams, so users know how human a space actually is.
4. Expect law to matter. Biometric roots face the regulatory record above, and document roots depend on states' cooperation, and on classical signatures until states migrate to post-quantum cryptography.

---

## 6. Open items for the owner

1. **Exception E1:** may the human side verify classical (RSA/ECDSA) document signatures as enrolment evidence, with a sunset date? Without it, D1 and every government-ID root are out, leaving D3 and, with hardware conditions, D2.
2. **Hash inside the circuit:** SHAKE256 only, or a new algebraic-hash suite entry with its own assumption (decided after E1 is measured)?
3. **New dependency for E1:** a hash-based ZK prover library. This needs approval under the global rules.
4. **Prior-art cross-check** of D4 against `survey/prior-art.md`, not done in this pass.

---

## 7. Sources

All accessed 2026-12-06. Marks: V = primary or official text read this session; S = search summaries or secondary reporting only; U = not confirmed.

| ID | Source | Locator | Mark |
|---|---|---|---|
| W1 | World whitepaper | https://whitepaper.world.org/ (redirect from whitepaper.worldcoin.org): "Achieving Proof of Human" > "Deep Dive: Why Iris-based Root of Trust" (FMR 2.5×10⁻¹⁴); "Walking Through the Design Requirements" > "Universal Accuracy" (10⁻²⁰ needed); "The Orb" > "Top Level Requirements" | V (other numeric FNMR claims in the summary were not verified verbatim) |
| W2 | Bloemen, Gillespie, Kales, Sippl, Walch, "Large-Scale MPC: Scaling Private Iris Code Uniqueness Checks to Millions of Users" | IACR ePrint 2024/705, abstract; arXiv 2405.04463 (12,800-bit codes, 31 rotations) | V (abstract); S (code parameters) |
| W3 | World protocol (Semaphore, external nullifier = app id + action) | https://worlddao.gitbook.io/worlddao-white-paper/technical-implementation/worldcoin-protocol | S |
| W4 | E. Guo, A. Renaldi, "Deception, exploited workers, and cash handouts: How Worldcoin recruited its first half a million test users", MIT Technology Review, 6 Apr 2022 | https://www.technologyreview.com/2022/04/06/1048981/worldcoin-cryptocurrency-biometrics-web3/ | V |
| W5 | K. Barr, "OpenAI Founder's Worldcoin Reportedly Perpetuates Black Market for Iris Data", Gizmodo, 19 May 2023 | https://gizmodo.com/worldcoin-black-market-iris-data-identity-orb-1850454037 | V |
| W6 | C. Page, "Hackers stole passwords of Worldcoin Orb operators", TechCrunch, 12 May 2023 | https://techcrunch.com/2023/05/12/hackers-stole-passwords-of-worldcoin-orb-operators | V |
| W7 | V. Buterin, "What do I think about biometric proof of personhood?", 24 Jul 2023 | https://vitalik.eth.limo/general/2023/07/24/biometric.html, sections on selling, renting, coercion | V |
| W8 | CertiK report on Orb operator onboarding bypass (Aug 2023) | https://cointelegraph.com/news/worldcoin-orb-had-serious-security-vulnerability-in-operator-onboarding-certik | S |
| R1 | Spain AEPD temporary ban | https://techcrunch.com/2024/03/08/worldcoin-says-its-filing-legal-challenge-to-spains-temporary-ban | V |
| R2 | Portugal CNPD 90-day suspension | https://techcrunch.com/2024/03/26/worldcoin-portugal-ban/ ; https://www.biometricupdate.com/202403/portugal-orders-worldcoin-to-stop-collecting-iris-biometrics-for-90-days | S |
| R3 | Hong Kong PCPD order | https://hongkongfp.com/2024/05/22/hong-kong-orders-crypto-project-worldcoin-to-halt-operations-in-city-over-excessive-data-collection/ | V |
| R4 | BayLDA press release, 19 Dec 2024 | https://lda.bayern.de/media/pm/pm2024_08_en.pdf, p. 1–2 | V |
| R5 | Indonesia Komdigi suspension | https://www.theblock.co/post/353072/sam-altmans-world-project-hit-with-suspension-in-indonesia-over-alleged-regulatory-violations | V |
| R6 | Kenya: 2023 suspension; 2025 High Court ruling | https://techcrunch.com/2023/08/15/worldcoin-in-kenya (V); https://www.theblock.co/news/regulation/2025-05-06-kenya-court-rules-against-sam-altmans-world-orders-data-deletion-and-halts-biometrics-collection-353182 and https://nation.africa/kenya/news/why-court-ordered-worldcoin-to-delete-kenyans-biometric-data--5029678 (S) | V / S |
| R7 | Brazil ANPD ban on paying for scans | https://cointelegraph.com/news/brazil-bans-worldcoin-giving-crypto-eye-scans | V |
| R8 | Colombia SIC closure | https://www.heise.de/en/news/Data-protection-violation-World-s-immediate-shutdown-ordered-in-Colombia-10789212.html | V |
| R9 | Thailand suspension and deletion | https://cointelegraph.com/news/thailand-demand-sam-altman-world-delete-1-2-million-iris-scans | V |
| G1 | ISO/IEC 18013-5:2021 | public copy https://law.resource.org/pub/us/cfr/ibr/inc/iec/iec.18013-5.2021.pdf, clauses 9.1.1.5, 9.1.2.4, 9.1.3.3–9.1.3.6, 9.1.5.2 | V |
| G2 | Trail of Bits, "The cryptography behind electronic passports", 31 Oct 2025 | https://blog.trailofbits.com/2025/10/31/the-cryptography-behind-electronic-passports/, sections "Forgery prevention", "Legacy copying protections", "Chip Authentication" | V |
| G3 | zkPassport GitHub organisation | https://github.com/zkpassport | V |
| G4 | Self documentation (Celo) | https://docs.celo.org/build-on-celo/build-with-self, "What you can check", "How it works", "Verify on-chain" | V |
| G5 | Self Agent ID | https://docs.celo.org/build-on-celo/build-with-ai/self-agent-id | S |
| G6 | Anon Aadhaar docs and README | https://documentation.anon-aadhaar.pse.dev/docs/how-does-it-work ; https://github.com/anon-aadhaar/anon-aadhaar | V (RSA-2048 key size U) |
| G7 | OpenPassport circuit (RSA-2048 DSC) | Solidarity docs, https://eb1bfe2c.solidarity-docs.pages.dev/architecture/zero-knowledge | S |
| G8 | EUDI Architecture and Reference Framework v1.3.0 | https://github.com/eu-digital-identity-wallet/eudi-doc-architecture-and-reference-framework/blob/v1.3.0/docs/arf.md | S |
| G9 | L. Rufini, I. Visconti, "Fooling Relying Parties of the EUDI Wallet Architecture: Credential Pooling Attacks and CRESTA…", Oct 2026 | arXiv 2610.41655 (abstract) | V |
| G10 | L. Porcelli, "Clear Human Web: Where a Person Vouches for Every Client", Nov 2026 | arXiv 2611.06286 (abstract) | V |
| G11 | M. Frigo, a. shelat, "Longfellow ZK", draft-google-cfrg-libzk-03, 23 Sep 2026 (replaced by draft-irtf-cfrg-longfellow) | https://datatracker.ietf.org/doc/draft-google-cfrg-libzk/ ; Google Wallet deployment per IETF 124 slides | V (draft); S (deployment) |
| G12 | ETSI TR 119 476 as quoted on the W3C VC list (batch issuance gives only verifier-verifier unlinkability) | https://lists.w3.org/Archives/Public/public-vc-wg/2023Aug/0045.html | S |
| G13 | ICAO Doc 9303 Part 12 (PKI for MRTDs; signature algorithms) | not fetched | U |
| H1 | Apple App Attest key (P-256; key id = SHA-256 of the public key) | https://developer.apple.com/documentation/devicecheck/validating-apps-that-connect-to-your-server (body not extracted); https://a-sit-plus.github.io/warden-supreme/technical/ios | S |
| H2 | Apple WWDC22 session 10077, "Replace CAPTCHAs with Private Access Tokens" | https://developer.apple.com/videos/play/wwdc2022/10077/ (transcript) | V |
| H3 | RFC 9578, Privacy Pass Issuance Protocols, June 2024 | https://www.rfc-editor.org/rfc/rfc9578.html §§3, 5.1, 6, 6.1, 8.2 | V |
| H4 | RFC 9576, Privacy Pass Architecture, June 2024 | https://www.rfc-editor.org/rfc/rfc9576.html §§3.2, 3.5.1 | V |
| H5 | Play Integrity verdicts; improved verdicts | https://developer.android.com/google/play/integrity/verdicts ; https://developer.android.com/google/play/integrity/improvements | V |
| H6 | Android key attestation (root rotation 1 Feb 2026; root algorithms) | https://developer.android.com/privacy-and-security/security-key-attestation, "Root certificates" | V (rotation); S (algorithms decoded from PEM) |
| H7 | Android Developers Blog, "Stronger threat detection, simpler…", dated 19 Nov 2025 in text | https://android-developers.googleblog.com/2025/10/stronger-threat-detection-simpler.html | V |
| S1 | B. Ford, J. Strauss, "An Offline Foundation for Online Accountable Pseudonyms", SocialNets 2008 | https://bford.info/pub/net/sybil-abs/ (abstract); DOI 10.1145/1435497.1435503 (S) | V |
| S2 | B. Ford, "Identity and Personhood in Digital Democracy" | arXiv 2011.02412 | S |
| S3 | A. Brenzikofer, "encointer — Local Community Cryptocurrencies with Universal Basic Income", v2 9 Dec 2020 | arXiv 1912.12141v2, §III, III-A, III-B, III-H, IX-A | V |
| S4 | Idena whitepaper, technology | https://docs.idena.io/docs/wp/technology, "Proof-of-personhood", "Validation session schedule", "Flips", "Selling cryptoidentity" | V |
| S5 | Idena Chronicles (51% via paid individuals; AI-resistance of flips) | https://medium.com/idena/a130e370d11c (fetch blocked) | S |
| S6 | Proof of Humanity documentation (Kleros) | https://docs.kleros.io/products/proof-of-humanity ; Nethermind note https://nethermind.notion.site/Proof-of-Humanity-426fcd80c6e04455b3b395f7fe674e64 | S |
| S7 | BrightID Aura, "How Aura works" | https://brightid.gitbook.io/aura/background/how-aura-works | V |
| S8 | Circles v2 (Gnosis analytics docs) | https://docs.analytics.gnosis.io/protocols/circles/ | S |
| S9 | Holonym acquires Gitcoin Passport (Human Passport) | https://hotfix.coindesk.com/business/2025/02/10/digital-identity-startup-holonym-acquires-gitcoin-passport ; https://human.tech/blog/human-passport-x-gitcoin-grants-defending-gg23-with-model-based-sybil-detection | S |
| S10 | D. Siddarth, S. Ivliev, S. Siri, P. Berman, "Who Watches the Watchmen?…", Front. Blockchain, 12 Nov 2020 | https://www.frontiersin.org/articles/10.3389/fbloc.2020.590171 (abstract) | V |
| S11 | J. R. Douceur, "The Sybil Attack", IPTPS 2002 | https://www.microsoft.com/en-us/research/publication/the-sybil-attack/ (abstract) | V |
| S12 | H. Yu, P. B. Gibbons, M. Kaminsky, F. Xiao, "SybilLimit: A Near-Optimal Social Network Defense against Sybil Attacks", IEEE S&P 2008 | https://www.comp.nus.edu.sg/~yuhf/sybillimit-tr.pdf, abstract and Table 1 | V |
| S13 | M. Kelkar, K. Babel, P. Daian, J. Austgen, V. Buterin, A. Juels, "Complete Knowledge: Preventing Encumbrance of Cryptographic Secrets", ACM CCS 2024 | IACR ePrint 2023/044 (abstract) | V |
| S14 | S. Adler et al., "Personhood credentials…" | arXiv 2408.07892 | S |
| C1 | L. von Ahn, M. Blum, N. Hopper, J. Langford, "CAPTCHA: Using Hard AI Problems for Security", EUROCRYPT 2003 | not fetched | U |
| C2 | M. Motoyama et al., "Re: CAPTCHAs – Understanding CAPTCHA-Solving Services in an Economic Context", USENIX Security 2010 | https://cseweb.ucsd.edu/~savage/papers/UsenixSec10.pdf, p. 1 (abstract and intro) | V |
| C3 | A. Searles et al., "An Empirical Study & Evaluation of Modern CAPTCHAs", USENIX Security 2023 | https://www.usenix.org/system/files/usenixsecurity23-searles.pdf, §5.5, Table 3, and the "Security" paragraph of the discussion | V |
| C4 | A. Plesner, T. Vontobel, R. Wattenhofer, "Breaking reCAPTCHAv2", COMPSAC 2024 | arXiv 2409.08831 (abstract) | V |
| C5 | OpenAI, GPT-4 System Card, March 2023 | https://cdn.openai.com/papers/gpt-4-system-card.pdf, PDF p. 15 (ARC TaskRabbit example) | V |
| C6 | ChatGPT Agent clicks the Cloudflare checkbox (Jul 2025) | https://www.tomshardware.com/tech-industry/artificial-intelligence/chatgpt-agent-casually-brushes-aside-i-am-not-a-robot-captcha-so-now-ill-click-the-verify-you-are-human-checkbox-to-complete-this-verification-it-declared-without-a-hint-of-irony | S |
| C7 | Cato Networks, ProKYC deepfake tool, 9 Oct 2024 | https://www.catonetworks.com/blog/prokyc-selling-deepfake-tool-for-account-fraud-attacks/ (empty body on fetch) | S |
| C8 | Arup deepfake video-call fraud | https://fortune.com/europe/2024/05/17/arup-deepfake-fraud-scam-victim-hong-kong-25-million-cfo/ | S |
| Q2 | A. Chiesa, P. Manohar, N. Spooner, "Succinct Arguments in the Quantum Random Oracle Model", TCC 2019 | IACR ePrint 2019/834 (abstract) | V |
| Q3 | J. Bootle, V. Lyubashevsky, N. K. Nguyen, A. Sorniotti, "A Framework for Practical Anonymous Credentials from Lattices", CRYPTO 2023 | IACR ePrint 2023/560 (abstract) | V |
| Q4 | Argo, Güneysu, Jeudy, Land, Roux-Langlois, Sanders, "Practical Post-Quantum Signatures for Privacy", ACM CCS 2024 | IACR ePrint 2024/131 (abstract and 08/2025 note) | V |
| Q5 | C. Jeudy, A. Roux-Langlois, O. Sanders, "Lattice Signature with Efficient Protocols, Application to Anonymous Credentials", CRYPTO 2023 | IACR ePrint 2022/509 | V |
| Q6 | C. Jeudy, O. Sanders, "Compact Lattice Anonymous Credentials from Tighter Approximate Range Proofs", 2026 | IACR ePrint 2026/1920 (abstract) | V |
| Q7 | V. Lyubashevsky, N. K. Nguyen, M. Plançon, "Lattice-Based Zero-Knowledge Proofs and Applications: Shorter, Simpler, and More General", CRYPTO 2022 | ePrint number not confirmed | S |
| Q8 | Semaphore documentation (V4) | https://docs.semaphore.pse.dev/ ("Trusted Setup Ceremony"); https://docs.semaphore.pse.dev/technical-reference/circuits | V (proof system and curve not named on those pages) |
| Q9 | Rate-Limiting Nullifier documentation | https://rate-limiting-nullifier.github.io/rln-docs/ , "What is RLN > How it works", "RLN in details" | V |
| A1 | World Bank ID4D: about 850M without ID (2021); about 800M (as of 2024, 2025 edition) | https://blogs.worldbank.org/en/digital-development/850-million-people-globally-dont-have-id-why-matters-and-what-we-can-do-about ; https://blogs.worldbank.org/en/digital-development/global-progress-in-identification--3-findings-from-the-latest-da | S |
| A2 | UNHCR: 4.4 million reported stateless at end-2024, true number "substantially higher" | https://www.unhcr.org/sites/default/files/2025-07/global-report-2024.pdf | S |
| A3 | GSMA, The State of Mobile Internet Connectivity 2025: 4.7B (58%) use mobile internet on their own device; 3.4B unconnected | https://www.gsma.com/somic/wp-content/uploads/2025/09/The-State-of-Mobile-Internet-Connectivity-2025-Overview-Report.pdf | S |
| B1 | BioBind: binding biometric deduplication to ZK authentication (prior art for D2) | arXiv 2611.12636 | S |

Numbers computed in this report: the per-enrollee false-duplicate probability in §2.2, the meetup-capture table in §3.3 (binomial tail, computed with Python in this session), and the audit-detection example in §3.4. All other numbers are quoted from the sources above, or are labelled as assumptions or predictions.
