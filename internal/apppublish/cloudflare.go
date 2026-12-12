package apppublish

import (
	"context"
	"encoding/json"
	"net/url"
)

type CloudflareStatus struct {
	Connected       bool   `json:"connected"`
	Status          string `json:"status,omitempty"`
	CFAccountID     string `json:"cf_account_id,omitempty"`
	CFAccountName   string `json:"cf_account_name,omitempty"`
	Scopes          string `json:"scopes,omitempty"`
	NeedsReauth     bool   `json:"needs_reauth,omitempty"`
	TokenExpiresAt  int64  `json:"token_expires_at,omitempty"`
	UpdatedAt       int64  `json:"updated_at,omitempty"`
	AuthorizedRoles bool   `json:"authorized,omitempty"`
}

type CloudflareCLIOAuthStart struct {
	TxID       string `json:"tx_id"`
	HandoffURL string `json:"handoff_url"`
	ExpiresIn  int64  `json:"expires_in"`
}

type CloudflareCLIOAuthStatus struct {
	CLITxID      string `json:"cli_tx_id"`
	TenantID     string `json:"tenant_id,omitempty"`
	PrincipalID  string `json:"principal_id,omitempty"`
	Status       string `json:"status"`
	SelectionID  string `json:"selection_id,omitempty"`
	AccountID    string `json:"cf_account_id,omitempty"`
	AccountName  string `json:"cf_account_name,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type CFProxyRoute struct {
	Prefix             string `json:"prefix"`
	FunctionInstanceID string `json:"function_instance_id"`
}

type CloudflareTargetSummary struct {
	CFAccountID        string         `json:"cf_account_id,omitempty"`
	CFProjectID        string         `json:"cf_project_id,omitempty"`
	CFProjectName      string         `json:"cf_project_name,omitempty"`
	ProductionURL      string         `json:"production_url,omitempty"`
	ShellVersion       string         `json:"shell_version,omitempty"`
	ShellStatus        string         `json:"shell_status,omitempty"`
	ActiveDeploymentID string         `json:"active_deployment_id,omitempty"`
	ProxyRoutes        []CFProxyRoute `json:"proxy_routes"`
	AccountMismatch    bool           `json:"account_mismatch,omitempty"`
}

type WebHostingResult struct {
	WebID       string                   `json:"web_id"`
	HostingMode string                   `json:"hosting_mode,omitempty"`
	Cloudflare  *CloudflareTargetSummary `json:"cloudflare,omitempty"`
	SelfHosted  json.RawMessage          `json:"self_hosted,omitempty"`
}

type WebHostingEntryRequest struct {
	CustomDomain      string          `json:"custom_domain,omitempty"`
	ClearCustomDomain bool            `json:"clear_custom_domain,omitempty"`
	ProxyRoutes       *[]CFProxyRoute `json:"proxy_routes,omitempty"`
	AuthTokenExport   *bool           `json:"auth_token_export,omitempty"`
}

func (r Runner) CFStatus(ctx context.Context) (CloudflareStatus, *Error) {
	res, e := r.boundRequest(ctx, "GET", "/api/v1/cf/status", nil)
	if e != nil {
		return CloudflareStatus{}, e
	}
	var status CloudflareStatus
	if json.Unmarshal(res.Body, &status) != nil {
		return CloudflareStatus{}, invalidWebResponse(res.RequestID)
	}
	return status, nil
}

func (r Runner) CFConnectStart(ctx context.Context) (CloudflareCLIOAuthStart, *Error) {
	res, e := r.boundRequest(ctx, "POST", "/api/v1/cf/oauth/cli/start", nil)
	if e != nil {
		return CloudflareCLIOAuthStart{}, e
	}
	var started CloudflareCLIOAuthStart
	if json.Unmarshal(res.Body, &started) != nil || started.TxID == "" || started.HandoffURL == "" {
		return CloudflareCLIOAuthStart{}, invalidWebResponse(res.RequestID)
	}
	return started, nil
}

func (r Runner) CFConnectStatus(ctx context.Context, txID string) (CloudflareCLIOAuthStatus, *Error) {
	if txID == "" {
		return CloudflareCLIOAuthStatus{}, inputError("tx_id is required")
	}
	res, e := r.boundRequest(ctx, "GET", "/api/v1/cf/oauth/cli/status?tx_id="+url.QueryEscape(txID), nil)
	if e != nil {
		return CloudflareCLIOAuthStatus{}, e
	}
	var st CloudflareCLIOAuthStatus
	if json.Unmarshal(res.Body, &st) != nil || st.Status == "" {
		return CloudflareCLIOAuthStatus{}, invalidWebResponse(res.RequestID)
	}
	return st, nil
}

func (r Runner) CFDisconnect(ctx context.Context) (CloudflareStatus, *Error) {
	res, e := r.boundRequest(ctx, "POST", "/api/v1/cf/disconnect", nil)
	if e != nil {
		return CloudflareStatus{}, e
	}
	var status CloudflareStatus
	if len(res.Body) > 0 && json.Unmarshal(res.Body, &status) != nil {
		return CloudflareStatus{}, invalidWebResponse(res.RequestID)
	}
	return status, nil
}

func (r Runner) WebHostingSet(ctx context.Context, webID, mode, domain string) (WebHostingResult, *Error) {
	body := map[string]string{"hosting_mode": mode}
	if domain != "" {
		body["custom_domain"] = domain
	}
	return r.webHostingUpdate(ctx, webID, "/hosting", body)
}

func (r Runner) WebHostingEntry(ctx context.Context, webID string, req WebHostingEntryRequest) (WebHostingResult, *Error) {
	return r.webHostingUpdate(ctx, webID, "/hosting/entry", req)
}

func (r Runner) WebCFInstallEntry(ctx context.Context, webID string, req WebHostingEntryRequest) (WebHostingResult, *Error) {
	return r.webHostingUpdate(ctx, webID, "/cf/install-entry", req)
}

func (r Runner) webHostingUpdate(ctx context.Context, webID, path string, body any) (WebHostingResult, *Error) {
	if !appID(webID) {
		return WebHostingResult{}, inputError("Provide a valid Web ID")
	}
	res, e := r.boundRequest(ctx, "POST", "/api/v1/web-projects/"+url.PathEscape(webID)+path, body)
	if e != nil {
		return WebHostingResult{}, e
	}
	var result WebHostingResult
	if json.Unmarshal(res.Body, &result) != nil || result.WebID != webID {
		return WebHostingResult{}, invalidWebResponse(res.RequestID)
	}
	return result, nil
}

func (r Runner) WebHostingStatus(ctx context.Context, webID string) (json.RawMessage, *Error) {
	if !appID(webID) {
		return nil, inputError("Provide a valid Web ID")
	}
	res, e := r.boundRequest(ctx, "GET", "/api/v1/web-projects/"+url.PathEscape(webID)+"/hosting/status", nil)
	if e != nil {
		return nil, e
	}
	var state struct {
		HostingMode string `json:"hosting_mode"`
	}
	if json.Unmarshal(res.Body, &state) != nil || state.HostingMode == "" {
		return nil, invalidWebResponse(res.RequestID)
	}
	return json.RawMessage(res.Body), nil
}
