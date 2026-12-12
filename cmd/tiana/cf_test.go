package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCFStatusConnectAndDisconnect(t *testing.T) {
	statusCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/cf/status":
			w.Write([]byte(`{"connected":true,"status":"active","cf_account_id":"cf-acc-1","cf_account_name":"Acme"}`))
		case r.Method == "POST" && r.URL.Path == "/api/v1/cf/oauth/cli/start":
			w.Write([]byte(`{"tx_id":"cfoauth_abc","handoff_url":"https://tiana.test/console/cf/connect?tx=cfoauth_abc","expires_in":600}`))
		case r.Method == "GET" && r.URL.Path == "/api/v1/cf/oauth/cli/status":
			statusCalls++
			if statusCalls == 1 {
				w.Write([]byte(`{"cli_tx_id":"cfoauth_abc","status":"pending"}`))
				return
			}
			w.Write([]byte(`{"cli_tx_id":"cfoauth_abc","status":"bound","cf_account_id":"cf-acc-1","cf_account_name":"Acme"}`))
		case r.Method == "POST" && r.URL.Path == "/api/v1/cf/disconnect":
			w.Write([]byte(`{"connected":false}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_cf")

	var out, diag bytes.Buffer
	if code := runCLI(context.Background(), []string{"cf", "status", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"cf_account_id":"cf-acc-1"`) {
		t.Fatalf("status code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"cf", "connect", "--start", "--no-open", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"tx_id":"cfoauth_abc"`) {
		t.Fatalf("connect --start code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"cf", "connect", "--tx-id", "cfoauth_abc", "--json"}, strings.NewReader(""), &out, &diag); code != 3 || !strings.Contains(out.String(), `"CF_OAUTH_PENDING"`) {
		t.Fatalf("connect --tx-id pending code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"cf", "connect", "--tx-id", "cfoauth_abc", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"status":"bound"`) {
		t.Fatalf("connect --tx-id bound code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	oldInterval := cfConnectPollInterval
	cfConnectPollInterval = time.Millisecond
	t.Cleanup(func() { cfConnectPollInterval = oldInterval })

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"cf", "connect", "--no-open", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"status":"bound"`) || !strings.Contains(diag.String(), "connect?tx=cfoauth_abc") {
		t.Fatalf("connect poll code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"cf", "disconnect", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"connected":false`) {
		t.Fatalf("disconnect code=%d out=%s diag=%s", code, out.String(), diag.String())
	}
}

func TestWebCreateHostingAndCFCommands(t *testing.T) {
	var installPayloads []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v1/web-projects":
			var req map[string]any
			_ = json.Unmarshal(bodyBytes, &req)
			if _, hasHosting := req["hosting_mode"]; hasHosting || req["name"] != "MyCF" {
				t.Errorf("unexpected create body (hosting_mode must not be sent): %s", string(bodyBytes))
			}
			w.Write([]byte(`{"id":"web-cf-1","name":"MyCF","description":"","owner_id":"usr_cf","tenant_id":"tenant","project_revision":1}`))
		case r.Method == "POST" && r.URL.Path == "/api/v1/web-projects/web-cf-1/hosting":
			var req map[string]string
			_ = json.Unmarshal(bodyBytes, &req)
			if req["hosting_mode"] != "cloudflare" {
				t.Errorf("unexpected hosting body: %s", string(bodyBytes))
			}
			w.Write([]byte(`{"web_id":"web-cf-1","hosting_mode":"cloudflare","cloudflare":{"cf_project_name":"tiana-web-cf-1"}}`))
		case r.Method == "POST" && r.URL.Path == "/api/v1/web-projects/web-cf-1/cf/install-entry":
			var req map[string]any
			_ = json.Unmarshal(bodyBytes, &req)
			installPayloads = append(installPayloads, req)
			w.Write([]byte(`{"web_id":"web-cf-1","cloudflare":{"production_url":"https://tiana-web-cf-1.pages.dev","tiana_login_enabled":true}}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_cf")

	var out, diag bytes.Buffer
	if code := runCLI(context.Background(), []string{"web", "create", "MyCF", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"id":"web-cf-1"`) {
		t.Fatalf("web create code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"web", "hosting", "set", "web-cf-1", "--mode", "cloudflare", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"tiana-web-cf-1"`) {
		t.Fatalf("hosting set code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"web", "cf", "install-entry", "web-cf-1", "--proxy-route", "/api=fn-1", "--auth-token-export", "--json"}, strings.NewReader(""), &out, &diag); code != 0 {
		t.Fatalf("install-entry 1 code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"web", "cf", "install-entry", "web-cf-1", "--clear-proxy-routes", "--json"}, strings.NewReader(""), &out, &diag); code != 0 {
		t.Fatalf("install-entry clear code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	if len(installPayloads) != 2 {
		t.Fatalf("expected 2 install payloads, got %d", len(installPayloads))
	}
	if _, hasRoutes := installPayloads[0]["proxy_routes"]; !hasRoutes || installPayloads[0]["auth_token_export"] != true {
		t.Fatalf("unexpected first install payload: %#v", installPayloads[0])
	}
	if routes, ok := installPayloads[1]["proxy_routes"].([]any); !ok || len(routes) != 0 {
		t.Fatalf("expected explicit empty proxy_routes on clear, got %#v", installPayloads[1])
	}
}

func TestWebCreateClearsPendingOnPreconditionRejections(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(412)
			w.Write([]byte(`{"error":{"code":"PRECONDITION_FAILED","message":"Precondition Failed"}}`))
			return
		}
		w.Write([]byte(`{"id":"web-ok-1","name":"SiteApp","description":"","owner_id":"usr_cf","tenant_id":"tenant","project_revision":1}`))
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_cf")

	var out, diag bytes.Buffer
	if code := runCLI(context.Background(), []string{"web", "create", "BadApp", "--json"}, strings.NewReader(""), &out, &diag); code != 1 {
		t.Fatalf("expected exit 1 on 412, got %d out=%s", code, out.String())
	}
	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"web", "create", "SiteApp", "--json"}, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), `"id":"web-ok-1"`) {
		t.Fatalf("subsequent create should succeed after 412 cleared pending store: code=%d out=%s diag=%s", code, out.String(), diag.String())
	}
}

func TestWebHostingSetInlineCloudflareOAuthHandoff(t *testing.T) {
	origPoll := cfConnectPollInterval
	cfConnectPollInterval = 5 * time.Millisecond
	defer func() { cfConnectPollInterval = origPoll }()

	connected := false
	statusPolls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v1/web-projects/web-cf-1/hosting":
			if !connected {
				w.WriteHeader(412)
				w.Write([]byte(`{"error":{"code":"CF_NOT_CONNECTED","message":"Cloudflare not connected"}}`))
				return
			}
			w.Write([]byte(`{"web_id":"web-cf-1","hosting_mode":"cloudflare","cloudflare":{"cf_project_name":"tiana-web-cf-1","production_url":"https://tiana-web-cf-1.pages.dev"}}`))
		case r.Method == "POST" && r.URL.Path == "/api/v1/cf/oauth/cli/start":
			w.Write([]byte(`{"tx_id":"cfoauth_deploy_1","handoff_url":"https://console.tianacloud-staging.net/console/cf/connect?tx=cfoauth_deploy_1","expires_in":600}`))
		case r.Method == "GET" && r.URL.Path == "/api/v1/cf/oauth/cli/status":
			statusPolls++
			if statusPolls >= 2 {
				connected = true
				w.Write([]byte(`{"cli_tx_id":"cfoauth_deploy_1","status":"bound","cf_account_id":"acc_1"}`))
				return
			}
			w.Write([]byte(`{"cli_tx_id":"cfoauth_deploy_1","status":"pending"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_cf")

	// JSON mode returns exit 3 + pending handoff_url cleanly
	var out, diag bytes.Buffer
	if code := runCLI(context.Background(), []string{"web", "hosting", "set", "web-cf-1", "--mode", "cloudflare", "--json"}, strings.NewReader(""), &out, &diag); code != 3 || !strings.Contains(out.String(), `"tx_id":"cfoauth_deploy_1"`) || !strings.Contains(out.String(), `"handoff_url":`) {
		t.Fatalf("expected exit 3 + handoff_url in json mode, got code=%d out=%s diag=%s", code, out.String(), diag.String())
	}

	// Interactive mode polls until bound and automatically completes hosting set (exit 0)
	out.Reset()
	diag.Reset()
	if code := runCLI(context.Background(), []string{"web", "hosting", "set", "web-cf-1", "--mode", "cloudflare", "--no-open"}, strings.NewReader(""), &out, &diag); code != 0 || !connected || !strings.Contains(out.String(), "handoff") && !strings.Contains(out.String(), "https://console.tianacloud-staging.net/console/cf/connect?tx=cfoauth_deploy_1") {
		t.Fatalf("expected interactive deploy to guide OAuth and complete, got code=%d connected=%v out=%s diag=%s", code, connected, out.String(), diag.String())
	}
}

func TestSelfHostedCommands(t *testing.T) {
	const web = "web-test"
	requests := []struct {
		args                      []string
		path, body, reply, output string
	}{
		{[]string{"set", web, "--mode", "self_hosted"}, "hosting", `{"hosting_mode":"self_hosted"}`, `{"web_id":"web-test","hosting_mode":"self_hosted","self_hosted":{"preview_url":"https://preview-web-test.example.test","proxy_eip":"192.0.2.3"}}`, "192.0.2.3"},
		{[]string{"set", web, "--mode", "self_hosted", "--domain", "app.example.test"}, "hosting", `{"hosting_mode":"self_hosted","custom_domain":"app.example.test"}`, `{"web_id":"web-test","self_hosted":{"production_url":"https://app.example.test"}}`, "https://app.example.test"},
		{[]string{"entry", web, "--domain", "new.example.test"}, "hosting/entry", `{"custom_domain":"new.example.test"}`, `{"web_id":"web-test","cloudflare":{"production_url":"https://new.example.test"}}`, "https://new.example.test"},
		{[]string{"entry", web, "--clear-domain", "--auth-token-export=false", "--clear-proxy-routes"}, "hosting/entry", `{"clear_custom_domain":true,"auth_token_export":false,"proxy_routes":[]}`, `{"web_id":"web-test"}`, web},
		{[]string{"entry", web, "--proxy-route", "/api=fn-a", "--proxy-route", "/ws=fn-b"}, "hosting/entry", `{"proxy_routes":[{"prefix":"/api","function_instance_id":"fn-a"},{"prefix":"/ws","function_instance_id":"fn-b"}]}`, `{"web_id":"web-test"}`, web},
		{[]string{"status", web}, "hosting/status", "", "{\"hosting_mode\":\"self_hosted\",\"dns_matched\":true,\"tls_ready\":false}", `"tls_ready":false`},
	}
	index := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if index >= len(requests) {
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
			return
		}
		test := requests[index]
		index++
		if r.URL.Path != "/api/v1/web-projects/"+web+"/"+test.path {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if test.body == "" {
			if r.Method != "GET" {
				t.Error(r.Method)
			}
		} else {
			if r.Method != "POST" {
				t.Error(r.Method)
			}
			var got, want map[string]any
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			if err := json.Unmarshal([]byte(test.body), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("body %v, want %v", got, want)
			}
		}
		io.WriteString(w, test.reply)
	}))
	defer server.Close()
	env := newTestEnv(t, server.URL)
	saveTestCredential(t, server.URL, env.credentialsPath, "usr_test")
	for _, test := range requests {
		var out, diag bytes.Buffer
		args := append([]string{"web", "hosting"}, test.args...)
		args = append(args, "--json")
		if code := runCLI(context.Background(), args, strings.NewReader(""), &out, &diag); code != 0 || !strings.Contains(out.String(), test.output) {
			t.Fatalf("%v: %d %s %s", args, code, out.String(), diag.String())
		}
	}
	if index != len(requests) {
		t.Fatalf("got %d requests", index)
	}
}
