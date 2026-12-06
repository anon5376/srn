#!/usr/bin/env python3
"""Generate ProVerif models of the SRN/0.1 handshake (prototype/internal/transport).

handshake.pv            the protocol as implemented
neg_nosigcheck.pv       initiator skips the responder signature check     (auth must FAIL)
neg_static_kem.pv       initiator reuses a long-term KEM key that leaks    (forward secrecy must FAIL)
neg_nomac.pv            both finished MACs removed                          (tests whether MACs are needed)
neg_sig_no_transcript.pv responder signs only its own nonce, not the transcript (auth must FAIL)
idhiding.pv             observational equivalence: which honest initiator is talking to B

Abstraction (stated in spec/security.md): the root key -> session key certificate
chain is collapsed into one long-term signing key per party (compromising either
is modelled by leaking that key); ML-KEM is an IND-CCA KEM with implicit
rejection; SHA3/SHAKE KDFs and HMAC are random-oracle functions; AES-256-GCM is
an authenticated encryption with associated data.
"""
import sys, pathlib

HEADER = r"""
(* ---------- primitives ---------- *)
free c: channel.
type key.
type skey.  type spkey.     (* signature keys *)
type kemsk. type kempk.     (* ML-KEM keys *)
type coins.

fun spk(skey): spkey.
fun sign(bitstring, skey): bitstring.
reduc forall m: bitstring, k: skey; checksign(sign(m, k), spk(k), m) = true.
fun getmsg(bitstring): bitstring.   (* signatures do not hide m in the worst case *)
equation forall m: bitstring, k: skey; getmsg(sign(m, k)) = m.

fun kpk(kemsk): kempk.
fun encct(kempk, coins): bitstring.
fun enckey(kempk, coins): key.
fun decap(kemsk, bitstring): key.   (* total: implicit rejection gives a pseudorandom key *)
equation forall sk: kemsk, r: coins; decap(sk, encct(kpk(sk), r)) = enckey(kpk(sk), r).

fun H(bitstring): bitstring.
fun kEncR(key, bitstring): key.
fun kEncI(key, bitstring): key.
fun kFinR(key, bitstring): key.
fun kFinI(key, bitstring): key.
fun kTraffic(key, bitstring): key.
fun mac(key, bitstring): bitstring.

fun aenc(key, bitstring, bitstring): bitstring.
reduc forall k: key, ad: bitstring, m: bitstring; adec(k, ad, aenc(k, ad, m)) = m.
fun senc(key, bitstring): bitstring.
reduc forall k: key, m: bitstring; sdec(k, senc(k, m)) = m.

const SUITES: bitstring.
const tagResp: bitstring.
const tagInit: bitstring.
const M1tag: bitstring.

(* honest long-term signing keys; C is a dishonest party whose key the attacker holds *)
free skA, skA2, skB: skey [private].
free secretI, secretR: bitstring [private].
free skC: skey.

event termI(spkey, spkey, key).
event acceptR(spkey, spkey, key).
event acceptI(spkey, spkey, bitstring).
event runR(spkey, bitstring).
"""

QUERIES = r"""
(* Q1/Q2: session-key secrecy, also after both long-term keys leak (phase 1) = forward secrecy *)
query attacker(secretI).
query attacker(secretR).
(* Q3: responder authenticates initiator, injective agreement on identities and key *)
query k: key; inj-event(acceptR(spk(skA), spk(skB), k)) ==> inj-event(termI(spk(skA), spk(skB), k)).
(* Q4: initiator authenticates responder: agreement on responder identity and transcript
   (transcript hash covers M1 incl. the suite list, ct, nR, certR, sigR, macR) *)
query t: bitstring; inj-event(acceptI(spk(skA), spk(skB), t)) ==> inj-event(runR(spk(skB), t)).
"""

def initiator(nosig=False, static_kem=False, nomac=False, sig_nonce=False):
    kem = "" if static_kem else "new dk: kemsk;\n    "
    sigcheck = "" if nosig else "if checksign(sigR, pkR, (tagResp, t3)) = true then\n    "
    if sig_nonce:
        sigcheck = "if checksign(sigR, pkR, (tagResp, nR)) = true then\n    "
    maccheck = "" if nomac else "if macR = mac(kFinR(ss, t2), t4) then\n    "
    mymac = "const_nomac" if nomac else "mac(kFinI(ss, t2), t7)"
    return f"""
let Initiator(skI: skey, pkPeer: spkey{', dk: kemsk' if static_kem else ''}) =
    {kem}new nI: bitstring;
    let m1 = (M1tag, SUITES, kpk(dk), nI) in
    out(c, m1);
    in(c, (ct: bitstring, nR: bitstring, box: bitstring));
    let ss = decap(dk, ct) in
    let t2 = H((H(m1), ct, nR)) in
    let (pkR: spkey, sigR: bitstring, macR: bitstring) = adec(kEncR(ss, t2), t2, box) in
    if pkR = pkPeer then
    let t3 = H((t2, pkR)) in
    {sigcheck}let t4 = H((t3, sigR)) in
    {maccheck}let t5 = H((t4, macR)) in
    event acceptI(spk(skI), pkR, t5);
    let t6 = H((t5, spk(skI))) in
    let sigI = sign((tagInit, t6), skI) in
    let t7 = H((t6, sigI)) in
    let macI = {mymac} in
    let t8 = H((t7, macI)) in
    let k = kTraffic(ss, t8) in
    event termI(spk(skI), pkR, k);
    out(c, aenc(kEncI(ss, t2), t5, (spk(skI), sigI, macI)));
    if pkR = spk(skB) then out(c, senc(k, secretI)).
"""

def responder(nomac=False, sig_nonce=False):
    maccheck = "" if nomac else "if macI = mac(kFinI(ss, t2), t7) then\n    "
    mymac = "const_nomac" if nomac else "mac(kFinR(ss, t2), t4)"
    signed = "(tagResp, nR)" if sig_nonce else "(tagResp, t3)"
    return f"""
let Responder(skR: skey) =
    in(c, (=M1tag, =SUITES, ek: kempk, nI: bitstring));
    let m1 = (M1tag, SUITES, ek, nI) in
    new r: coins; new nR: bitstring;
    let ct = encct(ek, r) in
    let ss = enckey(ek, r) in
    let t2 = H((H(m1), ct, nR)) in
    let t3 = H((t2, spk(skR))) in
    let sigR = sign({signed}, skR) in
    let t4 = H((t3, sigR)) in
    let macR = {mymac} in
    let t5 = H((t4, macR)) in
    event runR(spk(skR), t5);
    out(c, (ct, nR, aenc(kEncR(ss, t2), t2, (spk(skR), sigR, macR))));
    in(c, box3: bitstring);
    let (pkI: spkey, sigI: bitstring, macI: bitstring) = adec(kEncI(ss, t2), t5, box3) in
    let t6 = H((t5, pkI)) in
    if checksign(sigI, pkI, (tagInit, t6)) = true then
    let t7 = H((t6, sigI)) in
    {maccheck}let t8 = H((t7, macI)) in
    let k = kTraffic(ss, t8) in
    event acceptR(pkI, spk(skR), k);
    if pkI = spk(skA) then out(c, senc(k, secretR)).
"""

def main_process(static_kem=False):
    if static_kem:
        return r"""
free dkA: kemsk [private].
process
    out(c, spk(skA)); out(c, spk(skB)); out(c, kpk(dkA));
    ( (!Initiator(skA, spk(skB), dkA)) | (!Initiator(skA, spk(skC), dkA)) | (!Responder(skB))
    | (phase 1; out(c, skA); out(c, skB); out(c, dkA)) )
"""
    return r"""
process
    out(c, spk(skA)); out(c, spk(skB));
    ( (!Initiator(skA, spk(skB))) | (!Initiator(skA, spk(skC))) | (!Responder(skB)) | (!Responder(skA))
    | (phase 1; out(c, skA); out(c, skB)) )
"""

def model(**kw):
    extra = "const const_nomac: bitstring.\n" if kw.get("nomac") else ""
    return (HEADER + extra + QUERIES +
            initiator(nosig=kw.get("nosig", False), static_kem=kw.get("static_kem", False), nomac=kw.get("nomac", False), sig_nonce=kw.get("sig_nonce", False)) +
            responder(nomac=kw.get("nomac", False), sig_nonce=kw.get("sig_nonce", False)) +
            main_process(static_kem=kw.get("static_kem", False)))

KCI = HEADER + r"""
(* KCI: the responder B's long-term key is compromised from the start. Can the
   attacker make B accept a session as honest A? (Q3 must stay true.) And can it
   impersonate B to A? (Q4 is expected to FAIL: B's key is the attacker's.) *)
""" + QUERIES.replace("query attacker(secretI).\nquery attacker(secretR).\n", "") + initiator() + responder() + r"""
process
    out(c, spk(skA)); out(c, spk(skB)); out(c, skB);
    ( (!Initiator(skA, spk(skB))) | (!Responder(skB)) )
"""

IDHIDING = HEADER + initiator() + responder() + r"""
(* Initiator identity hiding against an active attacker: B talks to either A or A2;
   the attacker sees everything except the honest keys and must not tell which. *)
noselect x: bitstring; attacker(x).
process
    out(c, spk(skA)); out(c, spk(skA2)); out(c, spk(skB));
    ( (!Initiator(choice[skA, skA2], spk(skB))) | (!Responder(skB)) )
"""

if __name__ == "__main__":
    out = pathlib.Path(sys.argv[1] if len(sys.argv) > 1 else ".")
    files = {
        "handshake.pv": model(),
        "neg_nosigcheck.pv": model(nosig=True),
        "neg_static_kem.pv": model(static_kem=True),
        "neg_nomac.pv": model(nomac=True),
        "neg_sig_no_transcript.pv": model(sig_nonce=True),
        "kci.pv": KCI,
        "idhiding.pv": IDHIDING.replace("if pkR = spk(skB) then out(c, senc(k, secretI)).", "0.").replace("if pkI = spk(skA) then out(c, senc(k, secretR)).", "0."),
    }
    for name, text in files.items():
        (out / name).write_text(text)
    print("wrote", ", ".join(files))
