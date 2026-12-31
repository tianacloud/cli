package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runFunction(args ...string) (int, string, string) {
	var out, diagnostics bytes.Buffer
	code := runCLI(context.Background(), append([]string{"function"}, args...), strings.NewReader(""), &out, &diagnostics)
	return code, out.String(), diagnostics.String()
}

func TestFunctionHelpAndArguments(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"create", "--help"}, {"source", "save", "--help"}, {"parameters", "set", "--help"}, {"cors", "get", "--help"}, {"publish", "--help"}} {
		if code, _, diag := runFunction(args...); code != 0 {
			t.Fatalf("%v code=%d %s", args, code, diag)
		}
	}
	for _, args := range [][]string{{"create"}, {"create", "a", "b"}, {"source", "read", "fn-test"}, {"source", "save", "fn-test"}, {"publish"}, {"list", "extra"}, {"list", "--page", "0"}} {
		if code, _, diag := runFunction(args...); code != 2 {
			t.Fatalf("%v code=%d %s", args, code, diag)
		}
	}
}

func TestFunctionListReadsRequestedPage(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/instances" || r.URL.Query().Get("engine") != "function" || r.URL.Query().Get("page") != "2" {
			t.Errorf("unexpected request %s", r.URL)
		}
		ioBody := `{"items":[{"id":"fn-demo","engine":"function","display_name":"backend"}],"page":2,"page_size":20,"total":45,"total_pages":3}`
		w.Write([]byte(ioBody))
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_function")
	code, out, diag := runFunction("list", "--page", "2", "--json")
	if code != 0 || calls != 1 || !strings.Contains(out, `"page":2`) {
		t.Fatalf("code=%d calls=%d out=%s diag=%s", code, calls, out, diag)
	}
}

func TestFunctionLogsReadsTextResponse(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/instances/fn-demo":
					w.Write([]byte(`{"id":"fn-demo","engine":"function"}`))
				case "/api/v1/functions/fn-demo/builds/42/logs":
					if r.Header.Get("Authorization") == "" || r.Header.Get("X-Request-ID") == "" {
						t.Error("missing account credential or request identity")
					}
					w.Header().Set("Content-Type", "text/plain; charset=utf-8")
					w.Header().Set("X-Tiana-Dropped-Log-Bytes", "23")
					w.WriteHeader(status)
					w.Write([]byte("编译完成\nartifact uploaded\n"))
				default:
					t.Errorf("unexpected request %s", r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			caFile := filepath.Join(t.TempDir(), "ca.pem")
			if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("TIANA_CA_FILE", caFile)
			env := newTestEnv(t, server.URL)
			saveTestCredential(t, server.URL, env.credentialsPath, "usr_function")
			code, out, diag := runFunction("logs", "fn-demo", "--build", "42", "--json")
			if status != http.StatusOK {
				if code == 0 {
					t.Fatalf("failed log returned success: %s", out)
				}
				return
			}
			var result struct {
				Data struct {
					Text         string `json:"text"`
					DroppedBytes string `json:"dropped_bytes"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(out), &result); code != 0 || err != nil || result.Data.Text != "编译完成\nartifact uploaded\n" || result.Data.DroppedBytes != "23" {
				t.Fatalf("code=%d out=%s diag=%s", code, out, diag)
			}
		})
	}
}

func TestFunctionParametersReplacement(t *testing.T) {
	file := filepath.Join(t.TempDir(), "parameters.json")
	if err := os.WriteFile(file, []byte(`{"MESSAGE":{"kind":"plain","value":"hello"},"SQLITE_ENDPOINT":{"kind":"plain","value":"db.example.test"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /api/v1/instances/fn-demo":
			w.Write([]byte(`{"id":"fn-demo","engine":"function"}`))
		case "PUT /api/v1/functions/fn-demo/parameters":
			puts++
			var body struct {
				Parameters map[string]struct {
					Kind  string `json:"kind"`
					Value string `json:"value"`
				} `json:"parameters"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Parameters["MESSAGE"].Value != "hello" {
				t.Errorf("wrong replacement: %+v %v", body, err)
			}
			w.Write([]byte(`{"parameters":{"MESSAGE":{"kind":"plain","value":"hello"}},"application":"applied"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_function")
	code, out, diag := runFunction("parameters", "set", "fn-demo", "--file", file, "--json")
	if code != 0 || puts != 1 || !strings.Contains(out, `"application":"applied"`) {
		t.Fatalf("code=%d puts=%d out=%s diag=%s", code, puts, out, diag)
	}
}

func TestFunctionPublishAndRecoveryIdentity(t *testing.T) {
	for _, state := range []string{"published", "failed", "queued", "same-commit"} {
		t.Run(state, func(t *testing.T) {
			posts := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/instances/fn-demo":
					w.Write([]byte(`{"id":"fn-demo","engine":"function"}`))
				case "GET /api/v1/functions/fn-demo/release":
					w.Write([]byte(`{"published":{"build_commit":"commit-main"}}`))
				case "POST /api/v1/functions/fn-demo/builds":
					posts++
					var body map[string]string
					json.NewDecoder(r.Body).Decode(&body)
					if body["request_id"] != "req-original" || body["source_commit"] != "commit-main" {
						t.Errorf("lost identity: %v", body)
					}
					w.WriteHeader(202)
					json.NewEncoder(w).Encode(map[string]string{"id": "42", "sequence": "7", "status": state, "error_code": "BUILD_FAILED", "error_stage": "go_build", "error_message": "./main.go:7:4: undefined: missing"})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			env := newTestEnv(t, server.URL)
			saveTestCredential(t, server.URL, env.credentialsPath, "usr_function")
			args := []string{"publish", "fn-demo", "--commit", "commit-main", "--json"}
			if state != "same-commit" {
				args = append(args, "--request-id", "req-original")
			}
			if state != "queued" {
				args = append(args, "--wait")
			}
			code, out, diag := runFunction(args...)
			if (code != 0) != (state == "failed") || posts != map[bool]int{true: 0, false: 1}[state == "same-commit"] {
				t.Fatalf("code=%d posts=%d out=%s diag=%s", code, posts, out, diag)
			}
			if state == "failed" {
				var got struct {
					Status string
					Error  struct{ Code, Message string }
					Data   struct {
						Build struct {
							Message string `json:"error_message"`
						}
					}
				}
				if err := json.Unmarshal([]byte(out), &got); err != nil || got.Status != "failed" || got.Error.Code != "BUILD_FAILED" || got.Error.Message != "./main.go:7:4: undefined: missing" || got.Data.Build.Message != got.Error.Message {
					t.Fatal(out)
				}
			}
			if state == "queued" && !strings.Contains(out, `"status":"accepted"`) {
				t.Fatal(out)
			}
			if state == "same-commit" && !strings.Contains(out, `"already_published":true`) {
				t.Fatal(out)
			}
		})
	}
}

func TestFunctionPublishRejectedOrUnconfirmed(t *testing.T) {
	for _, status := range []int{400, 403, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/instances/fn-demo":
					w.Write([]byte(`{"id":"fn-demo","engine":"function"}`))
				case "GET /api/v1/usage":
					io.WriteString(w, blockedUsage("compute"))
				case "POST /api/v1/functions/fn-demo/builds":
					w.WriteHeader(status)
					if status == 403 {
						io.WriteString(w, `{"error":{"code":"TENANT_QUOTA_EXCEEDED"}}`)
						return
					}
					if status == 400 {
						w.Write([]byte(`{"error":{"code":"INVALID_SOURCE_COMMIT","message":"invalid commit","retryable":false}}`))
					} else {
						w.Write([]byte(`{"error":{"code":"FUNCTION_UNAVAILABLE","retryable":true}}`))
					}
				default:
					t.Error(r.URL)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			env := newTestEnv(t, server.URL)
			saveTestCredential(t, server.URL, env.credentialsPath, "usr_function")
			args := []string{"publish", "fn-demo", "--commit", "ede4d5f", "--request-id", "req-original", "--wait"}
			code, out, diag := runFunction(append(args, "--json")...)
			if code == 0 || !strings.Contains(out, "req-original") {
				t.Fatal(code, out, diag)
			}
			if status == 400 {
				if !strings.Contains(out, `"status":"failed"`) || !strings.Contains(out, `"code":"INVALID_SOURCE_COMMIT"`) || !strings.Contains(out, "omit --commit") {
					t.Fatal(out)
				}
				code, _, diag = runFunction(args...)
				if code == 0 || !strings.Contains(diag, "40-character") || !strings.Contains(diag, "omit --commit") {
					t.Fatal(code, diag)
				}
			} else if status == 403 {
				if !strings.Contains(out, "TENANT_QUOTA_EXCEEDED") || !strings.Contains(out, "算力已耗尽") || !strings.Contains(out, usagePage) {
					t.Fatal(out)
				}
			} else if !strings.Contains(out, "FUNCTION_OUTCOME_PENDING") {
				t.Fatal(out)
			}
		})
	}
}
