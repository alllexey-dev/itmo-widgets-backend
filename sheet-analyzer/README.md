# sheet-analyzer

Host service that turns a public Google Sheet of scores into a validated, sanitised rule: which cell of a
student's own row is the current total, or which bounded sum of own-row cells computes it. Backend (in Docker)
asks it over a local unix socket; the app later applies the rule to the CSV it already downloads.

Python 3 (3.11+), stdlib plus `openpyxl`. It runs on the host because it calls Codex CLI (`~/.local/bin/codex`)
with a dedicated login. The same model also answers plain prompts for Backend (`complete`): the
[AI summaries](../docs/ops/ai-summaries.md#providers) of teacher reviews.

## What one `analyze` does

1. Checks the sheet id (`^[A-Za-z0-9_-]{20,100}$`) and downloads, directly and only from
   `https://docs.google.com/`, the XLSX export (`/spreadsheets/d/<id>/export?format=xlsx`, at most 30 MiB, must
   start with `PK`) and `/htmlview` for the tab name -> gid list (at most 10 MiB). Redirects are followed only
   within `https://docs.google.com`; a sign-in redirect, 401 or 403 is `closed`.
2. Detects names and ISU numbers, replaces them with workbook-local pseudonyms (`student_0001`) everywhere,
   including formula literals and formula caches, redacts emails, phones, handles and links, and packs every tab
   losslessly (cached values, formula groups, Google native formulas, notes, styles). The packing refuses to go
   on if any detected name or ISU is still in the text. Under a name header nothing is trusted to be no name: a
   cell is a pseudonym, `[hidden]` or one of the known grading labels. Elsewhere a cell must look like a name, or
   stand in a column where at least five different cells do. A name inside other text of another column is found
   only when the same spelling is a cell of its own somewhere.
3. Computes the structure fingerprint: sha256 of tab names and order, the cells above the first student row and
   the formula templates per column. New marks or new students do not change it.
   The analyzer's revision (the prompt's hash and `RULES_REVISION` of `service.py`) is mixed in, so after a
   prompt or validator change Backend sees a new fingerprint and analyses each sheet once more.
4. Runs `codex exec` (GPT-6.1 Terra, low effort) in an empty temp cwd. It ignores user configuration and
   rules and disables shell, image viewing, web search, apps, hooks and plugins. The sandbox only allows
   tool reads in the temporary cwd, with no tool network access or approvals.
   The prompt and pseudonymised workbook go on stdin, the answer comes back on stdout, and there is no saved
   session. Only Codex goes through the egress proxy (`http://127.0.0.1:3183`); the timeout is 420 s.
   A workbook over the input limits goes with fewer students: at most 150 rows of people per tab, then 80 and down
   to 5, the same people on every tab, every header, rule and total kept, and the omitted rows named. Only one that
   does not fit even so is `too_large`.
5. Validates every route against the whole packed workbook (nothing from the model is executed): schema, the one roster
   tab and every referenced tab exist, columns and identity columns exist and hold pseudonymised students,
   the model's formula examples and example cells match the export, example results match the route, and
   `+1` in a bonus or exam column of the roster raises a `current_accumulated` route by exactly 1. Invalid routes
   are dropped.
6. Sanitises the surviving routes into the protocol `rule`: no examples, cell values, names or ISU; pseudonyms in
   free text become `студент`; gids are added from the htmlview list. No route left is `insufficient`.

Raw workbooks stay in memory; the CLI's temp cwd is removed after each call. Logs carry only operations,
statuses, codes, sizes and durations, never cell values, names, ISU, sheet ids, prompts or model output.

## What one `complete` does

Sends `system` and `input` to the same CLI, with the same isolation, and returns the final message as `text`,
without a code fence around it, and the `model`. It checks nothing in the answer: Backend does. One completion runs at
a time; the next one waits up to 200 s and then gets `busy`. The timeout is 180 s, the input at most 512 000 bytes.

## Protocol

One JSON object per connection, UTF-8, `\n`-terminated each way. Request at most 1 MiB.

```json
{"version": 1, "op": "fingerprint", "sheet_id": "<google sheet id>"}
{"version": 1, "op": "analyze", "sheet_id": "<google sheet id>"}
{"version": 1, "op": "complete", "system": "<instructions>", "input": "<data>"}
```

```json
{"version": 1, "status": "ok", "fingerprint": "<sha256 hex>"}
{"version": 1, "status": "ok", "fingerprint": "<sha256 hex>", "rule": {"schema_version": 1, "decision": "...", "summary": "...", "tabs": [], "routes": []}}
{"version": 1, "status": "ok", "model": "gpt-6.1-terra", "text": "<answer>"}
{"version": 1, "status": "closed", "code": "http_403"}
```

`rule` and route shapes are those of the Backend contract (spec `Backend and analyzer split`). Statuses and codes:

| Status | Codes |
| --- | --- |
| `closed` | `http_401`, `http_403`, `signin_redirect`, `signin_page`, `not_xlsx` |
| `not_found` | `http_404`, `http_410` |
| `too_large` | `content_length`, `body_limit`, `http_413`, `unpacked_too_large`, `input_too_large` |
| `network` | `timeout`, `unreachable`, `io_error`, `offsite_redirect`, `http_<code>` |
| `busy` | `busy`: the same operation is already running (one `analyze`, one `fingerprint` and one `complete` at a time; only `complete` waits) |
| `model_failed` | `cli_missing`, `timeout`, `cli_limit` (usage limit), `cli_auth` (lost login), `cli_context` (input over the context window), `cli_error` (anything else), `bad_json`, `bad_envelope` (Claude) |
| `rejected` | answer: `schema`, `wrong_workbook_key`; request: `bad_request`, `request_too_large`, `bad_version`, `bad_op`, `bad_sheet_id`; workbook: `bad_xlsx`, `bad_formula`, `pack_mismatch`, `redaction_failed`; `internal` |
| `insufficient` | `no_valid_route` |

## Configuration

| Variable | Default |
| --- | --- |
| `SHEET_ANALYZER_SOCKET` (or `--socket`) | `/srv/data/sheet-analyzer/run/analyzer.sock` |
| `SHEET_ANALYZER_PROVIDER` | `codex`; set `claude` for a manual rollback |
| `SHEET_ANALYZER_CODEX` | `~/.local/bin/codex` |
| `SHEET_ANALYZER_CODEX_HOME` | `~/.local/share/sheet-analyzer-codex` |
| `SHEET_ANALYZER_MODEL` | `gpt-6.1-terra` |
| `SHEET_ANALYZER_EFFORT` | `low` |
| `SHEET_ANALYZER_PROXY` | `http://127.0.0.1:3183` (empty: no proxy variables for the CLI) |
| `SHEET_ANALYZER_MODEL_TIMEOUT` | `420` seconds |
| `SHEET_ANALYZER_MAX_INPUT_BYTES` | `1600000` (what the model gets; a larger workbook goes with fewer students) |
| `SHEET_ANALYZER_MAX_INPUT_CHARS` | `1000000` (the same with the prompt; Codex refuses more than 1048576) |

Google is always reached without a proxy. Backend's daily call budget, the analyzer's timeout and the
input limit still apply, but they do not cap usage credits per call. Changing the runner alone does not
invalidate existing rules.

For an explicit rollback, set `SHEET_ANALYZER_PROVIDER=claude` in the user service and restart it. Claude
uses `SHEET_ANALYZER_CLAUDE` (default `~/.local/bin/claude`), its own login, the previous default model
`claude-sonnet-5-5`, the proxy on port 3181 and `SHEET_ANALYZER_BUDGET_USD` (default 5). There is no
automatic retry with another provider. If you have set `SHEET_ANALYZER_MODEL` or `SHEET_ANALYZER_PROXY`
explicitly, reset them when changing providers.

### Adding a provider

Write a module of `sheet_analyzer/` with `ask(config, text, system, timeout) -> str` that returns the final message
(`codex.py` is the example; `runner.execute` runs a CLI and `runner.reason` names its failure), then name it in
`model.RUNNERS` and `config.PROVIDERS`, with its own defaults in `Config.from_env`. Both `analyze` and `complete` use
it from then on.

## Development

```bash
cd sheet-analyzer
python3 -m venv .venv && .venv/bin/pip install -r requirements.txt
.venv/bin/python -m unittest
```

Tests are offline: synthetic workbooks with invented people, a fake HTTP layer and fake `codex` and `claude` binaries.

Modules: `download` (Google), `workbook` (detection, pseudonyms, packing, fingerprint), `evidence` (formula
interpreter and the calculation AST), `validate` (route checks and the sanitised rule), `model` (the provider and its answer), `codex` and `claude` (the CLIs), `runner` (one CLI run),
`service` (operations, busy), `server` (socket, framing).

## Install on the server

Install Codex CLI 0.175.0 at `~/.local/bin/codex` as `alllexey`. Sign in once with ChatGPT
[device authentication](https://learn.chatgpt.com/docs/auth#login-on-headless-devices), using the dedicated
profile rather than the interactive Codex profile:

```bash
install -d -m 700 ~/.local/share/sheet-analyzer-codex
export CODEX_HOME="$HOME/.local/share/sheet-analyzer-codex"
export HTTPS_PROXY=http://127.0.0.1:3183 HTTP_PROXY=http://127.0.0.1:3183
~/.local/bin/codex -c 'cli_auth_credentials_store="file"' login --device-auth
~/.local/bin/codex -c 'cli_auth_credentials_store="file"' login status
```

From a checkout of this repository:

```bash
# once, as root: the socket directory, shared with the group that the backend container's UID is in
sudo install -d -o alllexey -g <backend-group> -m 2770 /srv/data/sheet-analyzer/run

# code and venv
mkdir -p ~/.local/share/sheet-analyzer
cp -r sheet-analyzer/sheet_analyzer sheet-analyzer/requirements.txt ~/.local/share/sheet-analyzer/
python3 -m venv ~/.local/share/sheet-analyzer/.venv
~/.local/share/sheet-analyzer/.venv/bin/pip install -r ~/.local/share/sheet-analyzer/requirements.txt

# service
cp sheet-analyzer/deploy/sheet-analyzer.service ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now sheet-analyzer
loginctl enable-linger "$USER"   # already on if itmo-widgets-agent runs
journalctl --user -u sheet-analyzer -f
```

The directory is setgid, so the socket (mode 0660) gets the shared group. Bind-mount
`/srv/data/sheet-analyzer/run` into the backend containers. Update: copy `sheet_analyzer/` again and
`systemctl --user restart sheet-analyzer`; an analysis in progress is lost and Backend retries it.

Smoke test from the host:

```bash
printf '%s\n' '{"version":1,"op":"fingerprint","sheet_id":"<id>"}' | socat - UNIX-CONNECT:/srv/data/sheet-analyzer/run/analyzer.sock
```
