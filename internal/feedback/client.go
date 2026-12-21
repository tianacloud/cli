// Package feedback submits user issue reports to the Tiana assistant app.
package feedback

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tianacloud/cli/internal/authclient"
	"github.com/tianacloud/cli/internal/clientconfig"
	"github.com/tianacloud/cli/internal/netconfig"
)

const (
	siteSessionCookieName = "__Host-tiana_site_session"
	siteCSRFCookieName    = "__Host-tiana_site_csrf"
	maxMessageRunes       = 5000
	maxTitleRunes         = 50
	maxMessageBodyBytes   = 32 * 1024
)

// Target identifies the Tiana assistant Web app and backing Function.
type Target struct {
	WebID      string
	FunctionID string
}

// SendInput carries a validated feedback message or follow-up reply.
type SendInput struct {
	Title     string
	Message   string
	ChatID    string
	RequestID string
}

// SendResult describes a delivered (or partially started) feedback message.
type SendResult struct {
	ChatID         string `json:"chat_id,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	Seq            int64  `json:"seq,omitempty"`
	RequestID      string `json:"request_id"`
	ChatURL        string `json:"chat_url,omitempty"`
	MiniProgramURL string `json:"mini_program_url,omitempty"`
	Title          string `json:"title,omitempty"`
}

// OutcomeError reports a structured failure or uncertain submission outcome.
type OutcomeError struct {
	Code       string
	Message    string
	NextAction string
	Unknown    bool
	ExitCode   int
	Result     *SendResult
}

func (e *OutcomeError) Error() string { return e.Message }

// ResolveTarget selects the assistant Web and Function IDs for managementOrigin.
func ResolveTarget(managementOrigin string) (Target, error) {
	rawWeb, webSet := os.LookupEnv("TIANA_FEEDBACK_WEB_ID")
	rawFn, fnSet := os.LookupEnv("TIANA_FEEDBACK_FUNCTION_ID")
	if webSet || fnSet {
		webID := strings.TrimSpace(rawWeb)
		fnID := strings.TrimSpace(rawFn)
		if !validID(webID) || !validID(fnID) {
			return Target{}, &OutcomeError{
				Code:       "INVALID_INPUT",
				Message:    "TIANA_FEEDBACK_WEB_ID and TIANA_FEEDBACK_FUNCTION_ID must both be valid IDs",
				NextAction: "Set both feedback override IDs or unset them to use the default online assistant",
				ExitCode:   2,
			}
		}
		return Target{WebID: webID, FunctionID: fnID}, nil
	}
	if strings.TrimRight(strings.TrimSpace(managementOrigin), "/") != clientconfig.DefaultManagementOrigin {
		return Target{}, &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Feedback defaults to the online Tiana assistant and is not configured for this environment",
			NextAction: "Switch to the default online environment or set TIANA_FEEDBACK_WEB_ID and TIANA_FEEDBACK_FUNCTION_ID",
			ExitCode:   1,
		}
	}
	return Target{
		WebID:      clientconfig.DefaultFeedbackWebID,
		FunctionID: clientconfig.DefaultFeedbackFunctionID,
	}, nil
}

// ValidateInput normalizes and checks feedback limits before network access.
func ValidateInput(in SendInput) (SendInput, error) {
	invalid := func(message string) (SendInput, error) {
		return SendInput{}, &OutcomeError{
			Code:       "INVALID_INPUT",
			Message:    message,
			NextAction: "Use tiana feedback send --help",
			ExitCode:   2,
		}
	}
	in.Message = strings.TrimSpace(in.Message)
	in.Title = strings.TrimSpace(in.Title)
	in.ChatID = strings.TrimSpace(in.ChatID)
	in.RequestID = strings.TrimSpace(in.RequestID)

	if in.Message == "" {
		return invalid("feedback message is required")
	}
	if !utf8.ValidString(in.Message) {
		return invalid("feedback message must be valid UTF-8")
	}
	if utf8.RuneCountInString(in.Message) > maxMessageRunes {
		return invalid(fmt.Sprintf("feedback message must be at most %d characters", maxMessageRunes))
	}
	if in.Title != "" {
		if in.ChatID != "" {
			return invalid("--title cannot be combined with --chat")
		}
		if !utf8.ValidString(in.Title) {
			return invalid("feedback title must be valid UTF-8")
		}
		if utf8.RuneCountInString(in.Title) > maxTitleRunes {
			return invalid(fmt.Sprintf("feedback title must be at most %d characters", maxTitleRunes))
		}
		if strings.IndexFunc(in.Title, unicode.IsControl) >= 0 {
			return invalid("feedback title cannot contain control characters")
		}
	}
	if in.ChatID != "" && !validID(in.ChatID) {
		return invalid("chat ID is invalid")
	}
	if in.RequestID == "" {
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return SendInput{}, fmt.Errorf("generate request ID: %w", err)
		}
		in.RequestID = "cli-fb-" + hex.EncodeToString(raw[:])
	} else if len(in.RequestID) > 128 || strings.IndexFunc(in.RequestID, func(r rune) bool {
		return unicode.IsControl(r) || unicode.IsSpace(r)
	}) >= 0 {
		return invalid("request ID is invalid")
	}
	payload, err := json.Marshal(messageRequest{
		ChatID:    in.ChatID,
		RequestID: in.RequestID,
		Text:      in.Message,
	})
	if err != nil {
		return invalid("feedback message cannot be serialized")
	}
	limit := maxMessageBodyBytes
	if in.ChatID == "" {
		limit -= 64
	}
	if len(payload) > limit {
		return invalid("feedback message payload exceeds 32 KiB limit")
	}
	return in, nil
}

type messageRequest struct {
	ChatID    string `json:"chat_id"`
	RequestID string `json:"request_id"`
	Text      string `json:"text"`
}

// Send submits a feedback message (or appends to an existing chat) in Tiana assistant.
func Send(ctx context.Context, account *authclient.Client, target Target, in SendInput) (SendResult, error) {
	if !validID(target.WebID) || !validID(target.FunctionID) {
		return SendResult{}, &OutcomeError{
			Code:       "INVALID_INPUT",
			Message:    "feedback target IDs are invalid",
			NextAction: "Check TIANA_FEEDBACK_WEB_ID and TIANA_FEEDBACK_FUNCTION_ID",
			ExitCode:   2,
		}
	}
	var err error
	in, err = ValidateInput(in)
	if err != nil {
		return SendResult{}, err
	}
	if account == nil {
		return SendResult{}, authclient.ErrAuthenticationRequired
	}
	pinned, err := account.PinCredential(ctx)
	if err != nil {
		return SendResult{}, err
	}
	transport, err := netconfig.NewTransport(ctx)
	if err != nil {
		return SendResult{}, err
	}
	httpClient := &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	var txResp struct {
		RedirectURL string `json:"redirect_url"`
	}
	_, err = pinned.DoJSON(ctx, http.MethodPost, "/api/v1/auth/site/transactions", map[string]string{
		"web_id": target.WebID,
	}, nil, &txResp)
	if err != nil {
		return SendResult{}, err
	}
	appOrigin, grant, err := parseHandoffURL(txResp.RedirectURL, target.WebID)
	if err != nil {
		return SendResult{}, &OutcomeError{
			Code:       "FEEDBACK_AUTH_INVALID",
			Message:    err.Error(),
			NextAction: "Verify the current login with tiana status and retry",
			ExitCode:   1,
		}
	}

	sessionCookie, csrfCookie, err := exchangeSiteSession(ctx, httpClient, appOrigin, target.WebID, grant)
	if err != nil {
		return SendResult{}, err
	}
	defer logoutSiteSession(ctx, httpClient, appOrigin, target.WebID, sessionCookie, csrfCookie)

	profile, err := fetchSiteSession(ctx, httpClient, appOrigin, target.WebID, sessionCookie)
	if err != nil {
		return SendResult{}, err
	}
	fnOrigin, fnToken, err := fetchFunctionConnection(ctx, httpClient, appOrigin, target.WebID, target.FunctionID, sessionCookie, csrfCookie)
	if err != nil {
		return SendResult{}, err
	}
	if err := syncAssistantProfile(ctx, httpClient, fnOrigin, fnToken, profile); err != nil {
		return SendResult{}, err
	}

	chatID := in.ChatID
	chatTitle := ""
	if chatID == "" && in.Title != "" {
		created, err := createNamedChat(ctx, httpClient, fnOrigin, fnToken, in.Title)
		if err != nil {
			return SendResult{}, err
		}
		chatID = created.ID
		chatTitle = created.Title
	}

	sent, err := postAssistantMessage(ctx, httpClient, fnOrigin, fnToken, appOrigin, target.WebID, chatID, in.RequestID, in.Message)
	miniProgramURL := buildMiniProgramURL(pinned.Origin(), target.WebID)
	if err != nil {
		var outcome *OutcomeError
		if errors.As(err, &outcome) && outcome.Unknown {
			res := &SendResult{
				ChatID:         chatID,
				RequestID:      in.RequestID,
				MiniProgramURL: miniProgramURL,
				Title:          chatTitle,
			}
			if chatID != "" {
				res.ChatURL = buildChatURL(appOrigin, target.WebID, chatID)
				outcome.NextAction = fmt.Sprintf("Check %s or retry with --chat %s --request-id %s", res.ChatURL, chatID, in.RequestID)
			}
			outcome.Result = res
		}
		return SendResult{}, err
	}
	return SendResult{
		ChatID:         sent.ChatID,
		MessageID:      sent.ID,
		Seq:            sent.Seq,
		RequestID:      sent.RequestID,
		ChatURL:        buildChatURL(appOrigin, target.WebID, sent.ChatID),
		MiniProgramURL: miniProgramURL,
		Title:          chatTitle,
	}, nil
}

type siteGrant struct {
	Transaction  string `json:"transaction"`
	Code         string `json:"code"`
	ClientSecret string `json:"client_secret"`
}

func parseHandoffURL(rawURL, webID string) (string, siteGrant, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return "", siteGrant{}, errors.New("assistant handoff URL is invalid")
	}
	if !allowedOriginScheme(parsed) {
		return "", siteGrant{}, errors.New("assistant handoff URL uses an unsupported scheme")
	}
	params, err := url.ParseQuery(parsed.Fragment)
	if err != nil {
		return "", siteGrant{}, errors.New("assistant handoff grant is invalid")
	}
	grant := siteGrant{
		Transaction:  params.Get("transaction"),
		Code:         params.Get("code"),
		ClientSecret: params.Get("client_secret"),
	}
	if grant.Transaction == "" || grant.Code == "" || grant.ClientSecret == "" {
		return "", siteGrant{}, errors.New("assistant handoff grant is incomplete")
	}
	appHost := parsed.Host
	if net.ParseIP(parsed.Hostname()) == nil && !strings.HasPrefix(strings.ToLower(appHost), strings.ToLower(webID)+".") {
		appHost = webID + "." + appHost
	}
	return parsed.Scheme + "://" + appHost, grant, nil
}

func exchangeSiteSession(ctx context.Context, client *http.Client, appOrigin, webID string, grant siteGrant) (string, string, error) {
	endpoint := fmt.Sprintf("%s/web/%s/_tiana/device-login", appOrigin, url.PathEscape(webID))
	headers := map[string]string{
		"Origin":               appOrigin,
		"X-Tiana-Device-Login": "1",
		"Content-Type":         "application/json",
	}
	resp, body, err := doHTTPJSON(ctx, client, http.MethodPost, endpoint, headers, grant)
	if err != nil {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_SITE_UNAVAILABLE",
			Message:    "Could not establish an assistant session",
			NextAction: "Check network connectivity and retry",
			ExitCode:   1,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_SITE_AUTH_FAILED",
			Message:    fmt.Sprintf("Assistant session exchange failed (HTTP %d)", resp.StatusCode),
			NextAction: "Verify your account login with tiana status and retry",
			ExitCode:   1,
		}
	}
	_ = body
	var sessionCookie, csrfCookie string
	for _, c := range resp.Cookies() {
		switch c.Name {
		case siteSessionCookieName:
			sessionCookie = c.Value
		case siteCSRFCookieName:
			csrfCookie = c.Value
		}
	}
	if sessionCookie == "" || csrfCookie == "" {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_SITE_AUTH_FAILED",
			Message:    "Assistant session exchange did not return required session cookies",
			NextAction: "Verify your account login with tiana status and retry",
			ExitCode:   1,
		}
	}
	return sessionCookie, csrfCookie, nil
}

func logoutSiteSession(ctx context.Context, client *http.Client, appOrigin, webID, sessionCookie, csrfCookie string) {
	if sessionCookie == "" || csrfCookie == "" {
		return
	}
	logoutCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	endpoint := fmt.Sprintf("%s/web/%s/_tiana/logout", appOrigin, url.PathEscape(webID))
	req, err := http.NewRequestWithContext(logoutCtx, http.MethodPost, endpoint, nil)
	if err != nil {
		return
	}
	req.Header.Set("Origin", appOrigin)
	req.Header.Set("X-CSRF-Token", csrfCookie)
	req.AddCookie(&http.Cookie{Name: siteSessionCookieName, Value: sessionCookie})
	resp, err := client.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}
}

type siteProfile struct {
	UserID    string
	Nickname  string
	AvatarURL string
}

func fetchSiteSession(ctx context.Context, client *http.Client, appOrigin, webID, sessionCookie string) (siteProfile, error) {
	endpoint := fmt.Sprintf("%s/web/%s/_tiana/session", appOrigin, url.PathEscape(webID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return siteProfile{}, err
	}
	req.AddCookie(&http.Cookie{Name: siteSessionCookieName, Value: sessionCookie})
	resp, err := client.Do(req)
	if err != nil {
		return siteProfile{}, &OutcomeError{
			Code:       "FEEDBACK_SITE_UNAVAILABLE",
			Message:    "Could not read assistant session profile",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	body, readErr := readBoundedBody(resp.Body, 64*1024)
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode != http.StatusOK {
		return siteProfile{}, &OutcomeError{
			Code:       "FEEDBACK_SITE_AUTH_FAILED",
			Message:    fmt.Sprintf("Assistant session lookup failed (HTTP %d)", resp.StatusCode),
			NextAction: "Verify your account login with tiana status and retry",
			ExitCode:   1,
		}
	}
	var session struct {
		Status string `json:"status"`
		User   struct {
			UserID      string `json:"user_id"`
			Username    string `json:"username"`
			DisplayName string `json:"display_name"`
			AvatarURL   string `json:"avatar_url"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &session); err != nil || session.Status != "SESSION_ACTIVE" || session.User.UserID == "" {
		return siteProfile{}, &OutcomeError{
			Code:       "FEEDBACK_SITE_AUTH_FAILED",
			Message:    "Assistant session profile is incomplete",
			NextAction: "Verify your account login with tiana status and retry",
			ExitCode:   1,
		}
	}
	nickname := strings.TrimSpace(session.User.DisplayName)
	if nickname == "" {
		nickname = strings.TrimSpace(session.User.Username)
	}
	if nickname == "" {
		nickname = session.User.UserID
	}
	return siteProfile{
		UserID:    session.User.UserID,
		Nickname:  nickname,
		AvatarURL: session.User.AvatarURL,
	}, nil
}

func fetchFunctionConnection(ctx context.Context, client *http.Client, appOrigin, webID, functionID, sessionCookie, csrfCookie string) (string, string, error) {
	endpoint := fmt.Sprintf("%s/web/%s/_tiana/function-connection", appOrigin, url.PathEscape(webID))
	headers := map[string]string{
		"Origin":       appOrigin,
		"X-CSRF-Token": csrfCookie,
		"Content-Type": "application/json",
		"Cookie":       siteSessionCookieName + "=" + sessionCookie,
	}
	resp, body, err := doHTTPJSON(ctx, client, http.MethodPost, endpoint, headers, map[string]string{
		"instance_id": functionID,
	})
	if err != nil {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Could not request assistant backend connection",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    fmt.Sprintf("Assistant backend connection failed (HTTP %d)", resp.StatusCode),
			NextAction: "Verify your login and space permissions, then retry",
			ExitCode:   1,
		}
	}
	var conn struct {
		Origin string `json:"origin"`
		Token  string `json:"token"`
	}
	if err := json.Unmarshal(body, &conn); err != nil || conn.Origin == "" || conn.Token == "" {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Assistant backend connection response was invalid",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	parsed, err := url.Parse(conn.Origin)
	if err != nil || !allowedOriginScheme(parsed) || parsed.Hostname() == "" || parsed.User != nil || (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Assistant backend origin is invalid",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	return strings.TrimRight(conn.Origin, "/"), conn.Token, nil
}

func syncAssistantProfile(ctx context.Context, client *http.Client, fnOrigin, fnToken string, profile siteProfile) error {
	endpoint := fnOrigin + "/api/me/profile"
	headers := map[string]string{
		"Authorization": "Bearer " + fnToken,
		"Content-Type":  "application/json",
	}
	payload := struct {
		Nickname       string `json:"nickname"`
		AvatarURL      string `json:"avatar_url"`
		ExpectedUserID string `json:"expected_user_id"`
	}{
		Nickname:       profile.Nickname,
		AvatarURL:      profile.AvatarURL,
		ExpectedUserID: profile.UserID,
	}
	resp, body, err := doHTTPJSON(ctx, client, http.MethodPost, endpoint, headers, payload)
	if err != nil {
		return &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Could not reach Tiana assistant service",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    fmt.Sprintf("Tiana assistant profile sync failed (HTTP %d)", resp.StatusCode),
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	var me struct {
		ID       string `json:"id"`
		Official bool   `json:"official"`
	}
	if err := json.Unmarshal(body, &me); err != nil || me.ID == "" {
		return &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Tiana assistant profile response was invalid",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	if me.Official {
		return &OutcomeError{
			Code:       "OFFICIAL_SPACE_NOT_SUPPORTED",
			Message:    "Current space is the official support space and cannot create user feedback chats",
			NextAction: "Switch to a regular space with `tiana space switch` before sending feedback",
			ExitCode:   1,
		}
	}
	return nil
}

type chatResponse struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

func createNamedChat(ctx context.Context, client *http.Client, fnOrigin, fnToken, title string) (chatResponse, error) {
	endpoint := fnOrigin + "/api/chats"
	headers := map[string]string{
		"Authorization": "Bearer " + fnToken,
		"Content-Type":  "application/json",
	}
	resp, body, err := doHTTPJSON(ctx, client, http.MethodPost, endpoint, headers, map[string]string{
		"title": title,
	})
	if err != nil {
		return chatResponse{}, &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Could not create feedback chat in Tiana assistant",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	if resp.StatusCode != http.StatusOK {
		code, msg, next := mapAssistantWriteError(resp.StatusCode, "create feedback chat")
		return chatResponse{}, &OutcomeError{Code: code, Message: msg, NextAction: next, ExitCode: 1}
	}
	var chat chatResponse
	if err := json.Unmarshal(body, &chat); err != nil || !validID(chat.ID) {
		return chatResponse{}, &OutcomeError{
			Code:       "FEEDBACK_UNAVAILABLE",
			Message:    "Tiana assistant returned an invalid chat response",
			NextAction: "Retry sending feedback",
			ExitCode:   1,
		}
	}
	return chat, nil
}

type messageResponse struct {
	ID        string `json:"id"`
	ChatID    string `json:"chat_id"`
	Seq       int64  `json:"seq"`
	RequestID string `json:"request_id"`
}

func postAssistantMessage(ctx context.Context, client *http.Client, fnOrigin, fnToken, appOrigin, webID, chatID, requestID, text string) (messageResponse, error) {
	endpoint := fnOrigin + "/api/messages"
	headers := map[string]string{
		"Authorization": "Bearer " + fnToken,
		"Content-Type":  "application/json",
	}
	unknown := func() error {
		return &OutcomeError{
			Code:       "FEEDBACK_OUTCOME_UNKNOWN",
			Message:    "Feedback message outcome could not be confirmed",
			NextAction: fmt.Sprintf("Check %s/web/%s/ or retry with --request-id %s", appOrigin, url.PathEscape(webID), requestID),
			Unknown:    true,
			ExitCode:   4,
		}
	}
	resp, body, err := doHTTPJSON(ctx, client, http.MethodPost, endpoint, headers, messageRequest{
		ChatID:    chatID,
		RequestID: requestID,
		Text:      text,
	})
	if err != nil {
		return messageResponse{}, unknown()
	}
	if resp.StatusCode >= 500 {
		return messageResponse{}, unknown()
	}
	if resp.StatusCode != http.StatusOK {
		code, msg, next := mapAssistantWriteError(resp.StatusCode, "send feedback message")
		return messageResponse{}, &OutcomeError{Code: code, Message: msg, NextAction: next, ExitCode: 1}
	}
	var msg messageResponse
	if err := json.Unmarshal(body, &msg); err != nil || !validID(msg.ID) || !validID(msg.ChatID) {
		return messageResponse{}, unknown()
	}
	if msg.RequestID == "" {
		msg.RequestID = requestID
	}
	return msg, nil
}

func mapAssistantWriteError(status int, action string) (string, string, string) {
	switch status {
	case http.StatusNotFound:
		return "FEEDBACK_CHAT_NOT_FOUND", "Feedback chat was not found or is not accessible in this space", "Check the chat ID or omit --chat to start a new feedback chat"
	case http.StatusForbidden:
		return "FEEDBACK_FORBIDDEN", "Permission denied by Tiana assistant", "Switch to a regular space with `tiana space switch` and retry"
	case http.StatusConflict:
		return "FEEDBACK_CONFLICT", "Feedback chat was deleted or request_id was already used with different content", "Use a new feedback chat or check existing messages before retrying"
	case http.StatusBadRequest:
		return "INVALID_INPUT", fmt.Sprintf("Tiana assistant rejected the request to %s", action), "Check the title and message length limits and retry"
	default:
		return "FEEDBACK_UNAVAILABLE", fmt.Sprintf("Tiana assistant failed to %s (HTTP %d)", action, status), "Retry sending feedback"
	}
}

func doHTTPJSON(ctx context.Context, client *http.Client, method, endpoint string, headers map[string]string, payload any) (*http.Response, []byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, err
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, err := readBoundedBody(resp.Body, 256*1024)
	if err != nil {
		return resp, nil, err
	}
	return resp, body, nil
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response body exceeded limit")
	}
	return data, nil
}

func buildChatURL(appOrigin, webID, chatID string) string {
	return fmt.Sprintf("%s/web/%s/#chat/%s", appOrigin, url.PathEscape(webID), url.PathEscape(chatID))
}

func buildMiniProgramURL(managementOrigin, webID string) string {
	return fmt.Sprintf("%s/mini-program/apps/%s", strings.TrimRight(managementOrigin, "/"), url.PathEscape(webID))
}

func allowedOriginScheme(parsed *url.URL) bool {
	if parsed.Scheme == "https" {
		return true
	}
	if parsed.Scheme != "http" {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
