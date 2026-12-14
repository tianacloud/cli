package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tianacloud/cli/internal/apppublish"
	"github.com/tianacloud/cli/internal/authclient"
	"github.com/tianacloud/cli/internal/functions"
	"github.com/urfave/cli/v3"
)

const cronTasks = "/api/v1/cron/tasks"

type cronRef struct {
	ID   string `json:"task_id"`
	Name string `json:"name"`
}

type cronPage struct {
	Items []cronRef `json:"items"`
	Total int       `json:"total"`
}

func resolveCron(ctx context.Context, c *functions.Client, reference string) (string, error) {
	var match string
	for page := 1; ; page++ {
		var result cronPage
		q := url.Values{"search": {reference}, "page": {strconv.Itoa(page)}, "page_size": {"100"}}
		if err := c.Request(ctx, "GET", cronTasks+"?"+q.Encode(), nil, &result); err != nil {
			return "", err
		}
		for _, t := range result.Items {
			if t.ID == reference {
				return t.ID, nil
			}
			if t.Name == reference {
				if match != "" {
					return "", errors.New("multiple tasks have that name, use a task ID")
				}
				match = t.ID
			}
		}
		if page*100 >= result.Total || len(result.Items) == 0 {
			break
		}
	}
	if match == "" {
		return "", errors.New("task not found")
	}
	return match, nil
}

func newCronCommand(input io.Reader, output, diagnostics io.Writer) *cli.Command {
	group := &cli.Command{Name: "cron", Usage: "Schedule HTTP calls to functions"}
	flag := func(name, usage string) *cli.StringFlag { return &cli.StringFlag{Name: name, Usage: usage} }
	function := func() *cli.StringFlag { return flag("function", "Function ID or exact name") }
	edit := func(create bool) []cli.Flag {
		return []cli.Flag{
			&cli.StringFlag{Name: "name", Usage: "Task name", Required: create},
			&cli.StringFlag{Name: "schedule", Usage: "Five-field cron expression", Required: create},
			&cli.StringFlag{Name: "timezone", Usage: "IANA time zone", Value: "Asia/Shanghai"},
			&cli.StringFlag{Name: "path", Usage: "Function POST path", Value: "/scheduled"},
			flag("description", "Task description"), &cli.IntFlag{Name: "timeout-ms", Usage: "Invocation timeout in milliseconds"},
		}
	}
	add := func(name, usage string, flags ...cli.Flag) {
		needTask := name != "list" && name != "create"
		command := &cli.Command{Name: name, Usage: usage, Flags: append(flags, functionJSONFlag())}
		if needTask {
			command.ArgsUsage = "TASK"
		}
		command.Action = func(ctx context.Context, cmd *cli.Command) error {
			if (needTask && (cmd.NArg() != 1 || strings.TrimSpace(cmd.Args().First()) == "")) || (!needTask && cmd.NArg() != 0) {
				return argumentFailure(ctx, cmd, "expected "+name+" "+command.ArgsUsage)
			}
			if name == "list" && (cmd.Int("page") < 1 || cmd.Int("page-size") < 1) {
				return argumentFailure(ctx, cmd, "page and page size must be positive")
			}
			return runFunctionCommand(ctx, cmd, output, diagnostics, func(c *functions.Client) (apppublish.Result, error) {
				return cronRequest(ctx, cmd, c, input, diagnostics)
			})
		}
		group.Commands = append(group.Commands, command)
	}
	add("list", "List scheduled tasks", function(), flag("status", "enabled, disabled or unbound"), flag("search", "Task name or ID"), &cli.IntFlag{Name: "page", Value: 1}, &cli.IntFlag{Name: "page-size", Value: 20})
	add("get", "Show a task and its next five scheduled times")
	add("create", "Create a task", append(edit(true), function(), boolOption("disabled", "Start disabled"), flag("request-id", "Reuse the original creation ID"))...)
	add("update", "Edit a task", edit(false)...)
	binding := function()
	binding.Required = true
	add("bind", "Bind or change the target function", binding, flag("path", "Replace the POST path"))
	add("unbind", "Detach the function and keep the schedule")
	add("enable", "Enable scheduled calls")
	add("disable", "Disable scheduled calls")
	add("trigger", "Invoke now and wait for the result")
	add("executions", "Read execution records (last 24h by default)", flag("since", "Relative duration such as 2h"), flag("start", "RFC3339 start"), flag("end", "RFC3339 end"), flag("status", "succeeded or failed"), &cli.IntFlag{Name: "limit", Usage: "Page size"}, flag("cursor", "Continue from the previous page"))
	add("delete", "Delete a task", boolOption("yes", "Skip confirmation"))
	return group
}

func cronRequest(ctx context.Context, cmd *cli.Command, c *functions.Client, input io.Reader, diagnostics io.Writer) (apppublish.Result, error) {
	var empty apppublish.Result
	method, path := "GET", cronTasks
	if cmd.NArg() > 0 {
		id, err := resolveCron(ctx, c, cmd.Args().First())
		if err != nil {
			return empty, err
		}
		path += "/" + url.PathEscape(id)
	}
	var body any
	var functionID string
	if cmd.IsSet("function") {
		fn, err := c.Resolve(ctx, cmd.String("function"))
		if err != nil {
			return empty, err
		}
		functionID = fn.ID
	}
	q := url.Values{}
	switch cmd.Name {
	case "list":
		q.Set("page", strconv.Itoa(cmd.Int("page")))
		q.Set("page_size", strconv.Itoa(cmd.Int("page-size")))
		if cmd.IsSet("search") {
			q.Set("search", cmd.String("search"))
		}
		if functionID != "" {
			q.Set("function_id", functionID)
		}
		switch cmd.String("status") {
		case "enabled":
			q.Set("enabled", "true")
			q.Set("unbound", "false")
		case "disabled":
			q.Set("enabled", "false")
		case "unbound":
			q.Set("unbound", "true")
		case "":
		default:
			return empty, errors.New("status must be enabled, disabled or unbound")
		}
	case "create", "update", "bind", "unbind":
		method = "PATCH"
		data := map[string]any{}
		if cmd.Name == "create" {
			method = "POST"
			key := cmd.String("request-id")
			if key == "" {
				var err error
				key, err = authclient.NewIdempotencyKey()
				if err != nil {
					return empty, err
				}
			}
			data["request_id"] = key
			data["enabled"] = !cmd.Bool("disabled")
			fmt.Fprintln(diagnostics, "Creation request:", safeDisplay(key))
		}
		for _, key := range []string{"name", "description", "schedule", "timezone", "path"} {
			if cmd.IsSet(key) || cmd.Name == "create" {
				dest := key
				if key == "path" {
					dest = "http_path"
				}
				data[dest] = cmd.String(key)
			}
		}
		if cmd.IsSet("timeout-ms") {
			data["timeout_ms"] = cmd.Int("timeout-ms")
		}
		if functionID != "" || cmd.Name == "unbind" {
			data["function_id"] = functionID
		}
		if len(data) == 0 {
			return empty, errors.New("specify a field to update")
		}
		body = data
	case "enable", "disable":
		method = "POST"
		path += "/enabled"
		body = map[string]bool{"enabled": cmd.Name == "enable"}
	case "trigger":
		method = "POST"
		path += "/trigger"
	case "executions":
		path += "/executions"
		for _, key := range []string{"start", "end", "status", "cursor"} {
			if cmd.IsSet(key) {
				q.Set(key, cmd.String(key))
			}
		}
		if cmd.IsSet("limit") {
			q.Set("limit", strconv.Itoa(cmd.Int("limit")))
		}
		if cmd.IsSet("since") {
			if q.Has("start") || q.Has("cursor") {
				return empty, errors.New("use --since without --start or --cursor")
			}
			duration, err := time.ParseDuration(cmd.String("since"))
			if err != nil || duration <= 0 {
				return empty, errors.New("expected a positive --since duration such as 2h")
			}
			end := time.Now().UTC()
			if q.Has("end") {
				end, err = time.Parse(time.RFC3339Nano, q.Get("end"))
				if err != nil {
					return empty, err
				}
			}
			q.Set("start", end.Add(-duration).Format(time.RFC3339Nano))
			q.Set("end", end.Format(time.RFC3339Nano))
		}
	case "delete":
		if !cmd.Bool("yes") {
			if cmd.Bool("json") || !isTerminal(input) {
				return empty, errors.New("deletion requires terminal confirmation or --yes")
			}
			fmt.Fprintf(diagnostics, "Delete scheduled task %q? [y/N] ", safeDisplay(cmd.Args().First()))
			accepted, err := readDeleteConfirmation(ctx, input.(*os.File))
			if err != nil {
				return empty, err
			}
			if !accepted {
				return apppublish.Result{Status: "cancelled"}, nil
			}
		}
		method = "DELETE"
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var result json.RawMessage
	if err := c.Request(ctx, method, path, body, &result); err != nil {
		return empty, err
	}
	return apppublish.Success(result), nil
}
