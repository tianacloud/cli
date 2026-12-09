package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tianacloud/cli/internal/apppublish"
	"github.com/urfave/cli/v3"
)

func runWithCFConnectFallback(ctx context.Context, runner apppublish.Runner, jsonMode, noOpen bool, output, diagnostics io.Writer, webID string, op func() (any, *apppublish.Error)) apppublish.Result {
	res, e := op()
	if e == nil {
		return apppublish.Success(res)
	}
	if e.Code != "CF_NOT_CONNECTED" && e.Code != "CF_NEEDS_REAUTH" && e.Code != "CF_REAUTH_REQUIRED" {
		return apppublish.Failure(e)
	}

	started, startErr := runner.CFConnectStart(ctx)
	if startErr != nil {
		return apppublish.Failure(startErr)
	}
	if jsonMode {
		return apppublish.Result{
			Status: "pending",
			Data: map[string]any{
				"web_id":      webID,
				"tx_id":       started.TxID,
				"handoff_url": started.HandoffURL,
				"expires_in":  started.ExpiresIn,
			},
			Error: &apppublish.Error{
				Code:       "CF_NOT_CONNECTED",
				Message:    "Cloudflare account is not connected for this space; open handoff_url to connect and retry",
				NextAction: "Open handoff_url in browser, wait via tiana cf connect --tx-id " + started.TxID + ", then re-run this command",
				ExitCode:   3,
			},
		}
	}

	fmt.Fprintf(output, "Cloudflare account is not connected for this space. Open in browser to connect Cloudflare:\n%s\n", started.HandoffURL)
	if !noOpen {
		openLoginBrowser(ctx, started.HandoffURL)
	}
	for {
		timer := time.NewTimer(cfConnectPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return apppublish.Failure(&apppublish.Error{Code: "CANCELLED", Message: "Cloudflare authorization cancelled", ExitCode: 130})
		case <-timer.C:
		}
		st, stErr := runner.CFConnectStatus(ctx, started.TxID)
		if stErr != nil {
			return apppublish.Failure(stErr)
		}
		if st.Status == "pending" || st.Status == "needs_selection" {
			continue
		}
		if st.Status != "bound" {
			return cfStatusResult(st)
		}
		res, retryErr := op()
		if retryErr != nil {
			return apppublish.Failure(retryErr)
		}
		return apppublish.Success(res)
	}
}

func newWebHostingCommand(output, diagnostics io.Writer) *cli.Command {
	return &cli.Command{
		Name:   "hosting",
		Usage:  "Manage Web application hosting mode",
		Action: groupAction,
		Commands: []*cli.Command{
			{
				Name:      "set",
				Usage:     "Switch hosting mode between tiana_site and cloudflare",
				ArgsUsage: "WEB_ID",
				Flags: []cli.Flag{
					boolOption("json", "Write a structured JSON result"),
					boolOption("no-open", "Print the Cloudflare connect URL without opening a browser if OAuth is required"),
					stringOption("mode", "Target hosting mode (tiana_site or cloudflare)", ""),
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					webID := cmd.Args().First()
					mode := strings.TrimSpace(cmd.String("mode"))
					if cmd.NArg() != 1 || (mode != "tiana_site" && mode != "cloudflare") {
						return argumentFailure(ctx, cmd, "Provide WEB_ID and --mode tiana_site|cloudflare")
					}
					jsonMode := cmd.Bool("json")
					release, err := lockManagementMutation(ctx, diagnostics)
					if err != nil {
						writeCommandError(diagnostics, err)
						return statusError(1)
					}
					defer release()
					client, err := newAuthClient(ctx, diagnostics, jsonMode)
					if err != nil {
						writeCommandError(diagnostics, err)
						return statusError(1)
					}
					runner, e := (apppublish.Runner{Client: client}).Bind(ctx)
					if e != nil {
						return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
					}
					result := runWithCFConnectFallback(ctx, runner, jsonMode, cmd.Bool("no-open"), output, diagnostics, webID, func() (any, *apppublish.Error) {
						return runner.WebHostingSet(ctx, webID, mode)
					})
					return statusError(writeAppResult(result, jsonMode, output, diagnostics))
				},
			},
		},
	}
}

func newWebCFCommand(output, diagnostics io.Writer) *cli.Command {
	installEntryCmd := &cli.Command{
		Name:      "install-entry",
		Usage:     "Provision or update the Cloudflare Pages Worker shell for a Web app",
		ArgsUsage: "WEB_ID",
		Flags: []cli.Flag{
			boolOption("json", "Write a structured JSON result"),
			boolOption("no-open", "Print the Cloudflare connect URL without opening a browser if OAuth is required"),
			&cli.StringSliceFlag{Name: "proxy-route", Usage: "Function proxy route PREFIX=FUNCTION_ID (repeatable, e.g. /api=inst-fn)", Local: true},
			boolOption("clear-proxy-routes", "Clear all Function proxy routes on the Cloudflare shell"),
			boolOption("tiana-login", "Enable or disable Built-In Tiana Login (--tiana-login=true|false)"),
			boolOption("auth-token-export", "Include /_tiana/auth/token browser session export route in shell runtime"),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 1 {
				return argumentFailure(ctx, cmd, "Provide WEB_ID")
			}
			webID := cmd.Args().First()
			if cmd.Bool("clear-proxy-routes") && cmd.IsSet("proxy-route") {
				return argumentFailure(ctx, cmd, "--clear-proxy-routes and --proxy-route are mutually exclusive")
			}
			req := apppublish.WebCFInstallEntryRequest{
				AuthTokenExport: cmd.Bool("auth-token-export"),
			}
			if cmd.Bool("clear-proxy-routes") {
				req.HasProxyRoutes = true
				req.ProxyRoutes = []apppublish.CFProxyRoute{}
			} else if cmd.IsSet("proxy-route") {
				req.HasProxyRoutes = true
				rawRoutes := cmd.StringSlice("proxy-route")
				routes := make([]apppublish.CFProxyRoute, 0, len(rawRoutes))
				for _, item := range rawRoutes {
					idx := strings.IndexByte(item, '=')
					if idx <= 0 {
						return argumentFailure(ctx, cmd, "Invalid --proxy-route; expected PREFIX=FUNCTION_ID")
					}
					prefix := strings.TrimSpace(item[:idx])
					fnID := strings.TrimSpace(item[idx+1:])
					if !strings.HasPrefix(prefix, "/") || fnID == "" {
						return argumentFailure(ctx, cmd, "Invalid --proxy-route; prefix must start with / and function ID must be non-empty")
					}
					routes = append(routes, apppublish.CFProxyRoute{Prefix: prefix, FunctionInstanceID: fnID})
				}
				req.ProxyRoutes = routes
			}
			if cmd.IsSet("tiana-login") {
				val := cmd.Bool("tiana-login")
				req.TianaLoginEnabled = &val
			}
			jsonMode := cmd.Bool("json")
			release, err := lockManagementMutation(ctx, diagnostics)
			if err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
			defer release()
			client, err := newAuthClient(ctx, diagnostics, jsonMode)
			if err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
			runner, e := (apppublish.Runner{Client: client}).Bind(ctx)
			if e != nil {
				return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
			}
			result := runWithCFConnectFallback(ctx, runner, jsonMode, cmd.Bool("no-open"), output, diagnostics, webID, func() (any, *apppublish.Error) {
				return runner.WebCFInstallEntry(ctx, webID, req)
			})
			return statusError(writeAppResult(result, jsonMode, output, diagnostics))
		},
	}

	return &cli.Command{
		Name:     "cf",
		Usage:    "Manage Cloudflare Workers/Pages integration for a Web app",
		Action:   groupAction,
		Commands: []*cli.Command{installEntryCmd},
	}
}
