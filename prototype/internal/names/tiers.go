package names

import (
	"crypto/mlkem"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"srn/internal/ident"
	"srn/internal/pqc"
)

// Tiers lists the first-tier namespaces in protocol order.
var Tiers = [...]string{"agent", "site", "box", "svc"}

// IsTier checks the consensus vocabulary independently of the exported list.
func IsTier(label string) bool {
	switch label {
	case "agent", "site", "box", "svc":
		return true
	}
	return false
}

// Tier returns the first-tier namespace, or "" for legacy names.
func Tier(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i >= 0 && IsTier(name[i+1:]) {
		return name[i+1:]
	}
	return ""
}

// Registrable returns the on-chain unit that owns name and its subnames.
func Registrable(name string) string {
	i := strings.LastIndexByte(name, '.')
	if i < 0 {
		return name
	}
	if IsTier(name[i+1:]) {
		i = strings.LastIndexByte(name[:i], '.')
	}
	return name[i+1:]
}

// ValidRegistrable checks a new registration under the selected consensus rules.
func ValidRegistrable(name string, tiers bool) error {
	if !tiers {
		return ValidTop(name)
	}
	if err := Valid(name); err != nil {
		return err
	}
	label, tier, ok := strings.Cut(name, ".")
	if !ok || !IsTier(tier) || numericLabel(label) {
		return fmt.Errorf("%w: expected a non-numeric label followed by a known tier", ErrSyntax)
	}
	return nil
}

// FormatURN converts a tiered host (including a subname) to its canonical URN.
func FormatURN(host string) (string, error) {
	if err := Valid(host); err != nil {
		return "", err
	}
	if err := ValidRegistrable(Registrable(host), true); err != nil {
		return "", err
	}
	tier := Tier(host)
	return "srn:" + tier + ":" + strings.TrimSuffix(host, "."+tier), nil
}

// ParseURN returns the host named by a canonical first-tier URN.
func ParseURN(urn string) (string, error) {
	body, ok := strings.CutPrefix(urn, "srn:")
	tier, rest, sep := strings.Cut(body, ":")
	if !ok || !sep || !IsTier(tier) {
		return "", fmt.Errorf("%w: invalid tier URN", ErrSyntax)
	}
	host := rest + "." + tier
	if _, err := FormatURN(host); err != nil {
		return "", err
	}
	return host, nil
}

// BoxPointer identifies a relay mailbox and its ML-KEM-1024 encapsulation key.
type BoxPointer struct {
	RelayID   string `json:"relay_id"`
	MailboxID []byte `json:"mailbox_id"`
	EK        []byte `json:"ek"`
}

// Price quotes a service in base units, capped at MaxTotal.
type Price struct {
	Currency string `json:"currency"`
	Fixed    uint64 `json:"fixed"`
	PerChunk uint64 `json:"per_chunk"`
	PerKiB   uint64 `json:"per_kib"`
	MaxTotal uint64 `json:"max_total"`
}

func (r *Record) tierSigningBytes() []byte {
	if r.AgentCard == nil && r.Box == nil && r.Price == nil {
		return nil
	}
	var card, box, price []byte
	if r.AgentCard != nil {
		raw, _ := json.Marshal(r.AgentCard) // CheckFormat rejects unmarshalable card data.
		d := pqc.H("SRN-NameAgentCard", raw)
		card = d[:]
	}
	if b := r.Box; b != nil {
		box = pqc.Encode([]byte(b.RelayID), b.MailboxID, b.EK)
	}
	if p := r.Price; p != nil {
		price = pqc.Encode([]byte(p.Currency), u64(p.Fixed), u64(p.PerChunk), u64(p.PerKiB), u64(p.MaxTotal))
	}
	return pqc.Encode([]byte("SRN-NameTier-v1"), card, box, price)
}

// agentExpiry bounds use of the card by every credential it depends on.
func (r *Record) agentExpiry() (uint64, error) {
	c := r.AgentCard
	if c == nil || c.Binding == nil {
		return 0, errors.New("names: missing agent card or binding")
	}
	cert, err := ident.DecodeCert(c.Cert)
	if err != nil {
		return 0, err
	}
	return min(c.Expiry, c.Binding.NotAfter, cert.NotAfter), nil
}

func (r *Record) checkTier(tier string) error {
	if tier != "agent" && r.AgentCard != nil || tier != "box" && r.Box != nil || tier != "svc" && r.Price != nil {
		return errors.New("names: record contains a field for another tier")
	}
	if tier == "" {
		return nil
	}
	if r.Delegation == nil {
		return errors.New("names: tiered records require a delegation")
	}
	if err := ValidRegistrable(Registrable(r.Name), true); err != nil {
		return err
	}
	switch tier {
	case "agent":
		c := r.AgentCard
		if c == nil || c.Role != "agent" || c.Binding == nil || c.Attestation == nil {
			return errors.New("names: .agent requires an agent card with a binding and model attestation")
		}
	case "site":
		if !slices.Contains(r.Capabilities, "web.open") {
			return errors.New("names: .site requires web.open")
		}
	case "box":
		b := r.Box
		if b == nil || len(b.MailboxID) != 16 || len(b.EK) != mlkem.EncapsulationKeySize1024 {
			return errors.New("names: .box requires a 16-byte mailbox ID and an ML-KEM-1024 key")
		}
		if id, err := ident.ParseID(b.RelayID); err != nil || id.String() != b.RelayID {
			return errors.New("names: mailbox relay ID must be 64 lowercase hex digits")
		}
		if _, err := mlkem.NewEncapsulationKey1024(b.EK); err != nil {
			return fmt.Errorf("names: mailbox key: %w", err)
		}
	case "svc":
		if len(r.Schemas) == 0 {
			return errors.New("names: .svc requires schema IDs")
		}
		for _, id := range r.Schemas {
			if _, err := hex.DecodeString(id); len(id) != 64 || err != nil || strings.ToLower(id) != id {
				return errors.New("names: schema ID must be 64 lowercase hex digits")
			}
		}
		if p := r.Price; p == nil || p.Currency != "srn" || p.MaxTotal == 0 || p.Fixed > p.MaxTotal {
			return errors.New("names: invalid service price")
		}
	}
	return nil
}
