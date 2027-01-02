package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tianacloud/cli/internal/authclient"
)

func TestCLIHomeCapability(t *testing.T) {
	var out, diag bytes.Buffer
	var result struct {
		Data struct {
			CLIHome bool `json:"cli_home"`
		} `json:"data"`
	}
	if code := runCLI(t.Context(), []string{"version", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || json.Unmarshal(out.Bytes(), &result) != nil || !result.Data.CLIHome {
		t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
	}
}

func TestCLIHomeOverridesPendingFile(t *testing.T) {
	profile := t.TempDir()
	t.Setenv("TIANA_CLI_HOME", profile)
	t.Setenv("TIANA_PENDING_COMMAND_FILE", filepath.Join(t.TempDir(), "other.json"))
	store, err := newPendingStore()
	if err != nil || filepath.Dir(store.Path) != profile {
		t.Fatalf("pending store escaped profile: %v, %v", store, err)
	}
}

func TestCLIHomeUsesSelectedLoginAfterSpaceSwitch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/me/tenants":
			w.Write([]byte(`{"items":[{"tenant_id":"other"},{"tenant_id":"bound"}]}`))
		case "POST /api/v1/me/tenant":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["tenant_id"] != "bound" {
				t.Error("unexpected switch target")
			}
			w.Write([]byte(`{"access_token":"selected","refresh_token":"refresh","expires_in":3600,"user":{"user_id":"user","tenant_id":"bound"}}`))
		case "GET /api/v1/instances":
			if r.Header.Get("Authorization") != "Bearer selected" {
				t.Error("did not use selected space")
			}
			w.Write([]byte(`{"items":[],"page":1,"page_size":20}`))
		default:
			t.Errorf("unexpected request to %s", r.URL.Path)
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	t.Setenv("TIANA_API_ORIGIN", server.URL)
	t.Setenv("TIANA_EXPECTED_TENANT_ID", "stale")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	profile := t.TempDir()
	t.Setenv("TIANA_CLI_HOME", profile)
	store := authclient.NewFileStore(filepath.Join(profile, "credentials.json"), server.URL)
	if err := store.Save(authclient.Credential{AccessToken: "other", RefreshToken: "refresh", ExpiresAt: time.Now().Add(time.Hour), User: authclient.User{ID: "user", TenantID: "other"}}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"space", "list"}, {"space", "switch", "bound"}, {"web", "list"}} {
		if code, result, diag := runSpaceJSON(t, args...); code != 0 {
			t.Fatalf("args=%v result=%v diag=%s", args, result, diag)
		}
	}
}
