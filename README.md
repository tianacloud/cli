# Tiana CLI

Use `tiana` to sign in, manage SQLite and Git instances, run SQL, and connect
native clients to Tiana Endpoints.

Root help groups `web`, `sqlite` and `git` under `Products`. Use `tiana web`
for application listing, deletion, preview, creation, publication and status. Deployment
selection uses `TIANA_API_ORIGIN` when set, otherwise `https://console.tianacloud.com`.
The former command and origin-variable names are not compatibility aliases.

The `web` commands use the Web project `id` returned by `/api/v1/web-projects`. Hosted Web
URLs are `/web/<id>/` and Console details are `/console/web/<id>`.
Hosted URLs have a trailing slash and serve the sole current content. There is
no Web product version selector or versioned URL. Existing Web IDs retain their values.

- [Build and install](#build-and-install)
- [Configure and sign in](#configure-and-sign-in)
- [Application delivery and npm packaging](docs/application-delivery.md)
- [Manage instances](#manage-instances)
- [Manage SQLite branches](#manage-sqlite-branches)
- [Run SQL](#run-sql)
- [Clone, fetch and push Git repositories](#clone-fetch-and-push-git-repositories)
- [Connect with Turso](#connect-with-turso)
- [Credentials and environment](#credentials-and-environment)
- [Troubleshooting](#troubleshooting)

## Build and install

Install with Node.js 20 or later:

```sh
npm install -g @tianacloud/cli@latest --include=optional
tiana version
```

npm installs the matching native executable from an exact-version platform package.
Targets are macOS x64/arm64, Linux x64/arm64/riscv64 and Windows x64/arm64.
The main package provides `tiana` and `git-remote-tiana` launchers; installation
with `--ignore-scripts` also works. Include optional dependencies when installing.

To check updates for the CLI and the currently loaded Skills:

```sh
tiana version check --skills-version VERSION --json
```

Checks share local state across Agents and accounts using the same CLI directory. Each package is checked at
most once per 24 hours, including failed attempts; automatic reminders share one
24-hour allowance. Ordinary terminal commands use cached results and refresh in
a short background process. JSON and native protocol calls remain quiet. Confirm
before upgrading; `npm install -g @tianacloud/cli@latest --include=optional`
updates the CLI, and the Skills installer updates the chosen Agent directory.

To start from a current Web template:

```sh
tiana web list-template --json
tiana web list-template --q 记账 --sort quality --limit 10 --json
tiana web init-template TEMPLATE_ID --dir ./my-ledger --json
```

Read `metadata.json` and the generated README, replace every declared placeholder,
initialize SQLite from the optional schema/seeds, then build and publish. Listing
reads one current catalog page using the MGR default size each time. Use `--after` with the
returned `next_cursor` to request another page; listing does not auto-paginate.
Initializing creates the new directory.

For source builds, use Go 1.25 or later, Git, and access to the repository's Go
dependencies. A Go build includes the SQLite shell, Git transport and connect
helper. The following source-install commands are for macOS/Linux; use the npm
installer on Windows to install both command shims.

See [release instructions](docs/cli-release.md) for one-command publishing.

```sh
git clone https://github.com/tianacloud/cli.git
cd cli
GOWORK=off go build -mod=readonly -o bin/tiana ./cmd/tiana

mkdir -p "$HOME/.local/bin"
install -m 0755 bin/tiana "$HOME/.local/bin/tiana"
install -m 0755 scripts/git-remote-tiana "$HOME/.local/bin/git-remote-tiana"
export PATH="$HOME/.local/bin:$PATH"

tiana version
tiana --help
```

Keep `git-remote-tiana` beside `tiana` so native Git can find the transport.
Add the PATH setting to your shell configuration to keep it across sessions.
The built-in SQLite shell needs no separate SQLite or Turso executable;
`connect -- turso ...` requires Turso to be installed separately.

If downloading the Tiana SDK dependencies requires GitHub authentication, first
configure GitHub SSH access, then build in a subshell:

```sh
(
  export GOWORK=off
  export GOPRIVATE=github.com/tianacloud/sdk-go,github.com/tianacloud/sdk-go-sqlite
  export GONOPROXY="$GOPRIVATE" GONOSUMDB="$GOPRIVATE"
  export GIT_CONFIG_COUNT=1
  export GIT_CONFIG_KEY_0='url.git@github.com:.insteadOf'
  export GIT_CONFIG_VALUE_0='https://github.com/'
  go mod download
  go mod verify
  go build -mod=readonly -o bin/tiana ./cmd/tiana
)
```

## Configure and sign in

The default is online. Install the CLI, then sign in:

```sh
tiana login
tiana status
```

To use another deployment, set `TIANA_API_ORIGIN` to its management origin in
the process environment. The CLI and native Git helper inherit that origin. When
a user selects an origin in an Agent task, pass it to every CLI and Git subprocess;
separate shell calls do not retain an earlier export. Example addresses below are
placeholders.
The CLI has no management configuration-file option. Connection parameters
after `connect --` belong to the native client and are passed through unchanged.

`login --from CHANNEL` selects the first-registration channel. An explicit flag
(including `--from ""` to clear it) overrides `TIANA_FROM`; otherwise the CLI
uses that environment variable when present (including empty), then the build
default. Generic builds use `cli`. Distributors inject
`github.com/tianacloud/cli/internal/buildconfig.DefaultAcquisitionSource` with
`go build -ldflags -X`. `version --json` reports it as
`data.default_acquisition_source` independently of the environment, so an updater
can select and verify the matching distribution. New transactions accept 1–64 ASCII letters,
digits, `_` or `-`, without trimming or changing case. Reused pending logins and
`login --resume` retain the original transaction's source. The browser carries it
to the existing registration flow; signing in to an existing account preserves
its original registration source.

`login` prints a URL, attempts to open the default browser, and waits for browser
approval and credential persistence before exiting successfully. Use `--no-open`
over SSH or when a connector opens the printed URL. Browser launch failure leaves
the same URL available for manual approval and does not restart authorization.
`login --json` also waits; its URL and progress go to stderr and stdout contains
only the final `status/data/error` result, with `data.logged_in=true` on success.
`--no-open` also applies to JSON login. Cancellation exits 130; JSON login uses
the existing `AUTH_DENIED` / `AUTH_EXPIRED` errors (exit 5), without changing the
plain login or split login exit codes.

`status` shows account details, the current space and role, and data credential
synchronization status. Compute, storage, instance and public network quota each
show usage, limits, a percentage and a 20-cell progress bar:

```text
RESOURCE         USED        LIMIT       USAGE  PROGRESS
Compute          2500        10000       25.0%  [█████░░░░░░░░░░░░░░░]
Storage (bytes)  1000000000  2000000000   50.0%  [██████████░░░░░░░░░░]
Instances        2           3           66.7%  [█████████████░░░░░░░]
Public network (bytes)  25    100         25.0%  [█████░░░░░░░░░░░░░░░]
```

Free spaces receive compute and public network allowances weekly, in four
180-hour periods per 30-day cycle. The monthly compute total is informational.
Member spaces use their subscription period. Compute progress excludes usage
paid from permanent packs. Both progress figures include any allowance carried
into the first weekly period. The JSON totals keep measured usage separate from
the opening amounts. A full compute bar can still leave pack credits available.

Percentages are shown to one decimal place. Over-quota usage keeps its actual
percentage while the bar stays full. Very small usage appears as `<0.1%`;
values just below/above the limit use `>99.9%`/`>100.0%` to avoid rounding away
that distinction. Missing usage appears as `unknown`. A zero limit remains `0`
with `n/a` percentage; unknown or undefined percentages show `-` for the bar.
`status --json` includes file storage and file compute as parts of the
corresponding totals, and upload reservations separately. General blockage and public network blockage are separate statuses; retrieved blockage
itself is a successful query. If login, space information or quota is unavailable,
the command exits nonzero.

When a space is blocked, `status --json` includes `data.quota.message` and
`data.quota.usage_url`. Open [Usage](https://console.tianacloud.com/console/usage)
in the resource's space to check the remaining compute and the next reset.
If compute is exhausted, add compute or wait for the reset. If storage is also
over its limit, free up storage.

On a quota refusal, commands bound to a space can check its usage once to
explain the error. Direct Endpoint and native Git connections report the quota
refusal without looking up a separate account. If the cause is unclear,
check Usage in the owning space before retrying.

Connectors that only need a local credential check can use:

```sh
tiana status --auth-only --json
```

This checks the selected origin's saved access-token expiry without network I/O,
token refresh, quota lookup or local writes. Valid unexpired local credentials
return `data.logged_in=true`; missing or expired credentials return false. Both
are successful checks (exit 0). Read/corruption errors return a failed result and
nonzero exit, without a guessed login state. This does not verify server revocation;
an expired access token returns false even if its refresh token may still work.
Use ordinary `status` for remote account verification, refresh and quota.
Match `"logged_in"\s*:\s*true\b` together with exit 0, not a bare state substring.
WorkBuddy continues to use `login --no-open`, ordinary `status` and `Quota period:`.

For a chat agent, start without blocking and resume after browser approval:

```sh
tiana login --start --no-open --json
tiana login --resume --json
```

Pending authorization exits 3 and returns `data.pending_auth=true` and `data.verification_uri`. Show that link
to the user; a successful resume persists the account session and returns
`data.logged_in=true`. An unfinished exchange is never automatically replayed.
`logout` also removes this origin's unfinished login state. Missing pending authorization returns `NO_PENDING_AUTH` (exit 1) with `pending_auth=false`; it does not establish that the account is signed out. Unverified login/pending states are omitted. Local state failures return `LOCAL_STATE_UNAVAILABLE` with safe path/cause and an action; expired and declined authorization return `AUTH_EXPIRED` / `AUTH_DENIED`. Do not repeat start for a filesystem error. Use `status --json` to verify the account independently.

For a deployment with a private CA:

```sh
export TIANA_CA_FILE=/path/to/root-ca.pem
tiana login

# Override the CA for a single command:
tiana --ca-file /path/to/root-ca.pem sqlite list
```

Management origins use HTTPS. Explicit environment configuration also permits
HTTP on loopback for local development.
TLS verifies certificates and hostnames. `--ca-file` takes precedence over
`TIANA_CA_FILE`. Without an override, online uses system roots; selecting the
staging Console adds `internal/clientconfig/staging-root.crt` to system trust.
The same invocation trust reaches management, Git, SQLite, Web and native helpers.
Put global options before the subcommand, especially when using `connect`.

### QwenWork connector entrypoint

The QwenWork desktop package supplies a native `tiana` entrypoint alongside
`libexec/tiana` (both `.exe` on Windows). The packaging script compiles the
source default into that core. The entrypoint inherits the environment and
forwards business commands to the bundled core. `auth init` performs blocking browser login;
`auth show --status` checks/refreshes account authentication without quota;
`auth logout` clears the account; `identity whoami` returns nonsecret identity.
Ordinary unauthenticated status exits 0 with `{"status":"unauthorized"}`;
operational errors exit nonzero with JSON `code`/`message` on stderr.
`--version` reads the connector manifest version; `version` reports the core CLI
version. Update the connector as a unit and continue using its entrypoint.
The native npm packages for Windows x64 and both macOS architectures include
`tiana-qwenwork` for the connector packager; the ordinary npm command stays `tiana`.

### Outbound proxies

All CLI network channels use the same invocation-scoped environment proxy
settings, including management/login, Web publication/status, SQLite, Git,
connect, file/template transfers and update checks:

```sh
export ALL_PROXY=socks5h://127.0.0.1:1080
export NO_PROXY=localhost,127.0.0.1,::1
tiana status
```

`HTTP_PROXY` and `HTTPS_PROXY` override `ALL_PROXY` for their respective target
URL schemes. Lowercase variants are accepted; the first nonempty uppercase
value wins. HTTP_PROXY alone does not proxy HTTPS. Values may use `http://`,
`https://`, `socks5://` or `socks5h://`; an HTTPS_PROXY value may point to an HTTP
or SOCKS proxy. Missing ports use 80, 443 or 1080 respectively. Both SOCKS
spellings send the target hostname to the proxy for DNS resolution. SOCKS5
supports TCP with no authentication or URL username/password authentication.

NO_PROXY and logical loopback targets bypass proxies. An explicit physical
loopback Gateway override also connects directly; the proxy's own address being
loopback does not bypass it. Other NO_PROXY matches use the logical target.
Invalid nonempty proxy configuration fails before network writes, and proxy
failure never falls back to direct or replays a write. No proxy settings are
saved with accounts, pending commands or publication receipts.

Target TLS identity and certificate verification remain enabled. HTTPS proxy
certificates are also verified; the invocation's CA settings apply to proxy
trust. With `connect -- turso ...`, Turso connects only to the local Go helper;
the helper receives proxy settings and performs the remote connection. Turso
does not inherit proxy routing variables or proxy credentials. Browser traffic
uses the browser's own configuration. PAC, WPAD, GUI proxy discovery, SOCKS4,
UDP and interactive/system proxy authentication are unsupported.

Sign out with:

```sh
tiana logout
```

## Spaces

```sh
tiana space list
tiana space show
tiana space create "Project space"
tiana space switch SPACE_ID
tiana space rename "New name"
tiana space leave SPACE_ID --force

tiana space member list
tiana space member set-admin USER_ID
tiana space member remove USER_ID --force

tiana space invitation invite USER_ID [USER_ID...]
tiana space invitation list
tiana space invitation preview INVITATION_ID
tiana space invitation accept INVITATION_ID
```

All space commands accept `--json` and use the management result envelope.
Lists fetch all pages in the selected account or space. Space IDs select switch
and leave targets; names may repeat. Member operations and rename act on the
current space, using the revision read before the change. Conflicts require
inspection before another attempt. Roles and available operations are decided
by the service.

Creating a space and accepting an invitation preserve the current login space;
use `space switch` to enter it. Creation prints its request ID before sending.
If the result is uncertain, repeat the exact name with `--request-id ORIGINAL_ID`.

Switch succeeds once the returned credentials are saved to the existing account
file for the selected origin. `pending` data credential synchronization does not
prevent management commands; check `status` later for synchronization progress.
If the switch response is lost or saving fails, sign in again. Commands running
during a switch can fail authentication; retry after switching finishes.

`invitation invite` removes duplicate user IDs, processes users in order and
returns a result per user. It automatically resends existing unaccepted invitations,
which creates a new system message. Known failures and unknown outcomes retain
other users' results; authentication failure or cancellation stops the remaining
requests and marks them `not_executed`. Inspect the invitation/member lists after
an uncertain result; another explicit invite is a new send operation.

`invitation list` shows unaccepted invitations sent by the current space. Give the
returned invitation ID to the recipient for preview and acceptance. Acceptance
returns the joined space ID for an explicit switch.

Leaving the current space signs out this origin; leaving another space preserves
the current login. Leaving and removing members prompt on a terminal and require
`--force` for JSON or noninteractive use. A space owner cannot leave their space.

## Manage instances

### Create, list and inspect

```sh
tiana sqlite create my-db -m "Application database" -w
tiana sqlite list
tiana sqlite show my-db
tiana sqlite show my-db --url

tiana git create my-repo --message "Application source repository" --wait
tiana git list
tiana git show my-repo
tiana git show my-repo --url
```

`create NAME` requires a nonempty name. Each product selects its own engine.
Use `-m TEXT` / `--message TEXT` to add an instance description. Quote text that
contains spaces; UTF-8 text up to 2048 bytes is accepted, including newlines.
The description is optional and can be combined with `-w` / `--wait`.
Both products accept `create NAME --json`: stdout contains one result with
`status`, `data.instance_id`, optional `data.job_id` / `data.operation_id`, and
`error`. Status is `accepted` by default, or `succeeded` after `--wait` confirms
creation. Progress and diagnostics go to stderr. Changing `--json` or `--wait`
does not change a pending creation's request identity.
Other instance commands accept an instance ID or an exact name; use the ID when
names are ambiguous. An `ep-...` Endpoint ID is not an instance ID.

`list` automatically fetches all pages and displays every instance of that product,
including in a terminal, without prompting.
The `MESSAGE` column displays the instance description; no engine column is shown.
`web list` also displays all applications without prompting; `--json` retains its
structured output. For a single 20-item page, use `tiana web list --page 1 --json`.
Its data includes `page`, `page_size`, `total`, `total_pages` and `items`; zero totals
are omitted. Increment `--page` only when another page is needed. With `--page`,
`--search TEXT` filters names or instance IDs on the server before pagination.
No `--page` preserves the original all-page behavior. `show --url` prints only the connection URL.
Connection metadata must be available before this URL can be used.

### Wait for creation

Without `-w` / `--wait`, creation returns after the server accepts the request.
The output includes the instance and its job and/or operation ID.
With `--wait`, the CLI polls every second and returns success only after the
instance is active. Failure or a query error returns a nonzero exit status.
There is no overall waiting timeout. Ctrl-C exits 130 and stops local waiting;
it does not cancel server-side creation.

An interrupted or uncertain instance creation retains a local pending record.
Repeat the same command with the same name, description options, account and management origin to
continue it; `-w` and `--wait` are interchangeable. A saved receipt avoids a new
creation request. Once a command has completed and cleared its pending record,
running `create` again starts a new request. Do not delete an unresolved pending
record to bypass it.

While a mutating command is waiting, other mutations using the same local pending
file are blocked. Read-only `list` and `show` remain available.

### Delete

```sh
tiana sqlite delete my-db -w
tiana git delete my-repo --wait

# Non-interactive deletion: skip confirmation and wait for completion.
tiana sqlite delete INSTANCE_ID -f -w
tiana git delete INSTANCE_ID --force --wait
```

Deletion removes the entire instance, including its branches and data. By
default, the CLI prompts in a terminal; enter `y` or `yes` to confirm. Empty input,
EOF or a negative answer cancels without submitting deletion. Scripts must use
`-f` / `--force`; this skips confirmation but not authorization or target checks.

Without `--wait`, success means deletion was accepted. With it, the CLI polls the
accepted deletion operation every second until success or failure. Ctrl-C only
stops waiting. If the outcome is unknown, inspect the result before retrying with
the original instance ID. The CLI does not automatically repeat deletion.

`list` and `show` display `DELETING` while deletion is pending. `DELETED` entries
can remain visible while returned by the server. Deletion success does not promise
that independent storage reclamation has finished.

## Manage SQLite branches

```sh
tiana sqlite branch list my-db
tiana sqlite branch list my-db --search preview
tiana sqlite branch list my-db --after BRANCH_CURSOR

tiana sqlite branch create my-db preview -w
tiana sqlite branch create my-db preview-child --parent preview --wait
tiana sqlite branch create my-db review -m "Review environment" --ttl 86400 -w
tiana sqlite branch create my-db historical --timestamp 1790000000 --wait

tiana sqlite show my-db --branch preview --url
tiana sqlite shell my-db --branch preview

tiana sqlite branch delete my-db preview -w
tiana sqlite branch delete INSTANCE_ID BRANCH_ID --by-id -f --wait
```

`branch list` automatically reads all matching pages and prints one complete table.
`--after` optionally selects the starting cursor; subsequent pages are read automatically.
Its `MESSAGE` column displays the branch description.
`--search` filters names by substring. Creation, deletion and `--branch` selection
use exact names.

Creation forks the default branch unless `--parent NAME` selects another source.
The default branch has the immutable ID `main`, even if its name changes.
The server assigns the new branch ID.

- `-m` / `--message TEXT` sets the branch description (UTF-8, at most 2048 bytes).
- `--ttl SECONDS` sets the lifetime after creation succeeds, from 1 to 2592000
  seconds (30 days). Omit it for no automatic expiry; zero is invalid.
- `-ts` / `--timestamp UNIX_SECONDS` forks the selected parent's data at that
  exact unsigned Unix second. Omit it for the latest data. An unavailable
  historical time fails creation; it never falls back to the latest data.

These options can be combined with `--parent` and `--wait`. Historical creation
requires retained history for the selected parent. Branch descriptions and historical
creation require matching server support; upgrade the server before using these
options, because older servers may ignore unsupported request fields.

Both `branch create` and `branch delete` return after acceptance by default.
Add `-w` / `--wait` to poll the original operation every second until success or
failure. Ctrl-C stops waiting without cancelling the operation. A missing
operation or failed query is an error, not proof of completion.

Branch creation has no local receipt-resume mechanism. After interruption or an
uncertain result, inspect the branch list and the reported operation before
issuing another create. For an uncertain deletion, retry only after inspection,
using the original instance and branch IDs with `--by-id`.

Branch deletion requires confirmation unless `-f` is set. The default branch and
protected branches cannot be deleted. Waiting for deletion does not wait for
independent storage reclamation tasks.

## Run SQL

### Interactive shell, statements and scripts

```sh
tiana sqlite shell my-db
tiana sqlite shell my-db --branch preview
tiana sqlite shell my-db -e 'SELECT 1' --format json
tiana sqlite shell my-db -f migration.sql
printf 'SELECT 1;\n' | tiana sqlite shell my-db
```

Instance mode requires account login to resolve instance and branch metadata.
Connection credentials are described [below](#credentials-and-environment).

Use `-e` / `--execute` for one non-transaction-control statement, or `-f` / `--file`
for a SQL script. These options are mutually exclusive. Without either, the shell
reads interactive input or piped stdin.

Interactive commands:

| Command | Action |
| --- | --- |
| `.help` | Show shell help. |
| `.tables` | List tables. |
| `.schema` | Show schema. |
| `.mode FORMAT` | Choose table, json, ndjson or csv output. |
| `.read PATH` | Read SQL from a literal path, without shell expansion. |
| `.quit` | Exit the shell. |

Terminate multiline SQL with a semicolon. Arrow keys edit and recall input;
history remains in memory for the current process. Ctrl-C while editing clears
pending input; Ctrl-D on an empty prompt exits.

### Output and timeouts

```sh
tiana sqlite shell my-db -e 'SELECT 1' --format csv
tiana sqlite shell my-db -f query.sql --format ndjson --output results.ndjson
tiana sqlite shell my-db -e 'SELECT 1' --timeout 60000
```

| Option | Meaning |
| --- | --- |
| `--format table\|json\|ndjson\|csv` | Output format; default: table. |
| `--output PATH` | Create a private result file; the path must not already exist. |
| `--timeout MS` | Per-request timeout; default: 30000, range: 1–3600000. |

Results go to stdout; prompts and diagnostics go to stderr. Table output is
limited to 1,000 rows. JSON preserves column order, duplicate column names and
typed values; integer and row-count values are strings. NDJSON emits `columns`,
`row` and `statement_end` records. A failed output file may contain partial results.
Always check the exit status.

### Connect directly to an Endpoint

```sh
tiana sqlite shell --endpoint https://ep-00000000000000000000000000.db.example.test:9443
tiana sqlite shell --endpoint ep-00000000000000000000000000.db.example.test \
  -e 'SELECT 1' --format json
```

Use the canonical Endpoint URL or hostname supplied by your deployment.
`--endpoint` accepts an HTTPS URL with an empty/root path, or a hostname with an
optional port; the default port is 443. It cannot be combined with an instance
argument or `--branch`, because the Endpoint already selects the branch.
IP addresses, aliases, bare Endpoint IDs, URL credentials, queries and fragments
are not accepted.

Direct mode skips MGR metadata lookup. It can use an explicit connection token
without account login; otherwise it uses the configured account access token.
The same SQL, format, output and timeout options apply.

### Transactions and failure handling

Use the interactive shell or a script for `BEGIN`, `COMMIT`, `ROLLBACK` and
savepoints. A session keeps statements on one connection. If it exits with a
known open transaction, the CLI attempts rollback and returns a nonzero status.

Scripts are scanned for complete lexical boundaries and resource limits before
execution, then sent unchanged one statement at a time. SQL grammar and schema
validation belong to the server. Execution stops at the first failure; earlier
autocommitted statements can remain committed, including when a later statement
has a syntax error. Scripts are not automatically atomic; use explicit
transactions when rollback is required.

The CLI supports native function/module syntax, including aggregate argument
ORDER BY, bracket-quoted identifiers, numeric separators and vec0 dimensions.
It preserves explicit command restrictions: VACUUM, ATTACH and DETACH are rejected,
including EXPLAIN forms. SQL input is limited to 8 MiB, scripts to 10,000 statements
and parenthesis nesting to 128 levels. Each encoded request is bounded before any
script statement executes. Quotes/comments and CREATE TRIGGER bodies remain
indivisible; an incomplete final buffer is an input error.

In an interactive terminal, syntax and SQL errors return to the prompt. A failed
multi-statement input or `.read` stops at the first unrecovered error; earlier
statements may have committed. The prompt shows `tx=on`, `tx=off`, or `tx=?`
according to the last confirmed transaction state. Correcting an input error
keeps an existing transaction open.

If an idle session expires outside a transaction and the server confirms that
the current statement was not executed (`BATON_INVALID`), the shell prints:

```text
Connection lost. Reconnecting...
Connected. Session state has been reset (temporary tables and connection settings are not restored).
```

It opens a new session to the same endpoint and retries that statement once,
within the original command timeout. A new session does not restore temporary
tables, connection settings or transactions. No keepalive prevents idle expiry.

A lost transaction or an unknown result stops the current input and leaves the
shell open. The next SQL input opens a new session automatically. A lost response,
including a lost `COMMIT` response, can mean the write already committed: inspect
the database before rerunning it. Ctrl-C or a closed connection does not prove
remote cancellation or rollback. Failed reconnects also return to the prompt.

These recovery rules apply only to interactive terminals. `-e`, `-f`, pipes and
`--non-interactive` stop on errors with the exit codes below and do not reconnect.
Interactive errors already displayed do not make a later normal `.quit` fail;
active-transaction cleanup, terminal I/O failures and process cancellation retain
their exit behavior.

| SQL exit code | Meaning |
| --- | --- |
| 0 | Success. |
| 1 | Management initialization or instance resolution failure. |
| 2 | Invalid arguments or input. |
| 3 | Connection or authentication rejection. |
| 4 | SQL failure or rollback of an uncommitted transaction. |
| 5 | Outcome unknown. |
| 6 | Output failure. |
| 130 | Interrupted. |

## Clone, fetch and push Git repositories

After [installing the launcher](#build-and-install) and signing in:

```sh
tiana git create my-repo -w
tiana git show my-repo --url

git clone "$(tiana git show my-repo --url)" my-repo
cd my-repo
git fetch origin
git push origin HEAD
```

The connection URL has the form `tiana://ENDPOINT[:PORT]/repo.git`. Use the URL
from `show --url`; the default port is 443. Native Git invokes `git-remote-tiana`,
which must be installed beside `tiana` on PATH. There is no need to invoke
`tiana git remote-helper` manually.

Git uses the same connection credential selection as SQLite. Set `TIANA_CA_FILE`
when the deployment CA is not in the system trust store. An interrupted push can
have an unknown outcome; inspect the remote before retrying.

## Connect with Turso

With Turso installed, use `connect` to run its shell through Tiana:

```sh
tiana connect --allow-unisolated-loopback -- \
  turso db shell https://ep-00000000000000000000000000.db.example.test

tiana --ca-file /path/to/root-ca.pem connect --allow-unisolated-loopback -- \
  turso db shell https://ep-00000000000000000000000000.db.example.test:9443 'SELECT 1'
```

Put Tiana options before `--`, followed by `turso db shell HTTPS_ENDPOINT [SQL]`.
Use exactly one canonical Endpoint URL with no credentials, path (including a
trailing `/`), query or fragment. Turso Cloud database names and instance/location/proxy selectors
are not supported by this adapter.

The built-in helper uses a local loopback listener. `--allow-unisolated-loopback`
explicitly accepts that other local processes may reach that listener and is
required for non-interactive use. The native client's arguments and stdin remain
its own. Tiana does not prompt for a token or consume SQL stdin for authentication.
A transport error is not automatically replayed, and native exit status is preserved.

## Credentials and environment

### Instance tokens for backend services

Create a data credential for one instance, covering its branch Endpoints:

```sh
tiana token create SQLITE_INSTANCE_ID --name "Orders backend" --json
```

Account login is required. `INSTANCE` accepts an ID or exact name. The default
expiry is never (`-1`); use `--expires-at UNIX_SECONDS` for an expiry. The JSON
receipt contains `data.instance_id`, `data.token_id`, `data.token`, `data.expires_at`
and `data.request_id`. Capture stdout in a private file outside the source tree:
plaintext is delivered once. `--request-id` supplies an explicit request identity.
An unknown outcome or missing plaintext exits nonzero; inspect the instance's
tokens in Console before issuing a replacement. Repeating creation cannot recover
the original plaintext.

For a Function accessing SQLite, obtain `data.connection.hostname` from
`tiana sqlite show SQLITE_INSTANCE_ID --json`, write the issued token with
`tiana secrets set KEY --stdin`, and configure Function parameters with a plain
`SQLITE_ENDPOINT` and a secret `SQLITE_TOKEN` referring to KEY. Extract only
`data.token` into the secret command's stdin, without adding a newline. Preserve
existing Function parameters when calling `function parameters set`.
The Go SDK's Endpoint is a hostname. Inside a Function, keep the SDK's default
logical port 443; the platform proxy selects the Gateway's internal destination.
Verify the Function with an actual SQL request after publication.

### Connection credentials

Management commands use account login. SQLite shell, Git transport and `connect`
select their connection credential in this order:

1. `TIANA_TOKEN` or `TIANA_TOKEN_FILE`, if explicitly set. Set only one.
2. The unexpired access token in `credentials.json` for the configured management origin.
3. If neither provides a credential, fail and ask you to run `tiana login`.

Invalid or empty explicit credentials fail without falling back. Connection setup
does not refresh an expired account session or open a login prompt. Instance-mode
SQLite shell still requires account login for metadata lookup, even with an
explicit connection token.

To use account login for connections:

```sh
unset TIANA_TOKEN TIANA_TOKEN_FILE
export TIANA_API_ORIGIN=https://console.example.test
tiana login
```

To use an existing token file for connections:

```sh
unset TIANA_TOKEN
chmod 600 /path/to/connection-token
export TIANA_TOKEN_FILE=/path/to/connection-token
```

A token file must be a regular file, not a symlink, and contain at most
512 credential bytes with an optional trailing newline.

The CLI stores `credentials.json`, pending logins and commands, publication
receipts, update checks and their locks in one directory. It uses the first
applicable entry below.

1. `TIANA_CLI_HOME` directly, when present. Supply an absolute directory.
   An empty or relative value fails. The CLI ignores `TIANA_PENDING_COMMAND_FILE`
   and never checks another profile for credentials or interrupted commands.
2. `$XDG_CONFIG_HOME/tiana` when XDG_CONFIG_HOME is nonempty.
3. `~/.config/tiana` otherwise.

To keep a separate login, set the same environment for the CLI and native Git.
A new profile starts signed out. Switching directories leaves existing files in
place. Return to the original directory to recover an interrupted operation.

```sh
export TIANA_CLI_HOME="$HOME/.config/tiana-work"
tiana login
tiana space list
```

Launchers can check for `data.cli_home == true` in a successful
`tiana version --json` response. Older binaries without this capability
continue using the shared default. Changing `HOME` is unnecessary.

For a session bound to one space, set `TIANA_EXPECTED_TENANT_ID` to its ID.
Resource commands check the saved account before use, including after refresh.
A mismatch blocks access. Use `tiana status`, `tiana space show` or
`tiana space list` to inspect the login. You can sign in, sign out or switch to
the bound space. Unset `TIANA_TOKEN` and `TIANA_TOKEN_FILE` for these sessions
because their space cannot be verified locally. This prevents accidental
misrouting by cooperating callers. Server authorization remains authoritative.

Individual account credential-file overrides are unsupported. File access follows the current process’s filesystem permissions.
Linux/macOS requests mode 0600 for new files and 0700 for new directories;
existing state uses the permissions supplied by the filesystem.
Windows files and directories inherit the parent directory’s permissions.

When `TIANA_API_ORIGIN` is unset, the CLI always selects online, including when
only staging credentials are saved. Credentials and unfinished login state are
selected by origin. Pending instance-creation recovery files and their locks are
also scoped by origin, so an unfinished staging command does not block online.
An explicitly empty origin variable is an error.

| Environment variable | Purpose |
| --- | --- |
| `TIANA_API_ORIGIN` | Management origin for login, resource commands and account selection. |
| `TIANA_CA_FILE` | Deployment CA PEM; overridden by global `--ca-file`. |
| `TIANA_TOKEN` | Explicit connection credential; mutually exclusive with `TIANA_TOKEN_FILE`. |
| `TIANA_TOKEN_FILE` | Path to an explicit connection credential file. |
| `TIANA_CLI_HOME` | Absolute directory containing the selected CLI profile. |
| `TIANA_EXPECTED_TENANT_ID` | Require this space for resource commands. |
| `TIANA_PENDING_COMMAND_FILE` | Override the instance-creation recovery file path when TIANA_CLI_HOME is unset. |
| `XDG_CONFIG_HOME` | Base directory for account configuration. |

## Structured management output

SQLite/Git `list`, `show`, `delete`, SQLite `branch list/create/delete`, and top-level `status/logout/version` accept `--json`. These results use `status/data/error`; stdout contains one result and diagnostics go to stderr. JSON management never opens browser login. All matching list pages are returned in `data.items`, including an empty array. Instance detail includes the selected `branch` when applicable. `--url` and `--json` are mutually exclusive.

New instance detail/list `current_job_id`, revision, quota quantities and millisecond timestamps preserve decimal-string precision. Existing create JSON keeps its original `job_id` number contract; use a lossless JSON parser for it. Default mutation output means `accepted`, waiting success means `succeeded`. A confirmed operation failure is `failed`; uncertain mutation/observation returns `unknown` and retains immutable targets and receipt IDs. Unknown outcomes exit 4; cancellation exits 130 and does not cancel server work. JSON deletion requires explicit `--force`.

`status --json` returns verified `logged_in`, `user`, `space`, `quota`, `sync_status` and an optional decimal-string `job_id`. A space or quota read failure retains the verified account and available results, with the failed section set to `null`. `sqlite shell --json` is a non-interactive alias for `--format json`, preserving the SQL result contract; it conflicts with other formats. Native `connect` and Git remote-helper retain their protocol streams.

Local preview permits HTTPS scripts and images for online map SDKs, same-origin and Blob Web Workers, authenticated application `blob:` scripts, stylesheets and fonts (`script-src`, `style-src` and `font-src`, while keeping `unsafe-eval` blocked and pre-login `_tiana/authorize` routes unchanged), and WebAssembly compilation through `wasm-unsafe-eval`. Bundle `.wasm` assets with the application and load them from the preview origin. The bootstrap browser test verifies execution alongside authentication and asset loading.

`web serve --json` emits one startup result with `port`, `preview_url`, `launch_url` and `authorization`. The CLI-authorized launch URL is a short-lived capability and must not be written to ordinary logs or source; Console fallback has `launch_url:null`. Running logs stay on stderr.

When upgrading directory defaults on macOS/Windows, an unresolved command in the previous platform directory raises `LEGACY_PENDING_COMMAND` before a new mutation. Stop older CLI processes, set `TIANA_PENDING_COMMAND_FILE` to that original path and recover the original command with the same account and arguments. Unset the override after recovery. No automatic move/deletion occurs; previous publication receipts remain available in the old directory. Different old/new records must be investigated, not overwritten. Coordinate upgrades because older writers do not lock the new path.

## Troubleshooting

| Symptom | What to do |
| --- | --- |
| Explicitly empty management origin | Unset `TIANA_API_ORIGIN` for online, or set the intended origin for every command. |
| No valid login or expired access token | Run `tiana login`; check the management origin and explicit token settings. |
| TLS handshake or certificate verification failed | Check the Endpoint hostname, port and deployment CA; use `--ca-file` or `TIANA_CA_FILE`. |
| Unsafe credential file | Check actual read/write access and regular-file type; avoid symlinks. |
| Unfinished operation blocks a mutation | Resume the original instance create with the same arguments and account; do not discard an unknown-outcome record. |
| Another local mutation is running | Wait for it to finish or stop its local wait; use `list`/`show` to inspect state. |
| Instance name is ambiguous | Use the immutable instance ID from `list`. |
| Git cannot find the remote helper | Put executable `git-remote-tiana` beside `tiana` and add their directory to PATH. |
| CLI asks to unset tracing | Unset `URFAVE_CLI_TRACING` before running commands. |
| SQL outcome is unknown | Inspect the result before retrying, especially after writes or COMMIT. |

Get command-specific help:

```sh
tiana --help
tiana sqlite shell --help
tiana sqlite branch create --help
tiana git delete --help
tiana connect --help
```

## Development checks

```sh
GOWORK=off go test -mod=readonly ./...
GOWORK=off go vet -mod=readonly ./...
python3 scripts/check-public-source.py
```

See [SQLite validation](SQLITE_VALIDATION.md) for SQL test coverage and optional
integration checks.

### Request diagnostics

Set `TIANA_DIAGNOSTICS=1` to print request IDs for MGR requests, SQLite sessions
and native Git connections to stderr, including successful calls. SQL results
and Git protocol bytes stay on stdout. MGR and SQLite runtime errors include
their request identity without enabling this option. Failed commands also print
the request IDs collected during the command, including lookups that end in a
local “instance not found” message. Local errors before any network request have
no request ID. `tiana connect` prints each helper connection ID to stderr before
network I/O, so a cancelled or failed handshake still leaves a diagnostic ID.

`tiana web list` displays each application's hosted `ENDPOINT` and description
in `MESSAGE`. Web descriptions share the instance notes limit of 2048 UTF-8 bytes;
`--json` includes
`data.items[].endpoint`. Successful publication includes `endpoint` in its result
(`data.endpoint` with `--json`). The address comes from MGR's configured Site
origin and `/web/<id>/`; upload confirmation does not mean activation has finished.

Web publication uses `tiana web publish ID --dir DIST [--json]` and `tiana web status ID [--publish-id ID]`. It packages one `.tweb` with empty root `web.yaml` and `data/`, then uploads via Gateway business control using `TIANA_TOKEN` or `TIANA_TOKEN_FILE` (mutually exclusive), otherwise the selected account access token. Explicit credentials are authoritative, and invalid or rejected input never falls back to another token. Endpoint, Instance, Group and Space scopes are all supported when they cover the target; no local instance-token cache is read. The logged-in account still resolves space-scoped Web project metadata through MGR. MGR manages Web/instance identity, not publication. S3 upload confirmation precedes activation; retain publish ID and checksum and query status on unknown results. No automatic PUT replay or versions. Plain files are supported. `web create NAME --entry assets/app.js` sets the immutable Site entry; optional `--database-instance-id` and `--git-instance-id` set the initial project associations in MGR. There is no styles flag or tiana.app.json. Entry JS loads its CSS. Publish validates data/<entry> before uploading. `web serve ID --dir DIST` previews using saved project parameters. Entry is immutable; SQLite/Git associations support binding and unbinding through `web bindings`. source-commit and web update are retired. Web list uses generic instance pagination with engine=web; MESSAGE projects notes, and names/notes are edited through the instance PATCH API with If-Match. Deploy the matching MGR schema 34 and API changes together. Release builds require a published Go SDK pin. See [CLI release](docs/cli-release.md) for the profile support prerequisite.

Web application assets require an authenticated session for their owning space;
unauthorized reads return 404. Uploads use private OSS ACL and no object tags.
See [application delivery](docs/application-delivery.md) for the publish workflow.

A failed or unknown publication keeps the private local `.tweb` and reports its
`archive_path`; the durable receipt records the same path and checksum. A confirmed
S3 upload removes the temporary archive. After resolving an uncertain operation,
remove its retained local archive explicitly; no command replays it automatically.

## Web 模板初始化

每次创建应用时查询当前统一模板目录，列表每项包含 `template_id`、`display_name`、`description` 及 `current_version`，再按返回的 `template_id` 初始化；通过 `next_cursor` 和 `--after` 继续查询下一页：

```sh
tiana web list-template --json
tiana web list-template --q 记账 --sort quality --limit 10 --json
tiana web init-template TEMPLATE_ID --dir ./my-ledger --json
```

模板的 `quality_score` 是运营质量分，未评分时为 0。市场目录默认按安装次数排序，使用 `--sort quality` 时先按质量分降序，同分按市场安装次数、模板 ID 降序。翻页时保留原搜索与排序条件。

CLI 从当前登录环境的 MGR 取得 15 分钟下载签名，校验 ZIP 的大小与 SHA-256，原样解压到指定的新目录。读取根部 metadata.json 和 README 后，Agent 按声明的文件替换变量、初始化 SQLite，再完成 Git、构建和 Web 发布。CLI 按 `template_id` 调用；如需固定版本可传入 `--version`。

模板含外置素材时，还须按[模板素材文件](docs/template-files.md)准备当前应用的文件目录。
受限模板在 `init-template`、`init-share-template` 或 `init-unified-template` 命令中传入 `--share-code ABCD-EFGH`。分享码仅随当前模板的来源查询发送，仍沿用所选账号及空间权限。

`init-template` 和 `init-share-template` 保留 `template-files/` 原始字节；下载源码不会
创建应用或上传素材。Console 的模板安装在目标环境启用完整素材能力后由服务端复制
独立素材，两条路径都使用 `template-assets/<相对路径>`，无需改用作者的文件链接。

四个 Skills 与 CLI 使用统一更新记录。主动检查可执行：

```sh
tiana version check --skills-version <当前加载技能的版本> --json
```

普通终端命令使用缓存与后台检查，两次提醒至少间隔 24 小时。JSON、非交互调用和 Git 协议输出保持机器可读；检查失败不阻断业务命令，升级需用户确认。分发与维护流程见 [CLI release](docs/cli-release.md)。


Web status JSON adds `query_kind: current / receipt` without changing existing `state`. Current `state=running` describes the application; receipt `REMOTE_COMMITTED` / `SUCCEEDED` describes upload. Confirm serving only when running and both current checksums match the saved target SHA256. Receipt expiry remains unknown; target content may still be confirmed by current checksums. `publish_id:null` in current status is valid and is not reconstructed from identical content hashes.

### Files

Files belong to the current space and share its storage quota. Paths are
relative to that space's files directory:

```sh
tiana file list docs/
tiana file list docs/ --cursor NEXT_CURSOR
tiana file put ./report.pdf docs/report.pdf
tiana file get docs/report.pdf ./report.pdf
tiana file get-url docs/report.pdf
tiana file delete docs/report.pdf
```

For an application's installed template file, include its actual Web ID, for
example `tiana file get WEB_ID/template-assets/images/cover.webp ./cover.webp`.
Application code and its database store `template-assets/images/cover.webp`;
`context.files` supplies the application scope. See
[template material preparation and verification](docs/template-files.md).

`list` returns one directory page. `put --overwrite` explicitly deletes the
existing file before uploading; a failed replacement cannot recover that file.
`delete --force` skips the existing interactive confirmation. `--json` returns
structured results. A pending upload retains its operation and upload ID so the
same command can inspect/complete an uncertain transfer without repeating the
replacement deletion. Upload credentials expire after 30 minutes.

Downloads and `get-url` use the configured files CDN. The returned URL contains
a public scope selector, not a bearer credential: opening it requires a browser
file cookie or a valid file Authorization header. The CLI obtains its own
15-minute read grant and sends only that grant to the CDN. File bytes upload
directly to OSS; space identity is checked through the MGR account API.

`tiana web serve` exposes the same SDK as `context.files` to the mounted app.
It needs the existing WebApp ID, including for an unpublished project. The
loopback broker fixes operations to that WebApp's directory, streams downloads
using a server-side file grant and keeps them same-origin for the browser.
Uploads still go directly to OSS. File credentials are separate from database
connection credentials.

#Local Web preview exposes the authenticated account as `context.user.id` and
`context.user.tenantId`, matching the caller fields available to hosted modules.
The values come from the preview login session.

## Web resource bindings

Read the current SQLite/Git bindings and revision, then bind an unbound resource or remove a selected binding:

```sh
tiana web bindings get WEB_ID --json
tiana web bindings bind WEB_ID --database-instance-id SQLITE_ID --expected-revision REVISION --json
tiana web bindings bind WEB_ID --git-instance-id GIT_ID --expected-revision REVISION --json
tiana web bindings unbind WEB_ID --database --expected-revision REVISION --json
tiana web bindings unbind WEB_ID --git --expected-revision REVISION --json
```

Both resource flags may be supplied together. Omitted resources keep their current bindings. Use the returned revision for the next change. A bound slot must be unbound before binding another instance. Targets must be ready instances in the current space; a SQLite binding also requires the Web's existing Site entry. The creator or a space owner/admin may manage bindings.

Unbinding retains the instance and its data. Binding does not migrate or initialize data or source, and does not change Function settings. Changes need no Web publication; refresh the app or restart local preview to read current bindings. Previously issued credentials and open connections retain their existing lifetime. On conflict or an unknown response, read `bindings get` in the original account and space before another write. The command uses the matching MGR bindings API; source tests do not imply deployed availability.

## Function backends

The Function feature branch adds `tiana function` with the same account and origin
selection as other products. Run its help on the installed CLI before use.

```sh
tiana function list --page 1 --json
tiana function create orders --git-instance-id GIT_ID --wait --json
tiana function show FUNCTION_ID --json
tiana function source list FUNCTION_ID --json
tiana function source read FUNCTION_ID main.go --commit COMMIT > main.go
tiana function source save FUNCTION_ID --base-commit COMMIT --file main.go=main.go --file go.mod=go.mod --json
tiana function publish FUNCTION_ID --commit COMMIT --wait --json
tiana function builds FUNCTION_ID --json
tiana function logs FUNCTION_ID --build SUBMISSION_ID --json
tiana function parameters get FUNCTION_ID --json
tiana function parameters set FUNCTION_ID --file parameters.json --json
tiana function cors get FUNCTION_ID --json
tiana function cors set FUNCTION_ID --file cors.json --json
```

Creation without `--git-instance-id` creates a source Git. An existing Git can be
shared with Web and other Functions. Source operations use the service's persisted `source_dir`. Creation accepts
`--source-dir /services/orders`; omit it for `/functions/<name>/`, or use `/`
for repository root. The generated default preserves Chinese characters and replaces
spaces in the name with underscores. Explicit directories preserve spaces. Each directory has
a main package; its `go.mod` may be in a parent directory within the repository.
Multiple entry directories may share one module and produce separate binaries. Renaming the service leaves its directory fixed. Multiple
services may share one directory and publish independently. Saves modify only
the specified files and use `Save source of <current service name>`.

Saving does not compile. Pass the full 40-character Git SHA returned by the
save, or omit `--commit` to read main. A short SHA or `HEAD` returns
`INVALID_SOURCE_COMMIT` before a build is queued. For a failed build, inspect
`error_stage` and `error_message` in the build history and use `function logs`
for the full output. Publication builds the saved commit and takes effect at
the next cold wake. A commit already
published returns `already_published`. Keep the printed request ID and commit;
recover an uncertain submission with those exact `--request-id` and `--commit`
values. Builds are paginated with `--before SEQUENCE`; Function lists use `--page`.
`logs --json` returns the build log as `data.text` and the server's discarded-byte
count as `data.dropped_bytes`.

Parameters and CORS `set` replace their whole JSON objects. Parameter values use
`{"MESSAGE":{"kind":"plain","value":"Hello"}}`.
Sleep modes are `all` (default, wait for HTTP and jobs), `http` (wait for HTTP),
and `none` (interrupt immediately); all skip the idle cooldown. Parameter files can
contain private database credentials; keep them outside Git with restricted file
permissions. `disable` / `enable` control access. `delete --force --wait` deletes
the function and artifacts while retaining its source Git.

Bind backend access to a Web using the current revision:

```sh
tiana web functions get WEB_ID --json
tiana web functions set WEB_ID --function-id FUNCTION_ID --expected-revision REVISION --json
tiana web serve WEB_ID --dir dist
```

Repeat `--function-id` for multiple functions; omit it to clear the list. The
frontend calls `context.functions.fetch(FUNCTION_ID, '/orders', init)` or
`await context.functions.websocket(FUNCTION_ID, '/events', {protocols: 'events.v1'})`.
The latter returns a native WebSocket after open. Its optional signal cancels
the handshake; pagehide closes sockets and persisted pageshow creates a fresh
client behind the same functions object. Preview CSP permits wss:. Local
preview supports the same call using the selected CLI account. Hosted sharing
uses Site authorization and must be tested separately with another account.
For private backends, keep SQLite Endpoint/Token in Function parameters and leave
the Web's database binding empty.

### Third-party services

Use the selected account and space to discover APIs, open a category, and manage
its space Keys. The target environment must have third-party services enabled.

```sh
tiana third-party-service category list --json
tiana third-party-service provider list --json
tiana third-party-service api list --category CATEGORY_SLUG --provider PROVIDER_SLUG --json
tiana third-party-service api show API_SLUG --json
tiana third-party-service api docs API_SLUG > api-usage.md
tiana third-party-service enable --category CATEGORY_SLUG --json
tiana third-party-service key list --json
tiana third-party-service key create NAME --json
tiana third-party-service key delete KEY_ID --json
tiana third-party-service disable --category CATEGORY_SLUG --json
```

Use the slugs from the catalogue as category, provider and API identifiers.
The filters can be used independently, and list commands support `--page` and
`--page-size`. `api docs` writes the complete Markdown directly to stdout.
With `--json`, the standard result envelope includes the slug, title and same
Markdown under `data`. Key lists show masked values. Creation returns the full
Key for transfer to the secret store and use through a Function secret parameter.
Category changes and Key revocation can take up to 30 seconds to reach new calls.

Follow the selected API document to call `third-party-services.tianacloud.com`
from Function with a standard HTTP or WebSocket client.

### Function runtime logs

`tiana function runtime-logs FUNCTION_ID` reads one page (up to 100 records) of
collected stdout/stderr from the last 30 minutes. It works while the function is
sleeping and does not invoke it. Use `--since 2h` or `--start`/`--end` RFC3339 times,
`--stream stdout|stderr`, and `--json` for the structured result. Pass the returned
`next_cursor` with `--cursor` alone to continue the same query. Rerun the first-page
command to refresh. `function logs --build` continues to read build logs.

Records use collection timestamps and collected text chunks; one record may span
multiple lines or contain only part of a line. Retention is 7 days and collection
is best effort. JSON preserves messages and nanosecond timestamp strings; text
output preserves line breaks and renders terminal control characters visibly.
Backend failures and an unpageable timestamp boundary return an error exit status.

### Web delivery links and sharing

Web publication and successful `web status` queries include `endpoint` for browser use,
`console_url` for management, `mini_program_url` for the HTTPS WeChat entry page,
and `mini_program_code_url` for the app's scan code image. These addresses identify
the app; publication is confirmed by its upload receipt and matching current checksums.
WeChat entry and scan-code support target online.

Use the current account and space to read or change invitation settings:

```sh
tiana web share get WEB_ID --json
tiana web share set WEB_ID --enabled=true --expected-revision REVISION --json
tiana web share set WEB_ID --auto-approve=true --expected-revision NEXT_REVISION --json
```

Use the revision from the preceding read or successful update. Each update changes
one setting; `false` disables it. Automatic approval applies to new requests; existing
pending requests still need an administrator. The result reports actual management
and approval permissions, global availability, limits and the invitation URL.
If a write's response is lost, read the same app in the original account and space
before another change. Publication, sharing and automatic approval have separate results.

After a confirmed successful Web publish, CLI sends an authenticated empty POST
to `/api/v1/web-projects/{id}/version` to invalidate desktop icon caches. It retries
only this notification up to three times and never reuploads because notification
failed. The app version is not printed. A notification failure reports upload
success separately and names the empty POST recovery path. Deploy MGR support
before upgrading CLI. Existing data-plane publication receipt IDs and checksums
remain unchanged; older/direct publishers must notify separately.

### Scheduled functions

Use `tiana cron create --name daily --schedule '0 9 * * *' --function reports`
to call `POST /scheduled` at 09:00 in Asia/Shanghai. Set `--timezone UTC` or
`--path /daily` as needed. Omit the function to save an unbound task.

```sh
tiana cron list --status unbound
tiana cron bind daily --function reports
tiana cron get daily
tiana cron update daily --schedule '0 10 * * 1-5'
tiana cron trigger daily --json
tiana cron executions daily --since 24h --status failed
tiana cron disable daily
tiana cron enable daily
tiana cron unbind daily
tiana cron delete daily --yes
```

Use a task ID or exact name. All commands accept `--json`. Manual invocation
waits for the Function response. Check the receipt before issuing another call.
Deleting a Function also deletes its bound tasks. Unbind them first to keep them.

### Issue feedback

For network errors, run the probe in the same shell or sandbox as the failed command.
Use the affected Git remote's host and port or the SQLite branch Endpoint. Without
`--endpoint` the probe checks the configured HTTPS management origin.

```sh
tiana feedback diagnose --endpoint "$ENDPOINT" --json
tiana feedback diagnose --json
```

The probe uses the CLI proxy and CA settings and stops at the TLS handshake.
It requires no login, sends no feedback, and makes no application request.
It reports the check time, OS, kernel, architecture, CLI version, route, DNS
outcome, connection, TLS version, negotiated ALPN and leaf issuer and SHA-256
fingerprint when available. DNS for proxied targets is delegated to the proxy.
A direct route can still pass through a transparent intermediary.

`status: "succeeded"` means the report was generated. Check `data.failure`
for a network failure. For example, `alpn_h2` means the Gateway's TLS 1.3
handshake completed without HTTP/2. For `certificate_verification`, certificate
details describe the unverified peer. A successful handshake cannot confirm
Git or SQL operations. Review the output for private details before including
relevant findings in a message.

Send problem feedback or follow-up details to Tiana assistant using the active CLI account:

```sh
tiana feedback send --title "Deploy failed" --message-file feedback.txt --json
tiana feedback send --chat CHAT_ID --message "Additional error details" --json
```

`tiana feedback send` supports `--message`/`-m`, `--message-file`/`-f`, or stdin, optional `--title` (up to 50 characters, for new chats), `--chat` (to append to an existing feedback chat), `--request-id` (for retrying an `unknown` send without creating duplicates), and `--json`. Successful responses return both the direct assistant chat URL (`chat_url`) and the WeChat Mini Program link (`mini_program_url`). Accounts currently switched to the official support space must switch to a regular space before submitting feedback.

## Native transport

Git and SQLite use `TIANA_TRANSPORT=auto` by default. The Go SDK tries TLS 1.3
and HTTP/2 first. Before acceptance only, missing h2 negotiation, an explicit
HTTP/1.1 requirement or an unsupported CONNECT method without Tiana headers
can trigger one HTTP/1.1 WebSocket attempt. The additional diagnosis
`connect_envoy_404` identifies a target H2 CONNECT 404 ending on headers
with only `server: envoy` and optional `date`. The same proxy policy and trust
roots apply. Authentication, certificate failures, timeouts and unknown errors
do not trigger a switch.

Use `TIANA_DIAGNOSTICS=1` to see each attempted route and reason on stderr.
An H2 attempt followed by WSS can share a request ID. Check the command result
to determine whether the connection succeeded.
`tiana feedback diagnose --endpoint HOST --json` reports the requested mode
and checks the native handshake only. For an unrecognized network restriction,
test a single read on a known Tiana remote with
`TIANA_DIAGNOSTICS=1 TIANA_TRANSPORT=wss git ls-remote origin`.
Remove the variable for automatic selection. This setting leaves management
and Fetch unchanged. Check remote state before repeating an interrupted write.
