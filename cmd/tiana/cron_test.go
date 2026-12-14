package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCronCommands(t *testing.T) {
	for _, tc := range []struct{ args, method, path, check string }{
		{"list --status enabled --page 2 --page-size 3 --search demo --function fn-demo", "GET", "", "enabled=true&function_id=fn-demo&page=2&page_size=3&search=demo&unbound=false"},
		{"create --name demo --schedule @plan --function fn-demo", "POST", "", "\"http_path\":\"/scheduled\""},
		{"get demo", "GET", "/cron-one", ""},
		{"update demo --description note", "PATCH", "/cron-one", `{"description":"note"}`},
		{"bind cron-one --function fn-demo", "PATCH", "/cron-one", `{"function_id":"fn-demo"}`},
		{"unbind demo", "PATCH", "/cron-one", `{"function_id":""}`},
		{"enable demo", "POST", "/cron-one/enabled", `{"enabled":true}`},
		{"disable demo", "POST", "/cron-one/enabled", `{"enabled":false}`},
		{"trigger demo", "POST", "/cron-one/trigger", ""},
		{"executions demo --since 2h --end 2026-12-12T12:00:00Z --status failed", "GET", "/cron-one/executions", "start=2026-12-12T10%3A00%3A00Z&status=failed"},
		{"delete demo --yes", "DELETE", "/cron-one", ""},
	} {
		t.Run(tc.args, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/instances/fn-demo" {
					fmt.Fprint(w, `{"id":"fn-demo","engine":"function"}`)
					return
				}
				if tc.path != "" && r.Method == "GET" && r.URL.Path == cronTasks {
					fmt.Fprint(w, `{"items":[{"task_id":"cron-one","name":"demo"}],"total":1}`)
					return
				}
				calls++
				var data json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&data)
				if r.Method != tc.method || r.URL.Path != cronTasks+tc.path || !strings.Contains(r.URL.RawQuery+string(data), tc.check) {
					t.Errorf("unexpected request %s %s %s", r.Method, r.URL, data)
				}
				fmt.Fprint(w, `{"task_id":"cron-one"}`)
			}))
			defer server.Close()
			env := newTestEnv(t, server.URL)
			saveTestCredential(t, server.URL, env.credentialsPath, "usr_cron")
			var out, diag bytes.Buffer
			args := strings.Fields("cron " + tc.args + " --json")
			for i, v := range args {
				if v == "@plan" {
					args[i] = "* * * * *"
				}
			}
			code := runCLI(context.Background(), args, strings.NewReader(""), &out, &diag)
			if code != 0 || calls != 1 || !strings.Contains(out.String(), "cron-one") {
				t.Fatalf("code=%d calls=%d %s %s", code, calls, out.String(), diag.String())
			}
		})
	}
}
