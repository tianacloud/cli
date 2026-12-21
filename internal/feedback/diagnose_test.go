package feedback

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/tianacloud/cli/internal/clientconfig"
	"github.com/tianacloud/cli/internal/netconfig"
)

func TestDiagnoseMissingALPN(t *testing.T) {
	// A TLS-terminating intermediary can present a trusted cert but omit ALPN.
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected application request")
	}))
	srv.TLS = &tls.Config{NextProtos: []string{}}
	srv.StartTLS()
	defer srv.Close()
	target, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx := netconfig.WithEnvironment(context.Background(), nil)
	untrusted := Diagnose(ctx, target, true, "test")
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(srv.Certificate().Raw))
	if untrusted.Failure != "certificate_verification" || untrusted.Fingerprint != fingerprint || untrusted.TLS != "" {
		t.Fatalf("untrusted: %+v", untrusted)
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	ctx = clientconfig.WithTrust(ctx, &clientconfig.Trust{Roots: roots})
	gateway := Diagnose(ctx, target, true, "test")
	if gateway.Failure != "alpn_h2" || gateway.TLS != "TLS 1.3" || gateway.ALPN != "none" || gateway.Fingerprint != fingerprint {
		t.Fatalf("gateway: %+v", gateway)
	}
	mgr := Diagnose(ctx, target, false, "test")
	if mgr.Failure != "" || mgr.ALPN != "none" || mgr.Route != "direct" {
		t.Fatalf("management: %+v", mgr)
	}
}
