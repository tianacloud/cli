package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/tianacloud/cli/internal/apppublish"
	"github.com/urfave/cli/v3"
)

var cfConnectPollInterval = 2 * time.Second

func newCFCommand(output, diagnostics io.Writer) *cli.Command {
	statusCmd := &cli.Command{
		Name:  "status",
		Usage: "Show Cloudflare connection status for the current space",
		Flags: []cli.Flag{boolOption("json", "Write a structured JSON result")},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 0 {
				return argumentFailure(ctx, cmd, "cf status takes no arguments")
			}
			client, err := newAuthClient(ctx, diagnostics, cmd.Bool("json"))
			if err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
			runner, e := (apppublish.Runner{Client: client}).Bind(ctx)
			if e != nil {
				return statusError(writeAppResult(apppublish.Failure(e), cmd.Bool("json"), output, diagnostics))
			}
			st, e := runner.CFStatus(ctx)
			if e != nil {
				return statusError(writeAppResult(apppublish.Failure(e), cmd.Bool("json"), output, diagnostics))
			}
			return statusError(writeAppResult(apppublish.Success(st), cmd.Bool("json"), output, diagnostics))
		},
	}

	connectCmd := &cli.Command{
		Name:  "connect",
		Usage: "Connect a Cloudflare account to the current space via browser OAuth",
		Flags: []cli.Flag{
			boolOption("json", "Write a structured JSON result"),
			boolOption("no-open", "Print the handoff URL without opening a browser"),
			boolOption("start", "Start CLI OAuth handoff and return tx_id and handoff_url immediately"),
			stringOption("tx-id", "Check an existing CLI OAuth handoff transaction", ""),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 0 {
				return argumentFailure(ctx, cmd, "cf connect takes no arguments")
			}
			if cmd.Bool("start") && cmd.IsSet("tx-id") {
				return argumentFailure(ctx, cmd, "choose at most one of --start and --tx-id")
			}
			jsonMode := cmd.Bool("json")
			client, err := newAuthClient(ctx, diagnostics, jsonMode)
			if err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
			runner, e := (apppublish.Runner{Client: client}).Bind(ctx)
			if e != nil {
				return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
			}
			if cmd.IsSet("tx-id") {
				st, e := runner.CFConnectStatus(ctx, cmd.String("tx-id"))
				if e != nil {
					return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
				}
				return statusError(writeAppResult(cfStatusResult(st), jsonMode, output, diagnostics))
			}
			started, e := runner.CFConnectStart(ctx)
			if e != nil {
				return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
			}
			if cmd.Bool("start") {
				if !jsonMode && !cmd.Bool("no-open") {
					openLoginBrowser(ctx, started.HandoffURL)
				}
				return statusError(writeAppResult(apppublish.Success(started), jsonMode, output, diagnostics))
			}
			if jsonMode {
				fmt.Fprintln(diagnostics, started.HandoffURL)
			} else {
				fmt.Fprintf(output, "Open in browser to connect Cloudflare:\n%s\n", started.HandoffURL)
				if !cmd.Bool("no-open") {
					openLoginBrowser(ctx, started.HandoffURL)
				}
			}
			for {
				timer := time.NewTimer(cfConnectPollInterval)
				select {
				case <-ctx.Done():
					timer.Stop()
					return statusError(writeAppResult(apppublish.Failure(&apppublish.Error{Code: "CANCELLED", Message: "Cloudflare authorization cancelled", ExitCode: 130}), jsonMode, output, diagnostics))
				case <-timer.C:
				}
				st, e := runner.CFConnectStatus(ctx, started.TxID)
				if e != nil {
					return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
				}
				if st.Status == "pending" || st.Status == "needs_selection" {
					continue
				}
				return statusError(writeAppResult(cfStatusResult(st), jsonMode, output, diagnostics))
			}
		},
	}

	disconnectCmd := &cli.Command{
		Name:  "disconnect",
		Usage: "Disconnect the Cloudflare account from the current space",
		Flags: []cli.Flag{boolOption("json", "Write a structured JSON result")},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			if cmd.NArg() != 0 {
				return argumentFailure(ctx, cmd, "cf disconnect takes no arguments")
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
			st, e := runner.CFDisconnect(ctx)
			if e != nil {
				return statusError(writeAppResult(apppublish.Failure(e), jsonMode, output, diagnostics))
			}
			return statusError(writeAppResult(apppublish.Success(st), jsonMode, output, diagnostics))
		},
	}

	return &cli.Command{
		Name:     "cf",
		Usage:    "Cloudflare account connection commands",
		Action:   groupAction,
		Commands: []*cli.Command{statusCmd, connectCmd, disconnectCmd},
	}
}

func cfStatusResult(st apppublish.CloudflareCLIOAuthStatus) apppublish.Result {
	switch st.Status {
	case "bound":
		return apppublish.Success(st)
	case "pending", "needs_selection":
		return apppublish.Result{
			Status: "pending",
			Data:   st,
			Error: &apppublish.Error{
				Code:       "CF_OAUTH_PENDING",
				Message:    "Cloudflare authorization is waiting for browser completion",
				NextAction: "Complete the browser flow and run tiana cf connect --tx-id " + st.CLITxID,
				ExitCode:   3,
			},
		}
	default:
		code := st.ErrorCode
		if code == "" {
			code = "CF_OAUTH_" + st.Status
		}
		msg := st.ErrorMessage
		if msg == "" {
			msg = "Cloudflare authorization did not succeed (" + st.Status + ")"
		}
		return apppublish.Result{
			Status: "failed",
			Data:   st,
			Error: &apppublish.Error{
				Code:       code,
				Message:    msg,
				NextAction: "Run tiana cf connect to start a fresh authorization",
				ExitCode:   1,
			},
		}
	}
}
