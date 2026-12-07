package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"srn/internal/dht"
	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/transport"
)

func (n *Node) Identity() *dht.Identity { return n.DHT.Identity() }

func (n *Node) selectSession() (*ident.Session, func(*transport.Conn)) {
	own := n.Identity()
	return own.Session, func(c *transport.Conn) {
		netx.ServeRPC(c, func(peer *ident.SessionCert, op string, body json.RawMessage) (any, error) {
			return n.dispatch(own, c, op, body)
		})
	}
}

// connectionCard returns current terms signed by the key this circuit proved.
// If the original card has expired, its still-valid session can certify fresh
// terms for this connection. Keep its old sequence below the public replacement.
func (n *Node) connectionCard(own *dht.Identity) (*ident.AgentCard, error) {
	current := n.Identity()
	if current.Session == own.Session {
		return current.Card, nil
	}
	if time.Now().Unix() >= int64(own.Session.Cert.NotAfter) {
		return nil, errors.New("session expired")
	}
	card := *current.Card
	card.Cert = own.Card.Cert
	card.Expiry = min(card.Expiry, own.Session.Cert.NotAfter)
	card.Seq = own.Card.Seq
	if err := card.SignWith(own.Session); err != nil {
		return nil, err
	}
	return &card, nil
}

// refreshIdentity commits an immutable card/key pair. NAT endpoint updates and
// the renewal timer serialize here, so a republish cannot revert the endpoint.
func (n *Node) refreshIdentity(rotate bool, endpoint string) (*dht.Identity, error) {
	n.identityMu.Lock()
	defer n.identityMu.Unlock()
	if endpoint != "" && n.Cfg.NAT {
		n.natEndpoint = endpoint
	}
	if n.Cfg.NAT {
		endpoint = n.natEndpoint
	}
	old := n.Identity()
	sess := old.Session
	card := *old.Card
	now := time.Now()
	if n.nextSession != nil && !now.Before(time.Unix(int64(n.nextSession.Cert.NotAfter), 0)) {
		n.nextSession = nil
		rotate = true // slept past the staged credential
	}
	if rotate && n.nextSession == nil {
		next, err := ident.NewSession(n.Keys.Root, n.Cfg.SessionLifetime)
		if err != nil {
			return nil, err
		}
		n.nextSession = next
		n.activateAt = now.Add(min(ident.ClockSkew, n.Cfg.SessionLifetime/16))
	}
	if n.nextBinding != nil && now.Unix() >= int64(n.nextBinding.NotAfter) {
		n.nextBinding = nil
	}
	if b := card.Binding; b != nil && n.nextBinding == nil && time.Until(time.Unix(int64(b.NotAfter), 0)) <= 12*time.Hour {
		binding, err := ident.NewOperatorBinding(n.Keys.Operator, sess.ID(), b.OperatorName, b.DescriptorHash, 24*time.Hour)
		if err != nil {
			return nil, err
		}
		n.nextBinding = binding
		if n.activateAt.IsZero() {
			n.activateAt = now.Add(min(ident.ClockSkew, n.Cfg.SessionLifetime/16))
		}
	}
	activate := !n.activateAt.IsZero() && (!now.Before(n.activateAt) || !now.Before(time.Unix(int64(old.Session.Cert.NotAfter), 0)))
	if activate && n.nextSession != nil {
		sess = n.nextSession
		card.Cert = sess.Cert.Encode()
	}
	if activate && n.nextBinding != nil {
		card.Binding = n.nextBinding
	}
	if endpoint != "" {
		card.Endpoint = endpoint
	}
	card.Seq = max(card.Seq+1, uint64(now.UnixNano()))
	card.Expiry = uint64(now.Add(n.Cfg.cardLifetime).Unix())
	if err := card.SignWith(sess); err != nil {
		return nil, err
	}
	if sess != old.Session {
		// Keep the root-signed transition in the key directory, independently of the audit sink.
		if err := WriteWalletRecord(filepath.Join(KeysDir, n.Cfg.Name+".renewal.json"), sess.Cert); err != nil {
			return nil, err
		}
		if err := n.Log.StageSigner(sess); err != nil {
			return nil, err
		}
		select {
		case n.audit <- struct{}{}:
		default:
		}
	}
	n.DHT.SetIdentity(sess, &card)
	if activate {
		n.nextSession = nil
		n.nextBinding = nil
		n.activateAt = time.Time{}
	}
	return n.Identity(), nil
}

// Schedule against signed expiry, including time already spent signing or asleep.
// A small early jitter spreads renewal across nodes started together.
func renewAt(expiry uint64, life time.Duration) time.Time {
	return time.Unix(int64(expiry), 0).Add(-life/2 - time.Duration(rand.Int64N(int64(life/20)+1)))
}

func (n *Node) maintainIdentity(ctx context.Context) {
	defer n.maintenance.Done()
	own := n.Identity()
	rotate := renewAt(own.Session.Cert.NotAfter, n.Cfg.SessionLifetime)
	refresh := renewAt(own.Card.Expiry, n.Cfg.cardLifetime)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		delay := min(time.Until(rotate), time.Until(refresh))
		// Recheck wall time after suspend, even on systems whose timers pause.
		timer.Reset(min(delay, time.Minute))
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		renew := !time.Now().Before(rotate)
		if !renew && time.Now().Before(refresh) {
			continue
		}
		current, err := n.refreshIdentity(renew, "")
		if err != nil {
			n.observe("identity_refresh_failed", map[string]any{"error": err.Error()})
			timer.Reset(min(time.Minute, n.Cfg.SessionLifetime/8))
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			continue
		}
		n.identityMu.Lock()
		staged := n.activateAt
		n.identityMu.Unlock()
		rotate = renewAt(current.Session.Cert.NotAfter, n.Cfg.SessionLifetime)
		if !staged.IsZero() {
			rotate = staged
		}
		refresh = renewAt(current.Card.Expiry, n.Cfg.cardLifetime)
		select {
		case n.publish <- struct{}{}:
		default:
		}
	}
}

// A slow or unavailable discovery peer cannot stall key rotation. Re-ping the
// configured seed to refresh both routing tables, including after a long outage.
func (n *Node) publishCards(ctx context.Context) {
	defer n.maintenance.Done()
	var retry <-chan time.Time
	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-n.publish:
			backoff = time.Second
		case <-retry:
		}
		seedErr := n.bootstrap(ctx)
		if seedErr != nil && ctx.Err() == nil {
			n.observe("seed_refresh_failed", map[string]string{"error": seedErr.Error()})
		}
		if n.publishOnce(ctx) && seedErr == nil {
			retry = time.After(n.Cfg.ackLifetime)
			continue
		}
		retry = time.After(backoff)
		backoff = min(2*backoff, time.Minute)
	}
}

func (n *Node) queuePublish() {
	select {
	case n.publish <- struct{}{}:
	default:
	}
}

func (n *Node) publishOnce(ctx context.Context) bool {
	n.publicationMu.Lock()
	defer n.publicationMu.Unlock()
	n.identityMu.Lock()
	own := n.Identity()
	stale := n.natEndpoint != "" && own.Card.Endpoint != n.natEndpoint
	n.identityMu.Unlock()
	if stale {
		return false
	}
	keys := dht.PublicationKeys(own)
	if own.Card.Seq != n.publishedSeq || !time.Now().Before(n.ackExpiry) {
		n.ackExpiry = time.Now().Add(n.Cfg.ackLifetime)
		n.publishedSeq = own.Card.Seq
		n.acks = make(map[dht.Key]int, len(keys))
	}
	var pending []dht.Key
	for _, key := range keys {
		if n.acks[key] == 0 {
			pending = append(pending, key)
		}
	}
	if len(pending) == 0 {
		return true
	}
	for key, count := range n.DHT.PublishKeys(ctx, own, pending) {
		n.acks[key] = count
	}
	total := 0
	var missing []string
	for _, key := range keys {
		if n.acks[key] == 0 {
			missing = append(missing, key.String())
		}
		total += n.acks[key]
	}
	if len(missing) > 0 {
		n.observe("card_publish_failed", map[string]any{"seq": own.Card.Seq, "missing": missing, "stored_at": total})
		return false
	}
	n.observe("card_published", map[string]any{"keys": cardKeys(own), "seq": own.Card.Seq, "stored_at": total})
	return true
}

func (n *Node) pingSeed(ctx context.Context) (*ident.AgentCard, error) {
	var id ident.ID
	var err error
	if n.Cfg.SeedID != "" {
		id, err = ident.ParseID(n.Cfg.SeedID)
	} else {
		id, err = RootID(n.Cfg.SeedName)
	}
	if err != nil {
		return nil, err
	}
	own := n.Identity()
	tc, err := netx.DialContext(ctx, n.Cfg.SeedEndpoint, own.Session, &id, n.obs, dht.CallTimeout)
	if err != nil {
		return nil, err
	}
	defer tc.Close()
	var card ident.AgentCard
	if err := (&netx.Client{C: tc, Timeout: dht.CallTimeout}).Call("dht.ping", own.Card, &card); err != nil {
		return nil, err
	}
	cert, err := ident.DecodeCert(card.Cert)
	if err != nil || cert.ID() != id {
		return nil, errors.New("bootstrap card does not belong to seed")
	}
	return &card, nil
}

// Track accepted sockets before the first handshake byte, through RPC hijack.
type ownedListener struct {
	net.Listener
	mu          sync.Mutex
	connections map[*ownedConn]struct{}
	closed      bool
}
type ownedConn struct {
	net.Conn
	owner *ownedListener
}

func (c *ownedConn) Close() error {
	c.owner.mu.Lock()
	delete(c.owner.connections, c)
	c.owner.mu.Unlock()
	return c.Conn.Close()
}
func (l *ownedListener) Accept() (net.Conn, error) {
	raw, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		raw.Close()
		return nil, net.ErrClosed
	}
	c := &ownedConn{raw, l}
	l.connections[c] = struct{}{}
	return c, nil
}
func (l *ownedListener) Close() error {
	err := l.Listener.Close()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	for c := range l.connections {
		c.Conn.Close()
		delete(l.connections, c)
	}
	return err
}

// StopNetwork interrupts accepted sockets and context-owned outbound connections.
func (n *Node) StopNetwork() {
	n.mu.Lock()
	n.cancel()
	n.mu.Unlock()
	if n.ln != nil {
		n.ln.Close()
	}
}

// Serialize admission with shutdown before waiting for hijacked handlers.
func (n *Node) beginCircuit() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.ctx.Err() != nil {
		return false
	}
	n.circuits.Add(1)
	return true
}

func (n *Node) Close() { n.CloseWithResult(nil) }

// CloseWithResult leaves the log in its writer's custody if final fsync stalls.
func (n *Node) CloseWithResult(result error) {
	n.closeOnce.Do(func() {
		done := make(chan struct{})
		go func() {
			defer close(done)
			n.StopNetwork()
			n.circuits.Wait()
			n.maintenance.Wait()
			n.auditStop <- fmt.Sprint(result)
			if n.chainRPC != nil {
				n.chainRPC.Close()
			}
			<-n.auditDone
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			go fmt.Fprintln(os.Stderr, "shutdown timed out; final events may be missing")
		}
	})
}
