package web

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"

	"srn/internal/ident"
	"srn/internal/netx"
	"srn/internal/transport"
)

var (
	errLegacyWebRelay = errors.New("this relay does not support free web circuits (relay.web); upgrade the relay")
	errWebNotParked   = errors.New("this web site is not parked at the relay")
	errWebRelayFull   = errors.New("the relay's free web circuit limit was reached")
)

func splitWebRelay(ep string) (ident.ID, string, error) {
	id, addr, ok := strings.Cut(strings.TrimPrefix(ep, "relay:"), "@")
	rid, err := ident.ParseID(id)
	host, port, splitErr := net.SplitHostPort(addr)
	if !ok || err != nil || splitErr != nil || host == "" || port == "" {
		return ident.ID{}, "", errors.New("invalid web relay endpoint")
	}
	return rid, addr, nil
}

// Resolve DNS once and carry the checked IP into the actual relay dial.
func publicWebEndpoint(ctx context.Context, ep string) (string, error) {
	if !strings.HasPrefix(ep, "relay:") {
		return PublicEndpointContext(ctx, ep)
	}
	rid, addr, err := splitWebRelay(ep)
	if err != nil {
		return "", err
	}
	public, err := PublicEndpointContext(ctx, addr)
	if err != nil {
		return "", err
	}
	return "relay:" + rid.String() + "@" + public, nil
}

func dialWebRelay(ctx context.Context, me *ident.Session, site ident.ID, ep string, obs netx.WireObserver) (*transport.Conn, error) {
	rid, addr, err := splitWebRelay(ep)
	if err != nil {
		return nil, err
	}
	outer, err := netx.DialContext(ctx, addr, me, &rid, obs, netx.DialBudget)
	if err != nil {
		return nil, err
	}
	err = (&netx.Client{C: outer, Timeout: netx.DialBudget, MaxResponse: 1024}).Call("relay.web", map[string]string{"target_id": site.String()}, nil)
	if err != nil {
		outer.Close()
		var remote *netx.RemoteError
		if errors.As(err, &remote) {
			switch remote.Msg {
			case "relay: unknown op":
				return nil, errLegacyWebRelay
			case "relay: web site is not parked here":
				return nil, errWebNotParked
			case "relay: free web circuit limit reached":
				return nil, errWebRelayFull
			}
		}
		return nil, err
	}
	outer.SetDeadline(time.Now().Add(netx.DialBudget))
	inner, err := transport.Client(outer, me, transport.Options{Expect: &site})
	if err != nil {
		outer.Close()
		return nil, err
	}
	inner.SetDeadline(time.Time{})
	return inner, nil
}
