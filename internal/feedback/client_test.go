package feedback

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tianacloud/cli/internal/authclient"
	"github.com/tianacloud/cli/internal/clientconfig"
	"github.com/tianacloud/cli/internal/testutil/account"
)

type mockAssistant struct {
	mu           sync.Mutex
	official     bool
	dropMessage  bool
	failExchange bool
	calls        []string
	lastChatReq  map[string]string
	lastMsgReq   map[string]string
	logoutCalled bool
}

func (m *mockAssistant) record(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, name)
}

func newMockServers(t *testing.T, state *mockAssistant) (mgrOrigin string, target Target, ctx context.Context) {
	t.Helper()
	const (
		webID          = "wsbq3e8op6v1"
		fnID           = "fn-mockassistant"
		secretAccess   = "SECRET_ACCESS_TOKEN"
		secretSiteSess = "SECRET_SITE_SESSION"
		secretSiteCSRF = "SECRET_SITE_CSRF"
		secretFnToken  = "SECRET_FN_TOKEN"
		secretClient   = "SECRET_CLIENT_SECRET"
	)

	var fnServer *httptest.Server
	var siteServer *httptest.Server

	fnServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretFnToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/me/profile":
			state.record("profile")
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["nickname"] != "Alice" || body["expected_user_id"] != "usr_123" {
				t.Errorf("unexpected profile payload: %+v", body)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "usr_123", "official": state.official})
		case r.Method == http.MethodPost && r.URL.Path == "/api/chats":
			state.record("create_chat")
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			state.mu.Lock()
			state.lastChatReq = body
			state.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "chat-named-1", "title": body["title"]})
		case r.Method == http.MethodPost && r.URL.Path == "/api/messages":
			state.record("send_message")
			dec := json.NewDecoder(r.Body)
			dec.DisallowUnknownFields()
			var body struct {
				ChatID    string `json:"chat_id"`
				RequestID string `json:"request_id"`
				Text      string `json:"text"`
			}
			if err := dec.Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			state.mu.Lock()
			state.lastMsgReq = map[string]string{
				"chat_id":    body.ChatID,
				"request_id": body.RequestID,
				"text":       body.Text,
			}
			drop := state.dropMessage
			state.mu.Unlock()
			if drop {
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
						return
					}
				}
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			chatID := body.ChatID
			if chatID == "" {
				chatID = "chat-auto-1"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         "msg-1",
				"chat_id":    chatID,
				"seq":        1,
				"request_id": body.RequestID,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(fnServer.Close)

	siteServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		prefix := "/web/" + webID + "/_tiana/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		suffix := strings.TrimPrefix(r.URL.Path, prefix)
		switch {
		case r.Method == http.MethodPost && suffix == "device-login":
			state.record("device_login")
			if r.Header.Get("Origin") != siteServer.URL || r.Header.Get("X-Tiana-Device-Login") != "1" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			if state.failExchange {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, secretSiteSess)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: siteSessionCookieName, Value: secretSiteSess, Path: "/"})
			http.SetCookie(w, &http.Cookie{Name: siteCSRFCookieName, Value: secretSiteCSRF, Path: "/"})
			_ = json.NewEncoder(w).Encode(map[string]string{"url": siteServer.URL + "/web/" + webID + "/"})
		case r.Method == http.MethodGet && suffix == "session":
			state.record("session")
			c, err := r.Cookie(siteSessionCookieName)
			if err != nil || c.Value != secretSiteSess {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "SESSION_ACTIVE",
				"user": map[string]any{
					"user_id":      "usr_123",
					"username":     "alice",
					"display_name": "Alice",
					"avatar_url":   "https://example.test/avatar.png",
				},
			})
		case r.Method == http.MethodPost && suffix == "function-connection":
			state.record("function_connection")
			c, err := r.Cookie(siteSessionCookieName)
			if err != nil || c.Value != secretSiteSess || r.Header.Get("X-CSRF-Token") != secretSiteCSRF || r.Header.Get("Origin") != siteServer.URL {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["instance_id"] != fnID {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{
				"origin": fnServer.URL,
				"token":  secretFnToken,
			})
		case r.Method == http.MethodPost && suffix == "logout":
			state.record("logout")
			c, err := r.Cookie(siteSessionCookieName)
			if err == nil && c.Value == secretSiteSess && r.Header.Get("X-CSRF-Token") == secretSiteCSRF && r.Header.Get("Origin") == siteServer.URL {
				state.mu.Lock()
				state.logoutCalled = true
				state.mu.Unlock()
				_ = json.NewEncoder(w).Encode(map[string]string{"status": "SIGNED_OUT"})
				return
			}
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(siteServer.Close)

	mgrServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secretAccess {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/auth/site/transactions" {
			state.record("site_tx")
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["web_id"] != webID {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			handoff := siteServer.URL + "/web/" + webID + "/_tiana/device-login#transaction=tx-1&code=code-1&client_secret=" + secretClient
			_ = json.NewEncoder(w).Encode(map[string]string{"redirect_url": handoff})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(mgrServer.Close)

	roots := x509.NewCertPool()
	roots.AddCert(mgrServer.Certificate())
	roots.AddCert(siteServer.Certificate())
	roots.AddCert(fnServer.Certificate())

	ctx = clientconfig.WithTrust(context.Background(), &clientconfig.Trust{Roots: roots})
	credPath := account.CredentialPath(t)
	if err := authclient.NewFileStore(credPath, mgrServer.URL).Save(authclient.Credential{
		AccessToken:  secretAccess,
		RefreshToken: "SECRET_REFRESH",
		TokenType:    "Bearer",
		ExpiresAt:    time.Now().Add(time.Hour),
		User:         authclient.User{ID: "usr_123", TenantID: "ten-regular"},
	}); err != nil {
		t.Fatal(err)
	}
	return mgrServer.URL, Target{WebID: webID, FunctionID: fnID}, ctx
}

func newTestAuthClient(t *testing.T, ctx context.Context, origin, tenantID string) *authclient.Client {
	t.Helper()
	store := authclient.NewFileStore(account.CredentialPath(t), origin)
	if err := store.Save(authclient.Credential{
		AccessToken:  "SECRET_ACCESS_TOKEN",
		RefreshToken: "R",
		TokenType:    "Bearer",
		ExpiresAt:    time.Now().Add(time.Hour),
		User:         authclient.User{ID: "usr_123", TenantID: tenantID},
	}); err != nil {
		t.Fatal(err)
	}
	client, err := authclient.NewWithConfig(authclient.Config{
		Origin:         origin,
		Store:          store,
		NonInteractive: true,
		RootCAs:        clientconfig.FromContext(ctx).Roots,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestSendFeedbackPaths(t *testing.T) {
	t.Run("new chat with title", func(t *testing.T) {
		state := &mockAssistant{}
		origin, target, ctx := newMockServers(t, state)
		client := newTestAuthClient(t, ctx, origin, "ten-regular")
		res, err := Send(ctx, client, target, SendInput{Title: "Deploy failed", Message: "See error log", RequestID: "req-1"})
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if res.ChatID != "chat-named-1" || res.MessageID != "msg-1" || res.Seq != 1 || res.RequestID != "req-1" {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !strings.HasSuffix(res.ChatURL, "/web/wsbq3e8op6v1/#chat/chat-named-1") {
			t.Fatalf("unexpected chat URL: %s", res.ChatURL)
		}
		if res.MiniProgramURL != origin+"/mini-program/apps/wsbq3e8op6v1" {
			t.Fatalf("unexpected mini program URL: %s", res.MiniProgramURL)
		}
		if !state.logoutCalled || state.lastChatReq["title"] != "Deploy failed" || state.lastMsgReq["chat_id"] != "chat-named-1" {
			t.Fatalf("unexpected server state: %+v", state)
		}
	})

	t.Run("new chat without title", func(t *testing.T) {
		state := &mockAssistant{}
		origin, target, ctx := newMockServers(t, state)
		client := newTestAuthClient(t, ctx, origin, "ten-regular")
		res, err := Send(ctx, client, target, SendInput{Message: "Quick question"})
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if res.ChatID != "chat-auto-1" || state.lastMsgReq["chat_id"] != "" {
			t.Fatalf("unexpected result %+v / msgReq %+v", res, state.lastMsgReq)
		}
		for _, call := range state.calls {
			if call == "create_chat" {
				t.Fatal("create_chat should not be called without title")
			}
		}
	})

	t.Run("append to existing chat", func(t *testing.T) {
		state := &mockAssistant{}
		origin, target, ctx := newMockServers(t, state)
		client := newTestAuthClient(t, ctx, origin, "ten-regular")
		res, err := Send(ctx, client, target, SendInput{ChatID: "chat-existing-9", Message: "Follow up"})
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if res.ChatID != "chat-existing-9" || state.lastMsgReq["chat_id"] != "chat-existing-9" {
			t.Fatalf("unexpected result: %+v", res)
		}
	})

	t.Run("official space rejected", func(t *testing.T) {
		state := &mockAssistant{official: true}
		origin, target, ctx := newMockServers(t, state)
		client := newTestAuthClient(t, ctx, origin, "ten-official")
		_, err := Send(ctx, client, target, SendInput{Title: "Test", Message: "Hello"})
		var oe *OutcomeError
		if !errors.As(err, &oe) || oe.Code != "OFFICIAL_SPACE_NOT_SUPPORTED" {
			t.Fatalf("expected OFFICIAL_SPACE_NOT_SUPPORTED, got %v", err)
		}
		for _, call := range state.calls {
			if call == "create_chat" || call == "send_message" {
				t.Fatalf("unexpected call %s after official rejection", call)
			}
		}
		if !state.logoutCalled {
			t.Fatal("expected site session logout on error")
		}
	})

	t.Run("uncertain message send preserves request_id and created chat_id", func(t *testing.T) {
		state := &mockAssistant{dropMessage: true}
		origin, target, ctx := newMockServers(t, state)
		client := newTestAuthClient(t, ctx, origin, "ten-regular")
		_, err := Send(ctx, client, target, SendInput{Title: "Lost reply", Message: "Hello", RequestID: "req-retry-1"})
		var oe *OutcomeError
		if !errors.As(err, &oe) || !oe.Unknown || oe.Code != "FEEDBACK_OUTCOME_UNKNOWN" || oe.Result == nil {
			t.Fatalf("expected unknown outcome error, got %v", err)
		}
		if oe.Result.RequestID != "req-retry-1" || oe.Result.ChatID != "chat-named-1" || !strings.Contains(oe.Result.ChatURL, "#chat/chat-named-1") || oe.Result.MiniProgramURL != origin+"/mini-program/apps/wsbq3e8op6v1" {
			t.Fatalf("unexpected preserved result: %+v", oe.Result)
		}
	})

	t.Run("secrets are not leaked in errors", func(t *testing.T) {
		state := &mockAssistant{failExchange: true}
		origin, target, ctx := newMockServers(t, state)
		client := newTestAuthClient(t, ctx, origin, "ten-regular")
		_, err := Send(ctx, client, target, SendInput{Message: "Hello"})
		if err == nil || strings.Contains(err.Error(), "SECRET_") {
			t.Fatalf("unexpected error or secret leak: %v", err)
		}
	})
}

func TestResolveTargetAndValidation(t *testing.T) {
	t.Setenv("TIANA_FEEDBACK_WEB_ID", "")
	t.Setenv("TIANA_FEEDBACK_FUNCTION_ID", "")
	if err := os.Unsetenv("TIANA_FEEDBACK_WEB_ID"); err != nil {
		t.Fatal(err)
	}
	if err := os.Unsetenv("TIANA_FEEDBACK_FUNCTION_ID"); err != nil {
		t.Fatal(err)
	}
	if target, err := ResolveTarget(clientconfig.DefaultManagementOrigin); err != nil || target.WebID != clientconfig.DefaultFeedbackWebID || target.FunctionID != clientconfig.DefaultFeedbackFunctionID {
		t.Fatalf("default ResolveTarget=%+v err=%v", target, err)
	}
	if _, err := ResolveTarget(clientconfig.StagingManagementOrigin); err == nil {
		t.Fatal("expected staging without overrides to fail")
	}
	t.Setenv("TIANA_FEEDBACK_WEB_ID", "")
	if _, err := ResolveTarget(clientconfig.DefaultManagementOrigin); err == nil {
		t.Fatal("expected explicit empty override to fail")
	}
	t.Setenv("TIANA_FEEDBACK_WEB_ID", "web-custom")
	t.Setenv("TIANA_FEEDBACK_FUNCTION_ID", "fn-custom")
	if target, err := ResolveTarget(clientconfig.StagingManagementOrigin); err != nil || target.WebID != "web-custom" || target.FunctionID != "fn-custom" {
		t.Fatalf("override ResolveTarget=%+v err=%v", target, err)
	}
	t.Setenv("TIANA_FEEDBACK_FUNCTION_ID", "")
	if _, err := ResolveTarget(clientconfig.DefaultManagementOrigin); err == nil {
		t.Fatal("expected partial override to fail")
	}

	cases := []struct {
		name string
		in   SendInput
	}{
		{"empty", SendInput{Message: "   "}},
		{"invalid utf8 message", SendInput{Message: string([]byte{0xff, 0xfe})}},
		{"long message", SendInput{Message: strings.Repeat("a", 5001)}},
		{"long title", SendInput{Title: strings.Repeat("t", 51), Message: "hi"}},
		{"control title", SendInput{Title: "bad\ntitle", Message: "hi"}},
		{"title and chat", SendInput{Title: "ok", ChatID: "chat-1", Message: "hi"}},
		{"invalid chat", SendInput{ChatID: "../bad", Message: "hi"}},
		{"invalid request id", SendInput{Message: "hi", RequestID: "bad id"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ValidateInput(tc.in); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
	if got, err := ValidateInput(SendInput{Message: "  hello  ", Title: "  bug  "}); err != nil || got.Message != "hello" || got.Title != "bug" || !strings.HasPrefix(got.RequestID, "cli-fb-") {
		t.Fatalf("unexpected validated output: %+v err=%v", got, err)
	}
}
