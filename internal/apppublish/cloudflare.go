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
	TianaLoginEnabled  bool           `json:"tiana_login_enabled"`
	AccountMismatch    bool           `json:"account_mismatch,omitempty"`
}

type WebHostingResult struct {
	WebID       string                   `json:"web_id"`
	HostingMode string                   `json:"hosting_mode,omitempty"`
	Cloudflare  *CloudflareTargetSummary `json:"cloudflare,omitempty"`
}

type WebCFInstallEntryRequest struct {
	ProxyRoutes       []CFProxyRoute `json:"proxy_routes,omitempty"`
	HasProxyRoutes    bool           `json:"-"`
	TianaLoginEnabled *bool          `json:"tiana_login_enabled,omitempty"`
	AuthTokenExport   bool           `json:"auth_token_export,omitempty"`
}

func (r WebCFInstallEntryRequest) MarshalJSON() ([]byte, error) {
	payload := map[string]any{}
	if r.HasProxyRoutes {
		routes := r.ProxyRoutes
		if routes == nil {
			routes = []CFProxyRoute{}
		}
		payload["proxy_routes"] = routes
	}
	if r.TianaLoginEnabled != nil {
		payload["tiana_login_enabled"] = *r.TianaLoginEnabled
	}
	if r.AuthTokenExport {
		payload["auth_token_export"] = true
	}
	return json.Marshal(payload)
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

func (r Runner) WebHostingSet(ctx context.Context, webID, hostingMode string) (WebHostingResult, *Error) {
	if !appID(webID) {
		return WebHostingResult{}, inputError("Provide a valid Web ID")
	}
	if hostingMode != "tiana_site" && hostingMode != "cloudflare" {
		return WebHostingResult{}, inputError("--mode must be tiana_site or cloudflare")
	}
	res, e := r.boundRequest(ctx, "POST", "/api/v1/web-projects/"+url.PathEscape(webID)+"/hosting", map[string]string{"hosting_mode": hostingMode})
	if e != nil {
		return WebHostingResult{}, e
	}
	var result WebHostingResult
	if json.Unmarshal(res.Body, &result) != nil || result.WebID != webID {
		return WebHostingResult{}, invalidWebResponse(res.RequestID)
	}
	return result, nil
}

func (r Runner) WebCFInstallEntry(ctx context.Context, webID string, req WebCFInstallEntryRequest) (WebHostingResult, *Error) {
	if !appID(webID) {
		return WebHostingResult{}, inputError("Provide a valid Web ID")
	}
	res, e := r.boundRequest(ctx, "POST", "/api/v1/web-projects/"+url.PathEscape(webID)+"/cf/install-entry", req)
	if e != nil {
		return WebHostingResult{}, e
	}
	var result WebHostingResult
	if json.Unmarshal(res.Body, &result) != nil || result.WebID != webID {
		return WebHostingResult{}, invalidWebResponse(res.RequestID)
	}
	return result, nil
}
