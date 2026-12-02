package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestLoginHandoverCodeSavesCredentialPreservesOtherOriginAndHidesTokens(t *testing.T) {
	const (
		accessSecret  = "tia_cli_secret_access_token_do_not_print"
		refreshSecret = "tia_rt_secret_refresh_token_do_not_print"
	)
	var received map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/token" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if received["code"] != "ch_ah_test.secret.auth" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  accessSecret,
			"refresh_token": refreshSecret,
			"token_type":    "Bearer",
			"expires_in":    43200,
			"user": map[string]string{
				"user_id":      "usr-handover-1",
				"tenant_id":    "ten-handover-1",
				"display_name": "Handover User",
			},
		})
	}))
	defer server.Close()

	env := newTestEnv(t, server.URL)
	// Pre-populate another origin so we verify multi-origin preservation.
	saveTestCredential(t, "https://other.example.test", env.credentialsPath, "other")

	var out, diag bytes.Buffer
	exit := runCLI(t.Context(), []string{"login", "--code", "ch_ah_test.secret.auth", "--json"}, strings.NewReader(""), &out, &diag)
	if exit != 0 {
		t.Fatalf("exit=%d stdout=%s stderr=%s", exit, out.String(), diag.String())
	}
	if received["grant_type"] != "cli_handover" || received["code"] != "ch_ah_test.secret.auth" {
		t.Fatalf("unexpected token request: %+v", received)
	}
	if strings.Contains(out.String(), accessSecret) || strings.Contains(out.String(), refreshSecret) ||
		strings.Contains(diag.String(), accessSecret) || strings.Contains(diag.String(), refreshSecret) {
		t.Fatalf("raw tokens leaked in output: stdout=%q stderr=%q", out.String(), diag.String())
	}
	got := readLoginJSON(t, &out)
	if got.Status != "succeeded" || got.Data["logged_in"] != true || got.Data["user_id"] != "usr-handover-1" || got.Data["tenant_id"] != "ten-handover-1" {
		t.Fatalf("unexpected JSON result: %+v", got)
	}

	rawFile, err := os.ReadFile(env.credentialsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawFile), "https://other.example.test") || !strings.Contains(string(rawFile), server.URL) {
		t.Fatalf("multi-origin credentials not preserved: %s", string(rawFile))
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(env.credentialsPath)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Fatalf("credentials.json mode = %o, want 0600", mode)
		}
	}

	// Verify tiana status --auth-only --json reports logged_in=true immediately.
	out.Reset()
	diag.Reset()
	if code := runCLI(t.Context(), []string{"status", "--auth-only", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"logged_in":true`) {
		t.Fatalf("status --auth-only failed: exit=%d out=%s err=%s", code, out.String(), diag.String())
	}
}

func TestLoginHandoverCodeErrorsAndMutualExclusion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer server.Close()
	_ = newTestEnv(t, server.URL)

	var out, diag bytes.Buffer
	if exit := runCLI(t.Context(), []string{"login", "--code", "expired-code", "--json"}, strings.NewReader(""), &out, &diag); exit != 5 {
		t.Fatalf("rejected code exit=%d want 5, out=%s", exit, out.String())
	} else {
		got := readLoginJSON(t, &out)
		if got.Status != "failed" || got.Error.Code != "AUTH_CODE_INVALID" {
			t.Fatalf("unexpected error JSON: %+v", got)
		}
	}

	out.Reset()
	diag.Reset()
	if exit := runCLI(t.Context(), []string{"login", "--code", "abc", "--start", "--json"}, strings.NewReader(""), &out, &diag); exit == 0 {
		t.Fatalf("expected mutual exclusion error for --code --start")
	}
}
