package gitremote

import (
	"context"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/tianacloud/cli/internal/clientconfig"
	"github.com/tianacloud/cli/internal/netconfig"
	"github.com/tianacloud/cli/internal/quota"
	"github.com/tianacloud/cli/internal/supervisor"
	tiana "github.com/tianacloud/sdk-go"
)

func TestGitConnectReportsPreNetworkFailureStage(t *testing.T) {
	endpoint, err := supervisor.ParseEndpoint("ep-0" + strings.Repeat("a", 25) + ".db.example.test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := clientconfig.WithTrust(netconfig.WithEnvironment(context.Background(), nil), &clientconfig.Trust{})
	t.Setenv("TIANA_TOKEN", "tia_"+strings.Repeat("A", 44))

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedPort := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name    string
		address string
		want    string
	}{
		{"dns", "nonexistent-gateway.invalid:443", "Gateway DNS resolution failed"},
		{"tcp_refused", net.JoinHostPort("127.0.0.1", strconv.Itoa(closedPort)), "Gateway TCP connection refused"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			if scenario.name == "dns" {
				// Exercise the DNS classification independently of resolver latency.
				previous := net.DefaultResolver
				t.Cleanup(func() { net.DefaultResolver = previous })
				net.DefaultResolver = &net.Resolver{
					PreferGo: true,
					Dial: func(context.Context, string, string) (net.Conn, error) {
						return nil, &net.DNSError{Err: "no such host", IsNotFound: true}
					},
				}
			}
			t.Setenv("TIANA_GATEWAY_ADDRESS", scenario.address)
			_, err := connect(ctx, endpoint)
			if err == nil || !strings.Contains(err.Error(), scenario.want) || !strings.Contains(err.Error(), "request ID req-") {
				t.Fatalf("Git connection diagnostic=%v, want %q and request ID", err, scenario.want)
			}
		})
	}
}

func TestGatewayQuotaHint(t *testing.T) {
	failure := connectError(&tiana.Error{Kind: tiana.Gateway, Status: 403, Code: "QUOTA_EXCEEDED"})
	if !strings.Contains(failure.Error(), "QUOTA_EXCEEDED") || !strings.Contains(failure.Error(), quota.UsageURL) || !strings.Contains(failure.Error(), "算力") {
		t.Fatal(failure)
	}
}
