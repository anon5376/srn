// Package transport implements the SRN post-quantum authenticated channel:
// a 3-message SIGMA-I-style handshake using ephemeral ML-KEM-1024 for key
// exchange and root-certified ML-DSA-65 session keys for authentication,
// followed by AES-256-GCM records. No TLS, no certificate authorities.
//
// Wire format: every frame is a 4-byte big-endian length followed by the
// payload. The first frame of every connection begins with Magic.
package transport

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha3"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"sync"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

// Magic starts every SRN connection (first 8 bytes of the first frame payload).
var Magic = []byte("SRN/0.1\x00")

// SuiteList is the offered/required suite list; it is bound into the transcript.
var SuiteList = []byte{0x03, 0x01, 0x04, 0x01, 0x01, 0x01, 0x05, 0x01} // KEM1, AEAD1, SigSession, Hash1

const (
	MaxFrame     = 1 << 20 // handshake frames carry certificates (hybrid root sigs up to ~35 KB)
	MaxRecord    = 64 << 10
	rekeyRecords = 1 << 20
)

var ErrAuth = errors.New("transport: authentication failed")

func writeFrame(w io.Writer, p []byte) error {
	if len(p) > MaxFrame {
		return errors.New("transport: frame too large")
	}
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(p)))
	_, err := w.Write(append(l[:], p...))
	return err
}

func readFrame(r io.Reader, max int) ([]byte, error) {
	var l [4]byte
	if _, err := io.ReadFull(r, l[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(l[:])
	if int(n) > max {
		return nil, fmt.Errorf("transport: frame of %d bytes exceeds limit", n)
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return b, err
}

// transcript is a running SHA3-256 hash chain over handshake pieces.
type transcript struct{ h [32]byte }

func (t *transcript) add(label string, b ...[]byte) {
	t.h = pqc.H("SRN-T", append([][]byte{t.h[:], []byte(label)}, b...)...)
}

func mac(k, m []byte) []byte {
	h := hmac.New(func() hash.Hash { return sha3.New256() }, k)
	h.Write(m)
	return h.Sum(nil)
}

func aeadSeal(key, ad, pt []byte) []byte {
	b, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(b)
	return g.Seal(nil, make([]byte, 12), pt, ad) // key is single-use in the handshake
}

func aeadOpen(key, ad, ct []byte) ([]byte, error) {
	b, _ := aes.NewCipher(key)
	g, _ := cipher.NewGCM(b)
	return g.Open(nil, make([]byte, 12), ct, ad)
}

// Conn is an established SRN session over an underlying stream.
type Conn struct {
	expires  time.Time
	expiry   *time.Timer
	rw       io.ReadWriteCloser
	Peer     *ident.SessionCert
	SID      [32]byte // session id = hash of full transcript
	sendKey  []byte
	recvKey  []byte
	sendCtr  uint64
	recvCtr  uint64
	sendAEAD cipher.AEAD
	recvAEAD cipher.AEAD
	wmu, rmu sync.Mutex
	rbuf     bytes.Buffer
	dirSend  byte
	dirRecv  byte
	// Stats for relay accounting / tests.
	BytesSent, BytesRecv uint64
}

func newAEAD(k []byte) cipher.AEAD {
	b, _ := aes.NewCipher(k)
	g, _ := cipher.NewGCM(b)
	return g
}

// Options control verification of the peer.
type Options struct {
	Policy *pqc.Policy
	// Expect is the identity the peer must prove. The initiator refuses to run
	// without it (A3 §2: never release our identity to an unpinned responder)
	// unless AllowUnpinned is set (tests only).
	Expect        *ident.ID
	AllowUnpinned bool
	Now           func() uint64
}

func (o *Options) now() uint64 {
	if o.Now != nil {
		return o.Now()
	}
	return uint64(time.Now().Unix())
}

func (o *Options) policy() *pqc.Policy {
	if o.Policy != nil {
		return o.Policy
	}
	return pqc.DefaultPolicy()
}

// keys derived from the KEM secret at each stage.
type hsKeys struct{ encR, encI, finR, finI []byte }

func deriveHS(ss []byte, th [32]byte) hsKeys {
	k := pqc.KDF("hs", ss, 128, th[:])
	return hsKeys{k[0:32], k[32:64], k[64:96], k[96:128]}
}

// Client runs the initiator side over rw.
func Client(rw io.ReadWriteCloser, me *ident.Session, opt Options) (*Conn, error) {
	if opt.Expect == nil && !opt.AllowUnpinned {
		return nil, errors.New("transport: initiator requires a pinned responder identity")
	}
	dk, err := mlkem.GenerateKey1024()
	if err != nil {
		return nil, err
	}
	nI := make([]byte, 32)
	rand.Read(nI)
	ek := dk.EncapsulationKey().Bytes()
	m1 := append(append([]byte{}, Magic...), pqc.Encode([]byte("M1"), SuiteList, ek, nI)...)
	if err := writeFrame(rw, m1); err != nil {
		return nil, err
	}
	var t transcript
	t.add("M1", m1)

	m2, err := readFrame(rw, MaxFrame)
	if err != nil {
		return nil, err
	}
	p, err := pqc.Decode(m2, 4)
	if err != nil || string(p[0]) != "M2" || len(p[2]) != 32 {
		return nil, errors.New("transport: malformed M2")
	}
	ct, nR, box := p[1], p[2], p[3]
	ss, err := dk.Decapsulate(ct)
	if err != nil {
		return nil, ErrAuth
	}
	t.add("M2clear", ct, nR)
	k := deriveHS(ss, t.h)
	inner, err := aeadOpen(k.encR, t.h[:], box)
	if err != nil {
		return nil, ErrAuth
	}
	q, err := pqc.Decode(inner, 3)
	if err != nil {
		return nil, ErrAuth
	}
	cert, err := ident.DecodeCert(q[0])
	if err != nil {
		return nil, ErrAuth
	}
	if err := cert.Verify(opt.now(), opt.policy()); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAuth, err)
	}
	if opt.Expect != nil && cert.ID() != *opt.Expect {
		return nil, fmt.Errorf("%w: responder is %s, expected %s", ErrAuth, cert.ID().Short(), opt.Expect.Short())
	}
	t.add("certR", q[0])
	if err := ident.VerifySession(cert.SessionPub, "hs-resp", t.h[:], q[1]); err != nil {
		return nil, ErrAuth
	}
	t.add("sigR", q[1])
	if !hmac.Equal(q[2], mac(k.finR, t.h[:])) {
		return nil, ErrAuth
	}
	t.add("finR", q[2])

	// M3: our identity, signature and finished MAC, encrypted under encI.
	myCert := me.Cert.Encode()
	ad := t.h
	t.add("certI", myCert)
	sigI, err := me.Sign("hs-init", t.h[:])
	if err != nil {
		return nil, err
	}
	t.add("sigI", sigI)
	finI := mac(k.finI, t.h[:])
	t.add("finI", finI)
	if err := writeFrame(rw, pqc.Encode([]byte("M3"), aeadSeal(k.encI, ad[:], pqc.Encode(myCert, sigI, finI)))); err != nil {
		return nil, err
	}
	return finish(rw, ss, t.h, me.Cert, cert, true), nil
}

// Server runs the responder side over rw.
func Server(rw io.ReadWriteCloser, me *ident.Session, opt Options) (*Conn, error) {
	m1, err := readFrame(rw, MaxFrame)
	if err != nil {
		return nil, err
	}
	if len(m1) < len(Magic) || !bytes.Equal(m1[:len(Magic)], Magic) {
		return nil, errors.New("transport: not an SRN connection (bad magic)")
	}
	p, err := pqc.Decode(m1[len(Magic):], 4)
	if err != nil || string(p[0]) != "M1" || len(p[3]) != 32 {
		return nil, errors.New("transport: malformed M1")
	}
	if !bytes.Equal(p[1], SuiteList) {
		return nil, errors.New("transport: unsupported suite list")
	}
	ek, err := mlkem.NewEncapsulationKey1024(p[2])
	if err != nil {
		return nil, errors.New("transport: bad ML-KEM key")
	}
	ss, ct := ek.Encapsulate()
	nR := make([]byte, 32)
	rand.Read(nR)
	var t transcript
	t.add("M1", m1)
	t.add("M2clear", ct, nR)
	k := deriveHS(ss, t.h)
	ad := t.h
	myCert := me.Cert.Encode()
	t.add("certR", myCert)
	sigR, err := me.Sign("hs-resp", t.h[:])
	if err != nil {
		return nil, err
	}
	t.add("sigR", sigR)
	finR := mac(k.finR, t.h[:])
	t.add("finR", finR)
	if err := writeFrame(rw, pqc.Encode([]byte("M2"), ct, nR, aeadSeal(k.encR, ad[:], pqc.Encode(myCert, sigR, finR)))); err != nil {
		return nil, err
	}

	m3, err := readFrame(rw, MaxFrame)
	if err != nil {
		return nil, err
	}
	p3, err := pqc.Decode(m3, 2)
	if err != nil || string(p3[0]) != "M3" {
		return nil, errors.New("transport: malformed M3")
	}
	inner, err := aeadOpen(k.encI, t.h[:], p3[1])
	if err != nil {
		return nil, ErrAuth
	}
	q, err := pqc.Decode(inner, 3)
	if err != nil {
		return nil, ErrAuth
	}
	cert, err := ident.DecodeCert(q[0])
	if err != nil {
		return nil, ErrAuth
	}
	if err := cert.Verify(opt.now(), opt.policy()); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAuth, err)
	}
	if opt.Expect != nil && cert.ID() != *opt.Expect {
		return nil, ErrAuth
	}
	t.add("certI", q[0])
	if err := ident.VerifySession(cert.SessionPub, "hs-init", t.h[:], q[1]); err != nil {
		return nil, ErrAuth
	}
	t.add("sigI", q[1])
	if !hmac.Equal(q[2], mac(k.finI, t.h[:])) {
		return nil, ErrAuth
	}
	t.add("finI", q[2])
	return finish(rw, ss, t.h, me.Cert, cert, false), nil
}

func finish(rw io.ReadWriteCloser, ss []byte, th [32]byte, local, peer *ident.SessionCert, initiator bool) *Conn {
	k := pqc.KDF("traffic", ss, 64, th[:])
	c := &Conn{rw: rw, Peer: peer, SID: pqc.H("SRN-SID", th[:])}
	if initiator {
		c.sendKey, c.recvKey, c.dirSend, c.dirRecv = k[:32], k[32:], 'I', 'R'
	} else {
		c.sendKey, c.recvKey, c.dirSend, c.dirRecv = k[32:], k[:32], 'R', 'I'
	}
	c.sendAEAD, c.recvAEAD = newAEAD(c.sendKey), newAEAD(c.recvKey)
	for i := range ss {
		ss[i] = 0
	}
	// Closing the stream also interrupts parked and hijacked connections, even
	// if the application cleared its deadline or the stream has no deadline API.
	expires := time.Unix(int64(min(local.NotAfter, peer.NotAfter)), 0)
	if outer, ok := rw.(interface{ Expires() time.Time }); ok {
		if t := outer.Expires(); !t.IsZero() && t.Before(expires) {
			expires = t
		}
	}
	c.expires = expires
	c.expiry = time.AfterFunc(time.Until(expires), func() { rw.Close() })
	return c
}

func (c *Conn) Expires() time.Time { return c.expires }

func (c *Conn) CheckExpiry() error {
	if !c.expires.IsZero() && !time.Now().Before(c.expires) {
		return errors.New("transport: session expired")
	}
	return nil
}

func nonce(ctr uint64) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint64(n[4:], ctr%rekeyRecords)
	return n
}

func recAD(dir byte, ctr uint64) []byte {
	ad := make([]byte, 9)
	ad[0] = dir
	binary.BigEndian.PutUint64(ad[1:], ctr)
	return ad
}

// WriteRecord encrypts and sends one record (≤ MaxRecord bytes).
func (c *Conn) WriteRecord(p []byte) error {
	if len(p) > MaxRecord {
		return errors.New("transport: record too large")
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if err := c.CheckExpiry(); err != nil {
		return err
	}
	if c.sendCtr > 0 && c.sendCtr%rekeyRecords == 0 {
		c.sendKey = pqc.KDF("rekey", c.sendKey, 32)
		c.sendAEAD = newAEAD(c.sendKey)
	}
	ct := c.sendAEAD.Seal(nil, nonce(c.sendCtr), p, recAD(c.dirSend, c.sendCtr))
	c.sendCtr++
	c.BytesSent += uint64(len(p))
	if err := c.CheckExpiry(); err != nil {
		return err
	}
	if err := writeFrame(c.rw, ct); err != nil {
		return err
	}
	return c.CheckExpiry()
}

// ReadRecord receives and decrypts one record. Any tampering, reordering,
// replay or truncation makes it fail (counter is implicit and strictly increasing).
func (c *Conn) ReadRecord() ([]byte, error) {
	c.rmu.Lock()
	defer c.rmu.Unlock()
	if err := c.CheckExpiry(); err != nil {
		return nil, err
	}
	ct, err := readFrame(c.rw, MaxRecord+16)
	if err != nil {
		return nil, err
	}
	if c.recvCtr > 0 && c.recvCtr%rekeyRecords == 0 {
		c.recvKey = pqc.KDF("rekey", c.recvKey, 32)
		c.recvAEAD = newAEAD(c.recvKey)
	}
	pt, err := c.recvAEAD.Open(nil, nonce(c.recvCtr), ct, recAD(c.dirRecv, c.recvCtr))
	if err != nil {
		return nil, errors.New("transport: record authentication failed")
	}
	if err := c.CheckExpiry(); err != nil {
		return nil, err
	}
	c.recvCtr++
	c.BytesRecv += uint64(len(pt))
	return pt, nil
}

// Read/Write make Conn an io.ReadWriteCloser stream (used to tunnel an
// end-to-end SRN session through a relay circuit).
func (c *Conn) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		k := len(p)
		if k > MaxRecord {
			k = MaxRecord
		}
		if err := c.WriteRecord(p[:k]); err != nil {
			return n, err
		}
		n += k
		p = p[k:]
	}
	return n, nil
}

func (c *Conn) Read(p []byte) (int, error) {
	for c.rbuf.Len() == 0 { // skip empty records instead of reporting EOF
		r, err := c.ReadRecord()
		if err != nil {
			return 0, err
		}
		c.rbuf.Write(r)
	}
	if err := c.CheckExpiry(); err != nil {
		return 0, err
	}
	return c.rbuf.Read(p)
}

func (c *Conn) Close() error {
	if c.expiry != nil {
		c.expiry.Stop()
	}
	return c.rw.Close()
}

// SetDeadline passes through to the underlying socket when it supports deadlines.
func (c *Conn) SetDeadline(t time.Time) error {
	if d, ok := c.rw.(interface{ SetDeadline(time.Time) error }); ok {
		return d.SetDeadline(t)
	}
	return nil
}

// SetReadDeadline passes through to the underlying socket when it supports deadlines.
func (c *Conn) SetReadDeadline(t time.Time) error {
	if d, ok := c.rw.(interface{ SetReadDeadline(time.Time) error }); ok {
		return d.SetReadDeadline(t)
	}
	return nil
}

func (c *Conn) SetWriteDeadline(t time.Time) error {
	if d, ok := c.rw.(interface{ SetWriteDeadline(time.Time) error }); ok {
		return d.SetWriteDeadline(t)
	}
	return nil
}
