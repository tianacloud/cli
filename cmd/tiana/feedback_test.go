package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cliFeedbackMock struct {
	official    bool
	dropMessage bool
	lastChatReq map[string]string
	lastMsgReq  map[string]string
	calls       int
}

func startCLIFeedbackEnv(t *testing.T, state *cliFeedbackMock) string {
	t.Helper()
	const (
		webID          = "wsbq3e8op6v1"
		fnID           = "fn-clifeedback"
		secretSiteSess = "CLI_SITE_SESS"
		secretSiteCSRF = "CLI_SITE_CSRF"
		secretFnToken  = "CLI_FN_TOKEN"
	)

	var fnServer, siteServer, mgrServer *httptest.Server

	fnServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.calls++
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/me/profile":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "usr_cli", "official": state.official})
		case r.Method == http.MethodPost && r.URL.Path == "/api/chats":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			state.lastChatReq = body
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "chat-cli-1", "title": body["title"]})
		case r.Method == http.MethodPost && r.URL.Path == "/api/messages":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			state.lastMsgReq = body
			if state.dropMessage {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			chatID := body["chat_id"]
			if chatID == "" {
				chatID = "chat-auto-cli"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "msg-cli-1",
				"chat_id":    chatID,
				"seq":        1,
				"request_id": body["request_id"],
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fnServer.Close)

	siteServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.calls++
		prefix := "/web/" + webID + "/_tiana/"
		switch strings.TrimPrefix(r.URL.Path, prefix) {
		case "device-login":
			http.SetCookie(w, &http.Cookie{Name: "__Host-tiana_site_session", Value: secretSiteSess, Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: "__Host-tiana_site_csrf", Value: secretSiteCSRF, Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]string{"url": siteServer.URL + "/web/" + webID + "/"})
		case "session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "SESSION_ACTIVE",
				"user": map[string]any{
					"user_id":      "usr_cli",
					"username":     "cliuser",
					"display_name": "CLI User",
				},
			})
		case "function-connection":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"origin": fnServer.URL,
				"token":  secretFnToken,
			})
		case "logout":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "SIGNED_OUT"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(siteServer.Close)

	mgrServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.calls++
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/site/transactions" {
			handoff := siteServer.URL + "/web/" + webID + "/_tiana/device-login#transaction=tx-cli&code=code-cli&client_secret=sec-cli"
			_ = json.NewEncoder(w).Encode(map[string]string{"redirect_url": handoff})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(mgrServer.Close)

	var pemBuf bytes.Buffer
	for _, srv := range []*httptest.Server{mgrServer, siteServer, fnServer} {
		_ = pem.Encode(&pemBuf, &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	}
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pemBuf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TIANA_CA_FILE", caPath)
	t.Setenv("TIANA_FEEDBACK_WEB_ID", webID)
	t.Setenv("TIANA_FEEDBACK_FUNCTION_ID", fnID)

	env := newTestEnv(t, mgrServer.URL)
	saveTestCredential(t, mgrServer.URL, env.credentialsPath, "usr_cli")
	return mgrServer.URL
}

func TestFeedbackCommandSuccessAndModes(t *testing.T) {
	t.Run("json with message and title", func(t *testing.T) {
		state := &cliFeedbackMock{}
		origin := startCLIFeedbackEnv(t, state)
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send", "--title", "Build issue", "--message", "Cannot build function", "--json"}, strings.NewReader(""), &out, &diag)
		if code != 0 || diag.Len() != 0 {
			t.Fatalf("code=%d out=%s diag=%s", code, out.String(), diag.String())
		}
		var env struct {
			Status string `json:"status"`
			Data   struct {
				ChatID         string `json:"chat_id"`
				MessageID      string `json:"message_id"`
				RequestID      string `json:"request_id"`
				ChatURL        string `json:"chat_url"`
				MiniProgramURL string `json:"mini_program_url"`
				Title          string `json:"title"`
			} `json:"data"`
		}
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("invalid json %s: %v", out.String(), err)
		}
		if env.Status != "succeeded" || env.Data.ChatID != "chat-cli-1" || env.Data.MessageID != "msg-cli-1" || env.Data.RequestID == "" || env.Data.Title != "Build issue" {
			t.Fatalf("unexpected json envelope: %+v", env)
		}
		if !strings.HasSuffix(env.Data.ChatURL, "/web/wsbq3e8op6v1/#chat/chat-cli-1") {
			t.Fatalf("unexpected chat_url: %s", env.Data.ChatURL)
		}
		if env.Data.MiniProgramURL != origin+"/mini-program/apps/wsbq3e8op6v1" {
			t.Fatalf("unexpected mini_program_url: %s", env.Data.MiniProgramURL)
		}
	})

	t.Run("human output includes both links", func(t *testing.T) {
		state := &cliFeedbackMock{}
		origin := startCLIFeedbackEnv(t, state)
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send", "-m", "Need help"}, strings.NewReader(""), &out, &diag)
		if code != 0 || diag.Len() != 0 {
			t.Fatalf("code=%d out=%s diag=%s", code, out.String(), diag.String())
		}
		text := out.String()
		if !strings.Contains(text, "URL: ") || !strings.Contains(text, "/web/wsbq3e8op6v1/#chat/chat-auto-cli") || !strings.Contains(text, "Mini Program URL: "+origin+"/mini-program/apps/wsbq3e8op6v1") {
			t.Fatalf("unexpected human output:\n%s", text)
		}
	})

	t.Run("message-file and chat append", func(t *testing.T) {
		state := &cliFeedbackMock{}
		startCLIFeedbackEnv(t, state)
		msgFile := filepath.Join(t.TempDir(), "msg.txt")
		if err := os.WriteFile(msgFile, []byte("Line 1\nLine 2\n"), 0600); err != nil {
			t.Fatal(err)
		}
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send", "--message-file", msgFile, "--chat", "chat-existing-7", "--json"}, strings.NewReader(""), &out, &diag)
		if code != 0 {
			t.Fatalf("code=%d out=%s diag=%s", code, out.String(), diag.String())
		}
		if state.lastMsgReq["chat_id"] != "chat-existing-7" || state.lastMsgReq["text"] != "Line 1\nLine 2" {
			t.Fatalf("unexpected message payload: %+v", state.lastMsgReq)
		}
	})

	t.Run("stdin input", func(t *testing.T) {
		state := &cliFeedbackMock{}
		startCLIFeedbackEnv(t, state)
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send", "--json"}, strings.NewReader("Piped feedback content"), &out, &diag)
		if code != 0 {
			t.Fatalf("code=%d out=%s diag=%s", code, out.String(), diag.String())
		}
		if state.lastMsgReq["text"] != "Piped feedback content" {
			t.Fatalf("unexpected stdin payload: %+v", state.lastMsgReq)
		}
	})
}

func TestFeedbackCommandValidationAndErrors(t *testing.T) {
	t.Run("invalid flags fail before network", func(t *testing.T) {
		state := &cliFeedbackMock{}
		startCLIFeedbackEnv(t, state)
		cases := [][]string{
			{"feedback", "send", "extra-arg", "-m", "hi"},
			{"feedback", "send", "-m", "hi", "-f", "/tmp/x"},
			{"feedback", "send", "-m", "hi", "--title", "t", "--chat", "c"},
			{"feedback", "send", "--json"},
		}
		for _, args := range cases {
			var out, diag bytes.Buffer
			code := runCLI(context.Background(), args, strings.NewReader(""), &out, &diag)
			if code != 2 {
				t.Fatalf("args=%v expected exit 2, got %d (out=%s diag=%s)", args, code, out.String(), diag.String())
			}
		}
		if state.calls != 0 {
			t.Fatalf("expected zero network calls on invalid input, got %d", state.calls)
		}
	})

	t.Run("interactive terminal without message fails cleanly", func(t *testing.T) {
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send"}, nil, &out, &diag)
		if code != 2 {
			t.Fatalf("expected exit 2, got %d", code)
		}
	})

	t.Run("official space failure JSON", func(t *testing.T) {
		state := &cliFeedbackMock{official: true}
		startCLIFeedbackEnv(t, state)
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send", "-m", "hi", "--json"}, strings.NewReader(""), &out, &diag)
		if code != 1 || !strings.Contains(out.String(), `"OFFICIAL_SPACE_NOT_SUPPORTED"`) {
			t.Fatalf("code=%d out=%s diag=%s", code, out.String(), diag.String())
		}
	})

	t.Run("unknown outcome preserves request_id, chat_id, and both links", func(t *testing.T) {
		state := &cliFeedbackMock{dropMessage: true}
		origin := startCLIFeedbackEnv(t, state)
		var out, diag bytes.Buffer
		code := runCLI(context.Background(), []string{"feedback", "send", "--title", "Lost", "-m", "hi", "--request-id", "req-cli-42", "--json"}, strings.NewReader(""), &out, &diag)
		if code != 4 {
			t.Fatalf("expected exit 4, got %d (out=%s diag=%s)", code, out.String(), diag.String())
		}
		var env struct {
			Status string `json:"status"`
			Data   struct {
				ChatID         string `json:"chat_id"`
				RequestID      string `json:"request_id"`
				ChatURL        string `json:"chat_url"`
				MiniProgramURL string `json:"mini_program_url"`
			} `json:"data"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(out.Bytes(), &env); err != nil {
			t.Fatalf("invalid json %s: %v", out.String(), err)
		}
		if env.Status != "unknown" || env.Error.Code != "FEEDBACK_OUTCOME_UNKNOWN" || env.Data.RequestID != "req-cli-42" || env.Data.ChatID != "chat-cli-1" || !strings.Contains(env.Data.ChatURL, "#chat/chat-cli-1") || env.Data.MiniProgramURL != origin+"/mini-program/apps/wsbq3e8op6v1" {
			t.Fatalf("unexpected unknown json: %+v", env)
		}
	})
}
