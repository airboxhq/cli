# AGENTS.md

This repository is the Airbox CLI, `airbox`: the Airbox API (WhatsApp and Instagram messages) from a terminal. It is written in Go on the Go SDK, github.com/airboxhq/airbox-go.

## Using the CLI

- Every command takes the key from `--api-key`, then `AIRBOX_API_KEY` in the environment, then the project's `.env` with its `AIRBOX_BASE_URL`, then the file `airbox login` saves. No need to source `.env` first. A test key starts with `abx_test_` and sends to the simulator only.
- Output is JSON when stdout is not a terminal: the API's objects on stdout, `{"error": {"status", "code", "message", "request_id"}}` on stderr and exit code 1 on failure. Pass `--json` to get JSON in a terminal too.
- `airbox docs search <query>` and `airbox docs read <slug>` read the docs without a key. https://airboxhq.dev/llms.txt indexes them, https://airboxhq.dev/llms-full.txt holds them in one file.
- With no key, `airbox signup --name "<your product>, <the project>"` signs up for a workspace in test mode and saves a test key in `.env`. Going live needs the person to claim it. `airbox claim <email>` starts the claim and prints the link, the code, the email and when the code runs out. The person opens the link, signs up or in with that email and types the code. If the person writes in a language other than English, pass it with `--lang`, such as `--lang ru`, so the link and the pages come in it. Never offer to read the person's mail: confirming the email and typing the code are theirs. When the person asks for a new code, `airbox claim --new` ends the open claim and prints a new link and code. `airbox workspaces current` shows what is left to go live. After the claim, `airbox workspaces list`, `airbox workspaces create <name>` and `airbox keys create --workspace <id> --env <file>` work across the person's account. `signup` and `keys create` stop with exit code 6 when the file holds a key already: give each client its own file with `--env`, or pass `--force` to replace the key. `--workspace` sends the `Workspace` header on any command.
- `airbox webhooks listen --forward-to <url>` forwards the workspace's test events to a receiver on localhost, body and signature headers byte for byte, and saves the listen secret as `AIRBOX_WEBHOOK_SECRET` in `.env` under the same exit code 6 rule. Run it in the background: it prints one line per event, its type, its webhook-id and the receiver's answer, until Ctrl-C.
- To add Airbox to a project rather than call it by hand, follow https://airboxhq.dev/agent-setup/SKILL.md.

## Working on it

- `cmd/airbox/main.go` sets the version, and each command group is a file in `internal/cli`. Commands call the SDK, never the API by hand, except `docs` (the public site), `webhooks trigger` and `webhooks listen` (your receiver) and the agent commands in `agent.go` and `workspaces.go`: the agent sign-up endpoints, `/v1/keys`, `/v1/workspace`, `/v1/account/workspaces` and `/v1/webhooks/listen` are not in the SDK.
- Run `go vet ./...` and `go test ./...`. The tests stand up an `httptest` server for the API and the docs, and set `AIRBOX_BASE_URL` and `AIRBOX_SITE_URL` to it.
- Help texts are short and plain. A new flag or command goes into the README and into https://airboxhq.dev/docs/cli, which is built in the Airbox app.
- A `v*.*.*` tag releases: `.github/workflows/release.yml` runs the tests, GoReleaser builds the binaries and the Homebrew cask, and the npm package in `npm/` is staged with the tag's version. `npm/bin/airbox.js` downloads the binary for its platform and checks it against `checksums.txt`.
