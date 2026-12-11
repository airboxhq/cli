# Airbox CLI

Send and read WhatsApp and Instagram messages with [Airbox](https://airboxhq.dev) from a terminal: one command for people, scripts and coding agents.

The [docs](https://airboxhq.dev/docs/cli) cover every command, and [llms.txt](https://airboxhq.dev/llms.txt) indexes the whole API for an agent.

## Install

```bash
brew install airboxhq/tap/airbox
```

```bash
npx @airboxhq/cli --help
```

Or download a binary for macOS, Linux or Windows from the [releases](https://github.com/airboxhq/cli/releases). With Go 1.26 or newer: `go install github.com/airboxhq/cli/cmd/airbox@latest`.

## Sign in

```bash
airbox login
```

Paste your API key. It is checked with the API, then saved in `~/.config/airbox/config.json`, readable by you only. `AIRBOX_API_KEY` in the environment, or `--api-key`, takes its place. A test key (`abx_test_`) sends to the simulator, so nothing reaches a real phone.

## Send

```bash
airbox messages send --to +77011234567 --text "Your order is ready"
airbox messages send --to +77011234567 --template order_ready --language en --param 1042
airbox messages send --to +77011234567 --document https://example.com/invoice.pdf --filename invoice.pdf
airbox messages send --data @buttons.json
airbox messages get <id>
```

`--data` takes the whole message as JSON, for buttons, lists and locations: inline, `@file` or `-` for standard input. A media flag takes a public link, or the id `airbox media upload` gives.

## Read

```bash
airbox contacts list
airbox contacts messages <contact id>
airbox templates list
airbox channels list
```

## Try it without a customer

```bash
airbox simulate --from +77011234567 --text "Hello! Is my order ready?"
AIRBOX_WEBHOOK_SECRET=whsec_... airbox webhooks trigger http://localhost:3000/webhooks/airbox
```

`simulate` writes to your workspace as a customer, with a test key. `webhooks trigger` sends a signed sample event to your receiver, so you can check its signature code.

## Docs

```bash
airbox docs search webhook signature
airbox docs read quickstart
```

No key needed.

## Output

In a terminal, lists print as tables and errors as text with the API's code and request id. Through a pipe or into a file, and with `--json`, everything is JSON: the API's own objects on stdout, `{"error": {...}}` on stderr, exit code 1 on failure.

## License

MIT
