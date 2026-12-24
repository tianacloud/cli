package feedback

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http/httptrace"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/tianacloud/cli/internal/clientconfig"
	"github.com/tianacloud/cli/internal/netconfig"
	"github.com/tianacloud/sdk-go/outbound"
)

// Report keeps only observations suitable for review before submission.
type Report struct {
	CheckedAt     time.Time `json:"checked_at"`
	OS            string    `json:"os"`
	Kernel        string    `json:"kernel,omitempty"`
	Arch          string    `json:"arch"`
	CLI           string    `json:"cli_version"`
	Target        string    `json:"target"`
	TransportMode string    `json:"transport_mode,omitempty"`
	Route         string    `json:"route,omitempty"`
	DNS           string    `json:"dns,omitempty"`
	Connected     bool      `json:"connected"`
	TLS           string    `json:"tls,omitempty"`
	ALPN          string    `json:"alpn,omitempty"`
	Issuer        string    `json:"issuer,omitempty"`
	Fingerprint   string    `json:"leaf_sha256,omitempty"`
	Failure       string    `json:"failure,omitempty"`
	ProxyStatus   int       `json:"proxy_status,omitempty"`
}

// Diagnose stops after the verified handshake. Probe failures are evidence,
// so return the partial report even when the target cannot be reached.
func Diagnose(ctx context.Context, target *url.URL, gateway bool, version string) Report {
	r := Report{
		CheckedAt: time.Now().UTC(), OS: runtime.GOOS, Kernel: kernelRelease(),
		Arch: runtime.GOARCH, CLI: version, Target: "management",
	}
	cfg := &tls.Config{ServerName: target.Hostname(), MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}}
	if gateway {
		r.Target = "gateway"
		r.TransportMode = netconfig.TransportMode(ctx)
		cfg.MinVersion, cfg.MaxVersion = tls.VersionTLS13, tls.VersionTLS13
		cfg.NextProtos = []string{"h2"}
	}
	if trust := clientconfig.FromContext(ctx); trust != nil {
		cfg.RootCAs = trust.Roots
	}
	policy, err := netconfig.Policy(ctx)
	if err != nil {
		r.Failure = "proxy_configuration"
		return r
	}
	proxy, err := policy.ProxyForURL(target)
	if err != nil {
		r.Failure = "proxy_configuration"
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if proxy != nil {
		r.Route, r.DNS = proxy.Scheme, "proxy"
	} else {
		r.Route = "direct"
		// Observe the dialer's lookup without a second DNS request or exposing IPs.
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{DNSDone: func(info httptrace.DNSDoneInfo) {
			if info.Err != nil {
				r.DNS = "failed"
			} else {
				r.DNS = fmt.Sprintf("resolved (%d)", len(info.Addrs))
			}
		}})
	}
	raw, err := policy.DialTunnel(ctx, outbound.Target{URL: target})
	if err != nil {
		var pe *outbound.Error
		var de *net.DNSError
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			r.Failure = "dial_timeout"
		case errors.As(err, &pe):
			r.Failure, r.ProxyStatus = string(pe.Kind), pe.ProxyStatus
		case errors.As(err, &de):
			r.Failure = "dns"
		default:
			r.Failure = "tcp"
		}
		return r
	}
	r.Connected = true
	conn := tls.Client(raw, cfg)
	defer conn.Close()
	if err := conn.HandshakeContext(ctx); err != nil {
		var certErr *tls.CertificateVerificationError
		switch {
		case errors.As(err, &certErr):
			r.Failure = "certificate_verification"
			r.certificate(certErr.UnverifiedCertificates)
		case errors.Is(err, context.DeadlineExceeded):
			r.Failure = "tls_timeout"
		default:
			r.Failure = "tls_handshake"
		}
		return r
	}
	state := conn.ConnectionState()
	r.TLS = tls.VersionName(state.Version)
	r.ALPN = state.NegotiatedProtocol
	if r.ALPN == "" {
		r.ALPN = "none"
	}
	if gateway && state.NegotiatedProtocol != "h2" {
		r.Failure = "alpn_h2"
	}
	r.certificate(state.PeerCertificates)
	return r
}

func (r *Report) certificate(chain []*x509.Certificate) {
	if len(chain) == 0 {
		return
	}
	issuer := chain[0].Issuer.CommonName
	if issuer == "" {
		issuer = strings.Join(chain[0].Issuer.Organization, ", ")
	}
	r.Issuer = strings.Join(strings.Fields(issuer), " ")
	r.Fingerprint = fmt.Sprintf("%x", sha256.Sum256(chain[0].Raw))
}
