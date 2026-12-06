package web

import (
	"crypto/mldsa"
	"crypto/sha3"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"srn/internal/ident"
	"srn/internal/pqc"
)

const (
	HdrContentSig  = "Srn-Content-Sig"
	HdrContentCert = "Srn-Content-Cert"
	CertPath       = "/.well-known/srn-cert"
)

type ContentSig struct {
	Host        ident.ID
	Target      string
	Status      int
	ContentType string
	BodyHash    [32]byte
	Time        int64
	CertHash    [32]byte
	Sig         []byte
}

func CertHash(c *ident.SessionCert) [32]byte {
	return pqc.H("SRN-Content-Cert", c.Encode())
}

func CertHeader(c *ident.SessionCert) string {
	return fmt.Sprintf("<%s>; sha3=%x", CertPath, CertHash(c))
}

func (s *ContentSig) message() []byte {
	return pqc.Encode([]byte("SRN-Content-v1"), s.Host[:], []byte(s.Target),
		binary.BigEndian.AppendUint64(nil, uint64(s.Status)), []byte(s.ContentType),
		s.BodyHash[:], binary.BigEndian.AppendUint64(nil, uint64(s.Time)), s.CertHash[:])
}

func SignContent(s *ident.Session, target string, status int, ctype string, body []byte, now time.Time) (string, error) {
	if s == nil || s.Cert == nil || s.Signer == nil || now.Unix() < 0 {
		return "", errors.New("web: missing signing session or invalid time")
	}
	sig := ContentSig{Host: s.ID(), Target: target, Status: status, ContentType: ctype,
		BodyHash: sha3.Sum256(body), Time: now.Unix(), CertHash: CertHash(s.Cert)}
	b, err := s.Sign("web.content", sig.message())
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("v=1; id=%s; t=%d; h=%x; c=%x; s=%s", sig.Host.String(), sig.Time,
		sig.BodyHash, sig.CertHash, base64.RawStdEncoding.EncodeToString(b)), nil
}

func ParseContentSig(v string) (*ContentSig, error) {
	bad := errors.New("web: malformed Srn-Content-Sig")
	if len(v) > 5<<10 || strings.Count(v, ";") != 5 {
		return nil, bad
	}
	fields := make(map[string]string, 6)
	for field := range strings.SplitSeq(v, ";") {
		k, val, ok := strings.Cut(strings.TrimLeft(field, " "), "=")
		if !ok || !visibleASCII(val) || fields[k] != "" {
			return nil, bad
		}
		fields[k] = val
	}
	if fields["v"] != "1" {
		return nil, bad
	}
	var sig ContentSig
	for key, dst := range map[string][]byte{"id": sig.Host[:], "h": sig.BodyHash[:], "c": sig.CertHash[:]} {
		v := fields[key]
		if len(v) != hex.EncodedLen(len(dst)) {
			return nil, bad
		}
		if _, err := hex.Decode(dst, []byte(v)); err != nil {
			return nil, bad
		}
	}
	t, err := strconv.ParseInt(fields["t"], 10, 64)
	if err != nil || t < 0 || strconv.FormatInt(t, 10) != fields["t"] {
		return nil, bad
	}
	sig.Time = t
	enc := base64.RawStdEncoding.Strict()
	if len(fields["s"]) != enc.EncodedLen(mldsa.MLDSA65().SignatureSize()) {
		return nil, bad
	}
	sig.Sig, err = enc.DecodeString(fields["s"])
	if err != nil {
		return nil, bad
	}
	return &sig, nil
}

// VerifyContent authenticates the response at signing time. The caller owns its freshness policy.
func VerifyContent(cert *ident.SessionCert, target string, status int, ctype string, body []byte, header string) (*ContentSig, error) {
	sig, err := ParseContentSig(header)
	if err != nil {
		return nil, err
	}
	if cert == nil || cert.ID() != sig.Host || CertHash(cert) != sig.CertHash {
		return nil, errors.New("web: content certificate mismatch")
	}
	if sha3.Sum256(body) != sig.BodyHash {
		return nil, errors.New("web: content digest mismatch")
	}
	if err := cert.Verify(uint64(sig.Time), pqc.DefaultPolicy()); err != nil {
		return nil, err
	}
	sig.Target, sig.Status, sig.ContentType = target, status, ctype
	if err := ident.VerifySession(cert.SessionPub, "web.content", sig.message(), sig.Sig); err != nil {
		return nil, err
	}
	return sig, nil
}
