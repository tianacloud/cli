package gitremote

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/tianacloud/cli/internal/diagnostics"
	"github.com/tianacloud/cli/internal/netconfig"
	"github.com/tianacloud/cli/internal/quota"
	"github.com/tianacloud/cli/internal/supervisor"
	tiana "github.com/tianacloud/sdk-go"
	"github.com/tianacloud/sdk-go/outbound"
)

type gitTunnel struct {
	*tiana.Tunnel
	client *tiana.Client
}

func (t *gitTunnel) RequestID() string { return t.Metadata().RequestID }
func (t *gitTunnel) Close() error {
	_ = t.Tunnel.Close()
	return t.client.Close()
}

func connect(ctx context.Context, repo supervisor.Endpoint) (tunnel, error) {
	cfg, err := configurationWithContext(ctx, repo)
	if err != nil {
		return nil, err
	}
	var token *tiana.Token
	if cfg.token != nil {
		defer cfg.token.Destroy()
		token, err = tiana.NewToken(string(cfg.token.BytesForHandoff()))
		if err != nil {
			return nil, err
		}
	}
	var requestID string
	settings := tiana.Config{Endpoint: repo.Hostname(), Port: repo.Port(), RootCAs: cfg.roots, Network: cfg.network, DialAddress: cfg.address, Token: token,
		OnRequestID: func(id string) {
			requestID = id
			diagnostics.Write(ctx, "git", id)
			if identity, ok := ctx.Value(requestIdentityKey{}).(*requestIdentity); ok {
				identity.set(id)
			}
		}}
	if err := netconfig.Native(ctx, &settings); err != nil {
		return nil, err
	}
	client, err := tiana.NewClient(settings)
	if err != nil {
		return nil, err
	}
	stream, err := client.Connect(ctx, tiana.Git)
	if err != nil {
		_ = client.Close()
		return nil, gitConnectionError(connectError(err), requestID)
	}
	return &gitTunnel{stream, client}, nil
}

func connectError(err error) error {
	var proxy *outbound.Error
	var dns *net.DNSError
	var e *tiana.Error
	switch {
	case errors.As(err, &proxy):
		return proxy
	case errors.As(err, &dns):
		return errors.New("Gateway DNS resolution failed")
	case errors.Is(err, connectionRefused):
		return errors.New("Gateway TCP connection refused")
	case errors.As(err, &e):
		switch e.Kind {
		case tiana.Gateway:
			if e.Code == quota.Exceeded {
				return fmt.Errorf("%s: %s%s", quota.Exceeded, quota.Check, quota.Action)
			}
			return fmt.Errorf("Gateway CONNECT rejected (HTTP %d)", e.Status)
		case tiana.TCP:
			return errors.New("Gateway TCP connection failed")
		case tiana.TLS:
			return fmt.Errorf("Gateway TLS verification/handshake or HTTP/2 negotiation failed: %w", err)
		case tiana.Response:
			return errors.New("invalid Gateway CONNECT success envelope")
		}
	}
	return err
}
