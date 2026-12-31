package main

import (
	"bytes"
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tianacloud/cli/internal/authclient"
)

const testQuotaResponse = `{"tenant_id":"tenant","compute_used":"123","storage_used":"456","updated_at":1790083200123,"period_start":1789948800000,"period_end":1792540800000,"instances_used":"2","public_network_used":"25","file_storage_used":"42","file_compute_used":"100","file_reserved_bytes":"8","public_network_blocked":false,"limits":{"compute":"10000","storage_bytes":"2000000000","max_instances":"3","public_network_bytes":"100"},"blocked":false,"reason":""}`

const usagePage = "https://console.tianacloud.com/console/usage"

func blockedUsage(reason string) string {
	return strings.Replace(testQuotaResponse, `"blocked":false,"reason":""`, `"blocked":true,"reason":"`+reason+`"`, 1)
}

const testSpaceResponse = `{"tenant_id":"tenant","display_name":"Test space","role":"tenant_owner","revision":"1","is_default":true,"can_manage":true,"can_set_admin":true}`

func TestStatusUsesExplicitOrigin(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer access-usr_saved" {
			t.Error("unexpected mutation or account")
		}
		switch r.URL.Path {
		case "/api/v1/auth/transactions/whoami":
			io.WriteString(w, `{"user":{"user_id":"usr_saved","tenant_id":"tenant","email":"saved@example.test"}}`)
		case "/api/v1/tenant":
			io.WriteString(w, testSpaceResponse)
		case "/api/v1/usage":
			io.WriteString(w, testQuotaResponse)
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_saved")
	t.Setenv("TIANA_API_ORIGIN", server.URL)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diag bytes.Buffer
	if code := runCLI(context.Background(), []string{"--ca-file", caFile, "status"}, nil, &out, &diag); code != 0 || requests != 3 || !strings.Contains(out.String(), "saved@example.test") {
		t.Fatalf("code=%d requests=%d out=%s diagnostics=%s", code, requests, &out, &diag)
	}
}

func TestStatusLoginAndQuota(t *testing.T) {
	for _, mode := range []string{"success", "unknown", "maximum", "blocked", "quota-failed", "quota-malformed", "quota-bad-number", "quota-null-required", "signed-out"} {
		t.Run(mode, func(t *testing.T) {
			authCalls, usageCalls := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected mutation/login")
					w.WriteHeader(500)
					return
				}
				switch r.URL.Path {
				case "/api/v1/auth/transactions/whoami":
					authCalls++
					io.WriteString(w, `{"user":{"user_id":"usr_status","tenant_id":"tenant","email":"status@example.test","display_name":"Test User","username":"testuser"},"access_token":"PRIVATE_ACCOUNT_SECRET"}`)
				case "/api/v1/tenant":
					io.WriteString(w, testSpaceResponse)
				case "/api/v1/usage":
					usageCalls++
					if r.URL.Query().Get("page_size") != "1" || r.URL.Query().Get("page") != "1" || len(r.URL.Query()) != 2 {
						t.Error("unexpected usage selection")
					}
					if mode == "quota-failed" {
						w.WriteHeader(404)
						io.WriteString(w, `{"error":{"code":"NOT_FOUND","message":"PRIVATE_QUOTA_SECRET"}}`)
						return
					}
					if mode == "quota-malformed" {
						io.WriteString(w, `{"tenant_id":"tenant"}`)
						return
					}
					body := testQuotaResponse
					if mode == "quota-bad-number" {
						body = strings.ReplaceAll(body, `"compute_used":"123"`, `"compute_used":"PRIVATE_BAD_NUMBER"`)
					}
					if mode == "quota-null-required" {
						body = strings.ReplaceAll(body, `"compute":"10000"`, `"compute":null`)
					}
					if mode == "unknown" {
						body = strings.ReplaceAll(body, `"storage_used":"456"`, `"storage_used":null`)
						body = strings.ReplaceAll(body, `"updated_at":1790083200123`, `"updated_at":null`)
					}
					if mode == "maximum" {
						body = strings.ReplaceAll(body, `"compute_used":"123"`, `"compute_used":"18446744073709551615"`)
						body = strings.ReplaceAll(body, `"compute":"10000"`, `"compute":"0"`)
					}
					if mode == "blocked" {
						body = blockedUsage("compute")
					}
					io.WriteString(w, body)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			env := newTestEnv(t, server.URL)
			if mode != "signed-out" {
				saveTestCredential(t, server.URL, env.credentialsPath, "usr_status")
			}
			if err := os.WriteFile(env.tokensPath, []byte("PRIVATE_LOCAL_TOKEN"), 0600); err != nil {
				t.Fatal(err)
			}
			var out, diag bytes.Buffer
			code := runCLI(context.Background(), []string{"status"}, strings.NewReader(""), &out, &diag)
			if strings.Contains(out.String()+diag.String(), "PRIVATE_") {
				t.Fatal("status leaked credentials/error body")
			}
			for _, hidden := range []string{"Signed in as", "User ID:", "Management:", "Tenant:", "usr_status", server.URL} {
				if strings.Contains(out.String(), hidden) {
					t.Errorf("status displays removed field %q: %s", hidden, &out)
				}
			}
			if mode == "signed-out" {
				if code != 1 || authCalls != 0 || usageCalls != 0 || !strings.Contains(out.String(), "Not signed in") || !strings.Contains(diag.String(), "tiana login") {
					t.Fatalf("code=%d requests=%d/%d out=%s diag=%s", code, authCalls, usageCalls, &out, &diag)
				}
				return
			}
			if !strings.Contains(out.String(), "status@example.test") {
				t.Fatalf("missing account: %s", &out)
			}
			if strings.HasPrefix(mode, "quota-") {
				if code != 1 || !strings.Contains(out.String(), "Quota: unavailable") {
					t.Fatalf("code=%d out=%s diag=%s", code, &out, &diag)
				}
				return
			}
			if code != 0 || authCalls != 1 || usageCalls != 1 || diag.Len() != 0 {
				t.Fatalf("code=%d requests=%d/%d diag=%s", code, authCalls, usageCalls, &diag)
			}
			for _, want := range []string{"Compute", "Storage (bytes)", "Instances", "Quota period: 2026-09-21T00:00:00Z to 2026-10-21T00:00:00Z", "2000000000"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("missing %s: %s", want, &out)
				}
			}
			if mode == "success" {
				for _, want := range []string{"USAGE", "PROGRESS", "1.2%", "<0.1%", "66.7%", "[█████████████░░░░░░░]"} {
					if !strings.Contains(out.String(), want) {
						t.Errorf("missing quota progress %q: %s", want, &out)
					}
				}
			}
			if mode == "unknown" && strings.Count(out.String(), "unknown") < 2 {
				t.Fatalf("unknown shown as zero: %s", &out)
			}
			if mode == "maximum" && !strings.Contains(out.String(), "18446744073709551615") {
				t.Fatalf("lost uint64 precision: %s", &out)
			}
			if mode == "blocked" && (!strings.Contains(out.String(), "Blocked: yes") || !strings.Contains(out.String(), "算力已耗尽") || !strings.Contains(out.String(), usagePage)) {
				t.Fatalf("blocked state absent: %s", &out)
			}
		})
	}
}

func TestStatusCommandReplacesWhoami(t *testing.T) {
	t.Setenv("TIANA_API_ORIGIN", "")
	for _, args := range [][]string{{"whoami"}, {"whoami", "--help"}, {"help", "whoami"}, {"status", "extra"}} {
		var out, diag bytes.Buffer
		if code := runCLI(context.Background(), args, strings.NewReader(""), &out, &diag); code != 2 || out.Len() != 0 {
			t.Fatalf("args=%v code=%d out=%s", args, code, &out)
		}
	}
	var out, diag bytes.Buffer
	if code := runCLI(context.Background(), []string{"--help"}, strings.NewReader(""), &out, &diag); code != 0 || strings.Contains(out.String(), "whoami") || !strings.Contains(out.String(), "status") {
		t.Fatalf("wrong help: %s", &out)
	}
}

func TestStatusQuotaProgress(t *testing.T) {
	zero, one, two, max := uint64(0), uint64(1), uint64(2), ^uint64(0)
	belowMax := max - 1
	for _, tc := range []struct {
		name         string
		used         *uint64
		limit        uint64
		percent, bar string
	}{
		{"empty", &zero, 10, "0.0%", "[░░░░░░░░░░░░░░░░░░░░]"},
		{"half", &one, 2, "50.0%", "[██████████░░░░░░░░░░]"},
		{"rounded", &two, 3, "66.7%", "[█████████████░░░░░░░]"},
		{"full", &two, 2, "100.0%", "[████████████████████]"},
		{"over", &two, 1, "200.0%", "[████████████████████]"},
		{"tiny", &one, max, "<0.1%", "[░░░░░░░░░░░░░░░░░░░░]"},
		{"near-full", &belowMax, max, ">99.9%", "[███████████████████░]"},
		{"just-over", &max, belowMax, ">100.0%", "[████████████████████]"},
		{"maximum", &max, 1, "1844674407370955161500.0%", "[████████████████████]"},
		{"max-equal", &max, max, "100.0%", "[████████████████████]"},
		{"unknown", nil, 10, "unknown", "-"},
		{"unknown-zero", nil, 0, "unknown", "-"},
		{"zero-limit-empty", &zero, 0, "n/a", "-"},
		{"zero-limit-used", &max, 0, "n/a", "-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			percent, bar := statusQuotaProgress(tc.used, tc.limit)
			if percent != tc.percent || bar != tc.bar {
				t.Fatalf("got %s %s; want %s %s", percent, bar, tc.percent, tc.bar)
			}
		})
	}
}

func TestStatusSpaceQuotaPrecisionAndUnknowns(t *testing.T) {
	for _, mode := range []string{"precision", "unknown", "space-failed", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			webManagementFixture(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/auth/transactions/whoami":
					io.WriteString(w, `{"user":{"user_id":"owner","tenant_id":"tenant"},"sync_status":"pending","job_id":9007199254740993}`)
				case "/api/v1/tenant":
					if mode == "space-failed" {
						w.WriteHeader(503)
						return
					}
					io.WriteString(w, testSpaceResponse)
				case "/api/v1/usage":
					if mode == "blocked" {
						io.WriteString(w, blockedUsage("compute_and_storage"))
						return
					}
					body := strings.ReplaceAll(testQuotaResponse, `"25"`, `"18446744073709551615"`)
					body = strings.ReplaceAll(body, `"public_network_blocked":false`, `"public_network_blocked":true`)
					if mode == "unknown" {
						body = strings.ReplaceAll(body, `"file_storage_used":"42"`, `"file_storage_used":null`)
					}
					io.WriteString(w, body)
				default:
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(500)
				}
			})
			code, result, diag := runSpaceJSON(t, "status")
			expected := 0
			if mode == "space-failed" {
				expected = 1
			}
			if code != expected {
				t.Fatalf("code=%d result=%v diag=%s", code, result, diag)
			}
			data := result["data"].(map[string]any)
			quota := data["quota"].(map[string]any)
			if mode == "blocked" {
				if quota["usage_url"] != usagePage || !strings.Contains(quota["message"].(string), "存储也已超限") {
					t.Fatal(quota)
				}
				return
			}
			if quota["usage_url"] != nil {
				t.Fatal(quota)
			}
			if data["job_id"] != "9007199254740993" || quota["public_network_used"] != "18446744073709551615" || quota["public_network_blocked"] != true || quota["blocked"] != false {
				t.Fatalf("data=%v", data)
			}
			if mode == "unknown" && quota["file_storage_used"] != nil {
				t.Fatalf("quota=%v", quota)
			}
			if mode == "space-failed" && (data["space"] != nil || data["logged_in"] != true) {
				t.Fatalf("data=%v", data)
			}
		})
	}
}

func TestStatusGrantUsage(t *testing.T) {
	for _, tc := range []struct{ measured, paid, opening, want uint64 }{
		{1050000, 50000, 0, 1000000}, {5, 0, 80, 85}, {1, 2, 7, 7}, {^uint64(0), 0, 1, ^uint64(0)},
	} {
		if got := grantUsed(&tc.measured, &tc.paid, &tc.opening); *got != tc.want {
			t.Fatal(tc, *got)
		}
	}
	if grantUsed(nil, nil, nil) != nil {
		t.Fatal("unknown measurement")
	}
}

func TestStatusComputePackAtWeeklyLimit(t *testing.T) {
	var q authclient.TenantUsage
	used, paid, opening, limit, balance := uint64(105), uint64(6), uint64(1), uint64(100), uint64(15)
	q.ComputeUsed, q.PackComputeUsed, q.OpeningCompute = &used, &paid, &opening
	q.Limits.Compute, q.ComputePackRemaining = &limit, &balance
	var out bytes.Buffer
	writeStatusQuota(&out, q)
	if !strings.Contains(out.String(), "Using compute pack") {
		t.Fatal(out.String())
	}
	opening = 0
	out.Reset()
	writeStatusQuota(&out, q)
	if strings.Contains(out.String(), "Using compute pack") {
		t.Fatal(out.String())
	}
}
