package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/tianacloud/cli/internal/apppublish"
	"github.com/tianacloud/cli/internal/authclient"
	"github.com/tianacloud/cli/internal/clientconfig"
	"github.com/tianacloud/cli/internal/feedback"
	"github.com/tianacloud/cli/internal/localfile"
	"github.com/urfave/cli/v3"
)

const maxFeedbackFileBytes = 64 * 1024

func newFeedbackCommand(input io.Reader, output, diagnostics io.Writer) *cli.Command {
	send := &cli.Command{
		Name:  "send",
		Usage: "Send issue feedback or a follow-up message to Tiana assistant",
		Flags: []cli.Flag{
			&cli.StringFlag{Name: "message", Aliases: []string{"m"}, Usage: "Feedback message text (up to 5000 characters)"},
			&cli.StringFlag{Name: "message-file", Aliases: []string{"f"}, Usage: "UTF-8 file containing the feedback message"},
			&cli.StringFlag{Name: "title", Usage: "Optional title for a new feedback chat (up to 50 characters)"},
			&cli.StringFlag{Name: "chat", Usage: "Existing feedback chat ID to append to"},
			&cli.StringFlag{Name: "request-id", Usage: "Optional stable request ID for retrying an uncertain send"},
			boolOption("json", "Write a structured JSON result"),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return runFeedbackSend(ctx, cmd, input, output, diagnostics)
		},
	}
	diagnose := &cli.Command{
		Name:        "diagnose",
		Usage:       "Check management or Gateway connectivity without logging in or sending feedback",
		Description: "Checks the native TLS handshake only. Git and SQLite use TIANA_TRANSPORT=auto by default. Set TIANA_TRANSPORT=wss for one command to force WebSocket transport. TIANA_DIAGNOSTICS=1 shows the actual transport.",
		Flags: []cli.Flag{
			stringOption("endpoint", "Git or SQLite Endpoint hostname[:port] or HTTPS URL", ""),
			boolOption("json", "Write a structured JSON result"),
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			return runFeedbackDiagnose(ctx, cmd, output, diagnostics)
		},
	}
	return &cli.Command{
		Name:     "feedback",
		Usage:    "Diagnose connectivity or send feedback to Tiana assistant",
		Action:   groupAction,
		Commands: []*cli.Command{send, diagnose},
	}
}

func runFeedbackDiagnose(ctx context.Context, cmd *cli.Command, output, diagnostics io.Writer) error {
	if cmd.NArg() != 0 {
		return argumentFailure(ctx, cmd, "feedback diagnose does not accept positional arguments")
	}
	gateway := cmd.IsSet("endpoint")
	var target *url.URL
	if gateway {
		host, port, err := parseSQLiteDirectEndpoint(cmd.String("endpoint"))
		if err != nil {
			return argumentFailure(ctx, cmd, err.Error())
		}
		target = &url.URL{Scheme: "https", Host: net.JoinHostPort(host, port)}
	} else {
		origin, err := authclient.ResolveOrigin(ctx)
		if err != nil {
			return argumentFailure(ctx, cmd, err.Error())
		}
		origin, err = clientconfig.ParseManagementOrigin(origin)
		if err != nil {
			return argumentFailure(ctx, cmd, err.Error())
		}
		target, _ = url.Parse(origin)
	}
	report := feedback.Diagnose(ctx, target, gateway, version)
	if ctx.Err() != nil {
		return statusError(130)
	}
	return statusError(writeAppResult(apppublish.Success(report), cmd.Bool("json"), output, diagnostics))
}

func runFeedbackSend(ctx context.Context, cmd *cli.Command, input io.Reader, output, diagnostics io.Writer) error {
	jsonMode := cmd.Bool("json")
	failInput := func(msg string) error {
		if jsonMode {
			return statusError(writeAppResult(apppublish.Failure(&apppublish.Error{
				Code:       "INVALID_INPUT",
				Message:    msg,
				NextAction: "Use tiana feedback send --help",
				ExitCode:   2,
			}), true, output, diagnostics))
		}
		return argumentFailure(ctx, cmd, msg)
	}
	if cmd.NArg() != 0 {
		return failInput("tiana feedback send does not accept positional arguments")
	}
	if cmd.IsSet("message") && cmd.IsSet("message-file") {
		return failInput("use either --message or --message-file, not both")
	}
	if cmd.IsSet("chat") && cmd.IsSet("title") {
		return failInput("--title cannot be combined with --chat")
	}
	message, err := readFeedbackMessage(cmd, input)
	if err != nil {
		return failInput(err.Error())
	}
	validated, err := feedback.ValidateInput(feedback.SendInput{
		Title:     cmd.String("title"),
		Message:   message,
		ChatID:    cmd.String("chat"),
		RequestID: cmd.String("request-id"),
	})
	if err != nil {
		return writeFeedbackError(ctx, err, jsonMode, output, diagnostics)
	}
	origin, err := authclient.ResolveOrigin(ctx)
	if err != nil {
		return writeFeedbackError(ctx, err, jsonMode, output, diagnostics)
	}
	target, err := feedback.ResolveTarget(origin)
	if err != nil {
		return writeFeedbackError(ctx, err, jsonMode, output, diagnostics)
	}
	account, err := newAuthClient(ctx, diagnostics, true)
	if err != nil {
		return writeFeedbackError(ctx, err, jsonMode, output, diagnostics)
	}
	result, err := feedback.Send(ctx, account, target, validated)
	if err != nil {
		return writeFeedbackError(ctx, err, jsonMode, output, diagnostics)
	}
	if jsonMode {
		return statusError(writeAppResult(apppublish.Success(result), true, output, diagnostics))
	}
	if result.Title != "" {
		fmt.Fprintf(output, "Title: %s\n", safeDisplay(result.Title))
	}
	fmt.Fprintf(output, "Chat ID: %s\nMessage ID: %s\nRequest ID: %s\nURL: %s\nMini Program URL: %s\n",
		safeDisplay(result.ChatID),
		safeDisplay(result.MessageID),
		safeDisplay(result.RequestID),
		safeDisplay(result.ChatURL),
		safeDisplay(result.MiniProgramURL),
	)
	return nil
}

func readFeedbackMessage(cmd *cli.Command, input io.Reader) (string, error) {
	if cmd.IsSet("message-file") {
		path := strings.TrimSpace(cmd.String("message-file"))
		if path == "" {
			return "", errors.New("--message-file requires a file path")
		}
		data, err := localfile.Read(path, maxFeedbackFileBytes, false)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", errors.New("feedback message file does not exist")
			}
			return "", errors.New("cannot read feedback message file (must be a regular non-symlink file up to 64 KiB)")
		}
		return string(data), nil
	}
	if cmd.IsSet("message") {
		return cmd.String("message"), nil
	}
	if input == nil || isTerminal(input) {
		return "", errors.New("provide --message, --message-file, or pipe feedback on stdin")
	}
	data, err := io.ReadAll(io.LimitReader(input, maxFeedbackFileBytes+1))
	if err != nil {
		return "", errors.New("cannot read feedback message from stdin")
	}
	if len(data) > maxFeedbackFileBytes {
		return "", errors.New("feedback message from stdin exceeds 64 KiB limit")
	}
	return string(data), nil
}

func writeFeedbackError(ctx context.Context, err error, jsonMode bool, output, diagnostics io.Writer) error {
	var oe *feedback.OutcomeError
	if errors.As(err, &oe) {
		exit := oe.ExitCode
		if exit == 0 {
			exit = 1
		}
		if jsonMode {
			status := "failed"
			if oe.Unknown {
				status = "unknown"
			}
			var data any
			if oe.Result != nil {
				data = oe.Result
			}
			res := apppublish.Result{
				Status: status,
				Data:   data,
				Error: &apppublish.Error{
					Code:       oe.Code,
					Message:    oe.Message,
					NextAction: oe.NextAction,
					ExitCode:   exit,
				},
			}
			return statusError(writeAppResult(res, true, output, diagnostics))
		}
		fmt.Fprintf(diagnostics, "tiana: %s\n", safeDisplay(oe.Message))
		if oe.NextAction != "" {
			fmt.Fprintln(diagnostics, safeDisplay(oe.NextAction))
		}
		if oe.Result != nil {
			if oe.Result.ChatID != "" {
				fmt.Fprintf(diagnostics, "Chat ID: %s\n", safeDisplay(oe.Result.ChatID))
			}
			if oe.Result.RequestID != "" {
				fmt.Fprintf(diagnostics, "Request ID: %s\n", safeDisplay(oe.Result.RequestID))
			}
			if oe.Result.ChatURL != "" {
				fmt.Fprintf(diagnostics, "URL: %s\n", safeDisplay(oe.Result.ChatURL))
			}
			if oe.Result.MiniProgramURL != "" {
				fmt.Fprintf(diagnostics, "Mini Program URL: %s\n", safeDisplay(oe.Result.MiniProgramURL))
			}
		}
		return statusError(exit)
	}
	if jsonMode {
		return statusError(managementFailure(err, output, diagnostics, nil))
	}
	writeCommandError(diagnostics, err)
	if ctx.Err() != nil {
		return statusError(130)
	}
	return statusError(1)
}
