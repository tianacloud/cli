package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/tianacloud/cli/internal/apppublish"
	"github.com/tianacloud/cli/internal/authclient"
	"github.com/tianacloud/cli/internal/buildconfig"
	"github.com/tianacloud/cli/internal/localstate"
	"github.com/urfave/cli/v3"
)

type loginProgressWriter struct {
	io.Writer
	cancel      context.CancelFunc
	err         error
	openBrowser func(string)
	line        string
}

func (w *loginProgressWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	n, err := w.Writer.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.err = err
		w.cancel()
	} else if w.openBrowser != nil {
		// The pinned SDK emits the validated verification URI on its own line.
		// Observe that presentation event without changing its login transaction.
		w.line += string(p)
		for w.openBrowser != nil {
			line, rest, complete := strings.Cut(w.line, "\n")
			if !complete {
				break
			}
			w.line = rest
			if strings.HasPrefix(line, "https://") || strings.HasPrefix(line, "http://") {
				open := w.openBrowser
				w.openBrowser = nil
				w.line = ""
				open(line)
			}
		}
	}
	return n, err
}

type loginSourceKey struct{}

func loginSource(ctx context.Context) string {
	if source, ok := ctx.Value(loginSourceKey{}).(string); ok {
		return source
	}
	if source, ok := os.LookupEnv("TIANA_FROM"); ok {
		return source
	}
	return buildconfig.DefaultAcquisitionSource
}

func newLoginCommand(output, diagnostics io.Writer) *cli.Command {
	return &cli.Command{Name: "login", Usage: "Sign in through a browser", Flags: []cli.Flag{
		&cli.StringFlag{Name: "from", Usage: "Registration source (overrides TIANA_FROM; empty clears it)"},
		&cli.StringFlag{Name: "code", Usage: "Exchange a one-time handover code and save the account session"},
		&cli.BoolFlag{Name: "start", Usage: "Return a reusable browser sign-in link without waiting"},
		&cli.BoolFlag{Name: "resume", Usage: "Check browser approval once and save the account session"},
		&cli.BoolFlag{Name: "json", Usage: "Emit a structured login result; blocking progress goes to stderr"},
		&cli.BoolFlag{Name: "no-open", Usage: "Print the login link without opening a browser"},
	}, Action: func(ctx context.Context, cmd *cli.Command) error {
		if cmd.IsSet("from") {
			ctx = context.WithValue(ctx, loginSourceKey{}, cmd.String("from"))
		}
		if cmd.NArg() != 0 {
			return argumentFailure(ctx, cmd, "login accepts no arguments")
		}
		modes := 0
		if cmd.Bool("start") {
			modes++
		}
		if cmd.Bool("resume") {
			modes++
		}
		if cmd.IsSet("code") {
			modes++
		}
		if modes > 1 {
			return argumentFailure(ctx, cmd, "choose at most one of --start, --resume, and --code")
		}
		if cmd.IsSet("code") {
			return statusError(runHandoverLogin(ctx, cmd.String("code"), cmd.Bool("json"), output, diagnostics))
		}
		if !cmd.Bool("start") && !cmd.Bool("resume") {
			return statusError(runLogin(ctx, output, diagnostics, cmd.Bool("no-open")))
		}
		client, err := newAccountClient(ctx, io.Discard, true)
		var transaction authclient.AuthTransaction
		if err == nil {
			if cmd.Bool("start") {
				transaction, err = client.StartLogin(ctx)
			} else {
				transaction, err = client.ResumeLogin(ctx)
			}
		}
		pending := errors.Is(err, authclient.ErrAuthorizationPending) || (err == nil && cmd.Bool("start"))
		status, code, next, exitCode := "succeeded", "", "", 0
		message := ""
		if pending {
			status, code, next, exitCode = "pending", "AUTH_PENDING", "Open verification_uri, approve access, then run tiana login --resume --json", 3
		} else if err != nil {
			status = "failed"
			code, message, next, exitCode = loginFailure(err)
			if exitCode == 4 {
				status = "unknown"
			}
		}
		data := map[string]any{}
		if pending {
			data["pending_auth"] = true
		}
		if errors.Is(err, authclient.ErrLoginNotStarted) {
			data["pending_auth"] = false
		}
		if exitCode == 0 {
			data["logged_in"] = true
			data["pending_auth"] = false
		}
		if pending {
			data["verification_uri"] = transaction.VerificationURIComplete
			data["expires_at"] = transaction.CreatedAt.Add(time.Duration(transaction.ExpiresIn) * time.Second)
			data["retry_after"] = int(transaction.PollInterval / time.Second)
		}
		if cmd.Bool("json") {
			result := map[string]any{"status": status, "data": data, "error": nil}
			if exitCode != 0 {
				failure := map[string]string{"code": code, "message": message}
				if next != "" {
					failure["next_action"] = next
				}
				result["error"] = failure
			}
			if json.NewEncoder(output).Encode(result) != nil {
				return statusError(1)
			}
		} else if pending {
			if _, err := fmt.Fprintln(output, transaction.VerificationURIComplete); err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
			if _, err := fmt.Fprintln(output, next); err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
		} else if err != nil {
			writeCommandError(diagnostics, err)
		} else {
			if _, err := fmt.Fprintln(output, "✓ Signed in"); err != nil {
				writeCommandError(diagnostics, err)
				return statusError(1)
			}
		}
		if pending && cmd.Bool("start") && !cmd.Bool("no-open") && !cmd.Bool("json") {
			openLoginBrowser(ctx, transaction.VerificationURIComplete)
		}
		return statusError(exitCode)
	}}
}

func runHandoverLogin(ctx context.Context, handoverCode string, asJSON bool, output, diagnostics io.Writer) int {
	client, err := newAccountClient(ctx, io.Discard, true)
	var credential authclient.Credential
	if err == nil {
		credential, err = client.ExchangeHandoverCode(ctx, handoverCode)
	}
	if err != nil {
		if asJSON {
			code, message, next, exitCode := loginFailure(err)
			status := "failed"
			if exitCode == 4 {
				status = "unknown"
			}
			failure := map[string]string{"code": code, "message": message}
			if next != "" {
				failure["next_action"] = next
			}
			if json.NewEncoder(output).Encode(map[string]any{"status": status, "data": map[string]any{}, "error": failure}) != nil {
				return 1
			}
			return exitCode
		}
		writeCommandError(diagnostics, err)
		return 1
	}
	if asJSON {
		data := map[string]any{
			"logged_in": true,
			"user_id":   credential.User.ID,
		}
		if credential.User.TenantID != "" {
			data["tenant_id"] = credential.User.TenantID
		}
		if json.NewEncoder(output).Encode(map[string]any{"status": "succeeded", "data": data, "error": nil}) != nil {
			return 1
		}
		return 0
	}
	if _, err := fmt.Fprintln(output, "✓ Signed in"); err != nil {
		writeCommandError(diagnostics, err)
		return 1
	}
	return 0
}

func runLogin(ctx context.Context, output, diagnostics io.Writer, noOpen bool) int {
	loginContext, cancel := context.WithCancel(ctx)
	defer cancel()
	progressOutput := output
	if managementJSON(ctx) {
		progressOutput = diagnostics
	}
	progress := &loginProgressWriter{Writer: progressOutput, cancel: cancel}
	if !noOpen {
		progress.openBrowser = func(uri string) {
			if err := openLoginBrowser(loginContext, uri); err != nil {
				fmt.Fprintln(diagnostics, "tiana: could not open a browser; open the sign-in URL above to continue")
			}
		}
	}
	client, err := newAccountClient(loginContext, progress, false)
	if err == nil {
		_, err = client.Login(loginContext)
	}
	if progress.err != nil {
		err = progress.err
	}
	if err != nil {
		writeCommandError(diagnostics, err)
		if managementJSON(ctx) {
			code, message, next, exitCode := loginFailure(err)
			result := apppublish.Failure(&apppublish.Error{Code: code, Message: message, NextAction: next, ExitCode: exitCode})
			if exitCode == 4 {
				result.Status = "unknown"
			}
			return writeAppResult(result, true, output, diagnostics)
		}
		return 1
	}
	if managementJSON(ctx) {
		return writeAppResult(apppublish.Success(map[string]bool{"logged_in": true}), true, output, diagnostics)
	}
	return 0
}

func openLoginBrowser(ctx context.Context, uri string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := loginBrowserCommand(ctx, runtime.GOOS, uri)
	if command != nil {
		return command.Run()
	}
	return errors.New("browser launcher unavailable")
}

func loginBrowserCommand(ctx context.Context, platform, uri string) *exec.Cmd {
	switch platform {
	case "darwin":
		return exec.CommandContext(ctx, "open", uri)
	case "linux":
		return exec.CommandContext(ctx, "xdg-open", uri)
	case "windows":
		return exec.CommandContext(ctx, "rundll32.exe", "url.dll,FileProtocolHandler", uri)
	default:
		return nil
	}
}

// A command outcome is not the current account's authentication state.
func loginFailure(err error) (code, message, next string, exit int) {
	var local *localstate.Error
	if errors.As(err, &local) {
		next = "Set XDG_CONFIG_HOME to a writable configuration directory, or repair the local path permissions"
		if local.Code == "LOCAL_STATE_BUSY" {
			next = "Wait for the other CLI command to finish, then retry"
		}
		if local.Code == "LEGACY_PENDING_COMMAND" {
			next = "Set TIANA_PENDING_COMMAND_FILE to the previous path and recover the original command"
		}
		return local.Code, safeDisplay(local.Error()), next, 1
	}
	switch {
	case errors.Is(err, authclient.ErrCredentialSaveFailed):
		return "LOCAL_STATE_UNAVAILABLE", "Cannot safely persist local authorization state", "Set XDG_CONFIG_HOME to a writable directory and check the existing state file permissions", 1
	case errors.Is(err, authclient.ErrLoginNotStarted):
		return "NO_PENDING_AUTH", "No pending browser authorization to resume; current login state was not checked", "Run tiana status to check the current account", 1
	case errors.Is(err, authclient.ErrTransactionExpired):
		return "AUTH_EXPIRED", "Browser authorization expired", "Run tiana login --start --no-open --json for a new sign-in link", 5
	case errors.Is(err, authclient.ErrTransactionDenied):
		return "AUTH_DENIED", "Browser authorization was declined", "", 5
	case errors.Is(err, authclient.ErrHandoverRejected):
		return "AUTH_CODE_INVALID", "Handover code is invalid, expired, or already used", "Request a fresh handover code and retry tiana login --code", 5
	case errors.Is(err, authclient.ErrHandoverUnknown):
		return "AUTH_OUTCOME_UNKNOWN", "Handover exchange outcome is unknown; current account state must be checked", "Run tiana status before requesting a new handover code", 4
	case errors.Is(err, authclient.ErrTransactionCompleted):
		return "AUTH_OUTCOME_UNKNOWN", "Authorization was already exchanged; current account state must be checked", "Run tiana status before starting another authorization", 4
	case errors.Is(err, authclient.ErrAuthenticationRequired):
		return "AUTH_REQUIRED", "Account authentication is required", "Run tiana login --start --no-open --json for a sign-in link", 5
	case errors.Is(err, context.Canceled):
		return "CANCELLED", "Login was cancelled", "", 130
	default:
		return "AUTH_UNAVAILABLE", "Cannot complete the authorization request", "Check network availability and current account status before continuing", 1
	}
}
