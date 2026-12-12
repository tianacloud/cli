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
	set := &cli.Command{Name: "set", Usage: "Set Web application hosting mode", ArgsUsage: "WEB_ID",
		Flags: []cli.Flag{boolOption("json", "Write a structured JSON result"), boolOption("no-open", "Print the Cloudflare connect URL without opening a browser"),
			stringOption("mode", "Target hosting mode (tiana_site, cloudflare, self_hosted)", ""), stringOption("domain", "Custom domain for self_hosted hosting", "")},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			mode := strings.TrimSpace(cmd.String("mode"))
			if cmd.NArg() != 1 || (mode != "tiana_site" && mode != "cloudflare" && mode != "self_hosted") {
				return argumentFailure(ctx, cmd, "Provide WEB_ID and --mode tiana_site|cloudflare|self_hosted")
			}
			if cmd.IsSet("domain") && mode != "self_hosted" {
				return argumentFailure(ctx, cmd, "Use --domain with --mode self_hosted")
			}
			return runHosting(ctx, cmd, output, diagnostics, true, mode == "cloudflare", func(r apppublish.Runner) (any, *apppublish.Error) {
				return r.WebHostingSet(ctx, cmd.Args().First(), mode, cmd.String("domain"))
			})
		},
	}
	status := &cli.Command{Name: "status", Usage: "Show Web hosting, DNS and HTTPS status", ArgsUsage: "WEB_ID",
		Flags: []cli.Flag{boolOption("json", "Write a structured JSON result")}, Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 1 {
				return argumentFailure(ctx, cmd, "Provide WEB_ID")
			}
			return runHosting(ctx, cmd, output, diagnostics, false, false, func(r apppublish.Runner) (any, *apppublish.Error) { return r.WebHostingStatus(ctx, cmd.Args().First()) })
		}}
	return &cli.Command{Name: "hosting", Usage: "Manage Web application hosting", Action: groupAction, Commands: []*cli.Command{set, newEntryCommand(output, diagnostics, false), status}}
}

func runHosting(ctx context.Context, cmd *cli.Command, output, diagnostics io.Writer, mutation, connectCF bool, op func(apppublish.Runner) (any, *apppublish.Error)) error {
	jsonMode := cmd.Bool("json")
	if mutation {
		release, err := lockManagementMutation(ctx, diagnostics)
		if err != nil {
			writeCommandError(diagnostics, err)
			return statusError(1)
		}
		defer release()
	}
	client, err := newAuthClient(ctx, diagnostics, jsonMode)
	if err != nil {
		writeCommandError(diagnostics, err)
		return statusError(1)
	}
	runner, e := (apppublish.Runner{Client: client}).Bind(ctx)
	var result apppublish.Result
	if e != nil {
		result = apppublish.Failure(e)
	} else if connectCF {
		result = runWithCFConnectFallback(ctx, runner, jsonMode, cmd.Bool("no-open"), output, diagnostics, cmd.Args().First(), func() (any, *apppublish.Error) { return op(runner) })
	} else {
		data, e := op(runner)
		if e != nil {
			result = apppublish.Failure(e)
		} else {
			result = apppublish.Success(data)
		}
	}
	return statusError(writeAppResult(result, jsonMode, output, diagnostics))
}

func newWebCFCommand(output, diagnostics io.Writer) *cli.Command {
	return &cli.Command{Name: "cf", Usage: "Manage Cloudflare Workers/Pages integration for a Web app", Action: groupAction, Commands: []*cli.Command{newEntryCommand(output, diagnostics, true)}}
}

func newEntryCommand(output, diagnostics io.Writer, legacyCF bool) *cli.Command {
	name, usage := "entry", "Configure the Web hosting entry"
	flags := []cli.Flag{boolOption("json", "Write a structured JSON result"), boolOption("no-open", "Print the Cloudflare connect URL without opening a browser"),
		&cli.StringSliceFlag{Name: "proxy-route", Usage: "Function proxy route PREFIX=FUNCTION_ID (repeatable)", Local: true},
		boolOption("clear-proxy-routes", "Clear all Function proxy routes"), boolOption("auth-token-export", "Enable or disable browser session token export")}
	if legacyCF {
		name, usage = "install-entry", "Provision or update the Cloudflare Pages Worker shell"
	} else {
		flags = append(flags, stringOption("domain", "Bind a custom domain (for Pages, bind it in Cloudflare first)", ""), boolOption("clear-domain", "Clear the self-hosted custom domain"))
	}
	return &cli.Command{Name: name, Usage: usage, ArgsUsage: "WEB_ID", Flags: flags, Action: func(ctx context.Context, cmd *cli.Command) error {
		if cmd.NArg() != 1 {
			return argumentFailure(ctx, cmd, "Provide WEB_ID")
		}
		req := apppublish.WebHostingEntryRequest{}
		if !legacyCF {
			req.CustomDomain = cmd.String("domain")
			req.ClearCustomDomain = cmd.Bool("clear-domain")
			if cmd.IsSet("domain") && req.ClearCustomDomain {
				return argumentFailure(ctx, cmd, "--domain and --clear-domain are mutually exclusive")
			}
		}
		if cmd.IsSet("auth-token-export") {
			enabled := cmd.Bool("auth-token-export")
			req.AuthTokenExport = &enabled
		}
		if cmd.Bool("clear-proxy-routes") && cmd.IsSet("proxy-route") {
			return argumentFailure(ctx, cmd, "--clear-proxy-routes and --proxy-route are mutually exclusive")
		}
		if cmd.IsSet("proxy-route") || cmd.Bool("clear-proxy-routes") {
			routes := []apppublish.CFProxyRoute{}
			for _, item := range cmd.StringSlice("proxy-route") {
				prefix, id, ok := strings.Cut(item, "=")
				prefix, id = strings.TrimSpace(prefix), strings.TrimSpace(id)
				if !ok || !strings.HasPrefix(prefix, "/") || id == "" {
					return argumentFailure(ctx, cmd, "Invalid --proxy-route; expected /PREFIX=FUNCTION_ID")
				}
				routes = append(routes, apppublish.CFProxyRoute{Prefix: prefix, FunctionInstanceID: id})
			}
			req.ProxyRoutes = &routes
		}
		return runHosting(ctx, cmd, output, diagnostics, true, true, func(r apppublish.Runner) (any, *apppublish.Error) {
			if legacyCF {
				return r.WebCFInstallEntry(ctx, cmd.Args().First(), req)
			}
			return r.WebHostingEntry(ctx, cmd.Args().First(), req)
		})
	}}
}
