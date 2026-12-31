package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInstanceCreateJSON(t *testing.T) {
	for _, product := range []string{"sqlite", "git"} {
		for _, mode := range []string{"accepted", "succeeded", "failure"} {
			t.Run(product+"/"+mode, func(t *testing.T) {
				posts := 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/api/v1/app-types":
						io.WriteString(w, appTypesResponse(product))
					case "/api/v1/instances":
						posts++
						if mode == "failure" {
							w.WriteHeader(403)
							io.WriteString(w, `{"error":{"code":"FORBIDDEN"}}`)
							return
						}
						w.WriteHeader(202)
						io.WriteString(w, `{"instance_id":"inst_cli","job_id":17}`)
					case "/api/v1/jobs/17":
						w.WriteHeader(404)
						io.WriteString(w, `{"error":{"code":"NOT_FOUND"}}`)
					case "/api/v1/instances/inst_cli":
						fmt.Fprintf(w, `{"id":"inst_cli","engine":%q,"product_state":"ACTIVE"}`, product)
					default:
						t.Errorf("unexpected path %s", r.URL.Path)
						w.WriteHeader(404)
					}
				}))
				defer server.Close()
				env := newTestEnv(t, server.URL)
				saveTestCredential(t, server.URL, env.credentialsPath, "usr_cli")
				args := []string{product, "create", "demo", "--json"}
				if mode == "succeeded" {
					args = append(args, "--wait")
				}
				var out, diag bytes.Buffer
				code := runCLI(context.Background(), args, strings.NewReader(""), &out, &diag)
				var result struct {
					Status string
					Data   struct {
						InstanceID string `json:"instance_id"`
						JobID      uint64 `json:"job_id"`
					}
					Error any
				}
				decoder := json.NewDecoder(&out)
				if err := decoder.Decode(&result); err != nil {
					t.Fatalf("invalid JSON: %v stderr=%s", err, &diag)
				}
				if err := decoder.Decode(new(any)); err != io.EOF {
					t.Fatalf("extra stdout: %v", err)
				}
				if posts != 1 {
					t.Fatalf("posts=%d", posts)
				}
				if mode == "failure" {
					if code == 0 || result.Status != "failed" || result.Error == nil {
						t.Fatalf("failure: %+v code=%d", result, code)
					}
					return
				}
				if code != 0 || result.Status != mode || result.Data.InstanceID != "inst_cli" || result.Data.JobID != 17 {
					t.Fatalf("result=%+v code=%d stderr=%s", result, code, &diag)
				}
			})
		}
	}
}

func TestCreateIdentityIgnoresJSONFormat(t *testing.T) {
	got := createIdentityArguments([]string{"--json", "--wait", "-m", "--json", "--", "--json"})
	if !sameStrings(got, []string{"-m", "--json", "--", "--json"}) {
		t.Fatalf("identity=%q", got)
	}
}

func TestCreateQuotaRejection(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{"web", "算力已耗尽"}, {"compute", "算力已耗尽"}, {"storage", "存储已超限"}, {"unavailable", "空间配额受限"}, {"job", "算力已耗尽"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			posts, reads := 0, 0
			var requestID string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/app-types":
					io.WriteString(w, appTypesResponse("sqlite"))
				case "/api/v1/instances", "/api/v1/web-projects":
					posts++
					if tc.reason == "job" {
						var input struct {
							ID string `json:"request_id"`
						}
						if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
							t.Error(err)
						}
						requestID = input.ID
						w.WriteHeader(202)
						io.WriteString(w, `{"instance_id":"inst_cli","job_id":17}`)
						return
					}
					w.WriteHeader(403)
					io.WriteString(w, `{"error":{"code":"QUOTA_EXCEEDED","message":"PRIVATE_PEER_MESSAGE"}}`)
				case "/api/v1/jobs/17":
					fmt.Fprintf(w, `{"job_id":17,"instance_id":"inst_cli","job_kind":"instance_create","request_id":%q,"status":"fail","last_error":"QUOTA_EXCEEDED"}`, requestID)
				case "/api/v1/usage":
					reads++
					if reads > 1 || tc.reason == "unavailable" {
						w.WriteHeader(403)
						io.WriteString(w, `{"error":{"code":"QUOTA_EXCEEDED"}}`)
						return
					}
					reason := tc.reason
					if reason == "job" || reason == "web" {
						reason = "compute"
					}
					io.WriteString(w, blockedUsage(reason))
				default:
					t.Error(r.URL)
				}
			}))
			defer server.Close()
			env := newTestEnv(t, server.URL)
			saveTestCredential(t, server.URL, env.credentialsPath, "usr_cli")
			var out, diag bytes.Buffer
			args := []string{"sqlite", "create", "demo", "--json", "--wait"}
			if tc.reason == "web" {
				args = []string{"web", "create", "demo", "--json"}
			}
			code := runCLI(t.Context(), args, nil, &out, &diag)
			if code != 1 || posts != 1 || reads != 1 || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"code":"QUOTA_EXCEEDED"`) || strings.Contains(out.String(), "PRIVATE_PEER_MESSAGE") {
				t.Fatal(code, posts, reads, out.String(), diag.String())
			}
			if tc.reason != "web" && !strings.Contains(diag.String(), usagePage) {
				t.Fatal(diag.String())
			}
			text := out.String()
			if !strings.Contains(text, usagePage) || !strings.Contains(text, tc.want) || tc.reason == "storage" && strings.Contains(text, "算力") {
				t.Fatal(text)
			}
		})
	}
}
