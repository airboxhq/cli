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

Paste your API key. It is checked with the API, then saved in `~/.config/airbox/config.json`, readable by you only. `--api-key`, or `AIRBOX_API_KEY` in the environment or in the project's `.env`, takes its place. A test key (`abx_test_`) sends to the simulator, so nothing reaches a real phone.

An account key (`abx_acct_`) works across the whole account: make one on the Settings page of your Airbox account (app.airboxhq.dev/settings) and give it to `airbox login`, `--api-key` or `AIRBOX_ACCOUNT_KEY`. `login` checks it with the API and saves it next to the workspace key, one of each, and `logout` removes both. A command that needs the account key and gets a workspace key says so, and the other way round.

## Work across the account

```bash
airbox workspaces list
airbox workspaces get <id>
airbox workspaces create "Shop staging"
```

With an account key, `workspaces list` shows every workspace and `workspaces get` one with its channels and the steps left to go live. `workspaces create` makes a workspace and prints its live and test keys once: the CLI saves neither, so copy them. With only a workspace key, `workspaces list` shows that key's own workspace. `list` and `create` take an account key from `--api-key`, then `AIRBOX_ACCOUNT_KEY`, then the project's agent sign-in, then the saved one. `get` and `connect-link --workspace` take an account key only, never the agent's sign-in.

## Connect links

```bash
airbox connect-link create --language ru --business-name "Dostar Clinic"
airbox connect-link get
airbox connect-link revoke
airbox connect-link create --workspace <id>
```

A connect link is a page you send your client, where they connect their own WhatsApp and Instagram to the workspace. It works seven days. `create` prints its address and replaces a link the workspace has. With a live workspace key (`abx_live_`, a test key is refused) it is the key's own workspace, with an account key name one with `--workspace <id>`. The pre-fill flags take the API's fields: `--language`, `--phone-display-name`, `--phone-description`, `--phone-category`, `--business-id`, `--business-name`, `--business-email`, `--business-website`, `--business-country`, `--business-phone`. `--idempotency-key` makes a retry return the same link.

## Sign up as an agent

```bash
airbox signup --name "Claude Code, shop-backend"
airbox claim person@example.com
airbox workspaces current
```

```bash
airbox workspaces list
airbox workspaces create "Shop staging"
airbox keys create --workspace <id>
```

A coding agent with no key signs up by itself. `signup` gets a workspace in test mode and saves a test key in the project's `.env` as `AIRBOX_API_KEY`, adding `.env` to `.gitignore`. The claim token and the identity assertion stay in `~/.config/airbox/agents.json`, outside the project, and no key or token is printed. `--name` is who you are, shown to the person. Going live needs the person to claim the workspace, with `claim`. Unclaimed, it's deleted after 72 hours.

`claim` starts the claim with the person's email, prints the link, the code, the email and when the code runs out, and waits for the person to type the code. The link works only for that address. It suits running in the background. The workspace then moves into the person's account and the key in `.env` keeps working. It keeps only the claim's assertion. Run it with no email after an interruption: it shows the same link and code and goes on waiting, or, once the code ran out, still finishes the claim if the person typed the code in time. `claim --new` ends the open claim and starts a fresh one with a new link and code, for the email given or the last one. The old link and code stop working. `--lang` sends the person's language, such as `--lang ru`, so the link and the pages come in it. A new claim keeps it. It never asks for input, and its exit code says what to do next:

| Code | What to do |
| --- | --- |
| 0 | Claimed. |
| 3 | The code ran out, or it was typed wrong five times, as the message says: run `airbox claim --new` for a new one. |
| 4 | Nobody claimed the workspace in time: run `airbox signup` again. |
| 5 | Too many tries: wait a minute. |
| 1 | Anything else, as the message says. |

After the claim the agent's sign-in works across the person's account, in test mode only. `workspaces list` shows every workspace and what each needs to go live, `workspaces create` makes one, and with `--idempotency-key` a retry returns the same one. `keys create` saves a test key for one in `.env` or the file `--env` names, without printing it. `--workspace <id>` names the workspace on any command. Without an agent's sign-in, make keys and workspaces in the customer area.

`signup` and `keys create` end with exit code 6 when the file holds a key already, and make no key: save the new one in another file with `--env <file>`, such as one for each client, or replace it with `--force`.

`signup` and `keys create` also write `AIRBOX_BASE_URL` into `.env` when the API is not the default one, so a key for a local or staging server carries its address.

`workspaces current` shows the workspace the key works in, test or live, and the steps left to go live with their pages. The whole flow by hand is in [Agent sign-up](https://airboxhq.dev/docs/agent-signup).

## Send

```bash
airbox messages send --to +77011234567 --text "Your order is ready"
airbox messages send --to KZ.13491208655302741918 --text "Thanks, we got it"
airbox messages send --to +77011234567 --template order_ready --language en --param 1042
airbox messages send --to +77011234567 --document https://example.com/invoice.pdf --filename invoice.pdf
airbox messages send --data @buttons.json
airbox messages get <id>
```

`--to` takes a phone in E.164, the `user_id` of a WhatsApp customer who shared no number, which `contacts list` shows in its USER ID column, or an Instagram customer's `from`. `simulate --from` takes a `user_id` too, to make up a customer with no number.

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
airbox webhooks listen --forward-to http://localhost:3000/webhooks/airbox
airbox webhooks trigger http://localhost:3000/webhooks/airbox
```

`simulate` writes to your workspace as a customer, with a test key. `webhooks listen` forwards the workspace's test events to your receiver as Airbox sent them, body and signature headers byte for byte, so nothing has to be public. It saves the listen secret, the same every session, as `AIRBOX_WEBHOOK_SECRET` in `.env`, and stops with exit code 6 when the file holds another one, unless you pass `--force`. It runs until Ctrl-C and prints one line per event, such as `message.received msg_01J… → 200 in 34 ms`, so an agent runs it in the background. `webhooks trigger` sends a signed sample event to your receiver, so you can check its signature code and its handling of each event: `--event` takes `message.received`, `message.reaction`, `message.edited` or `webhook.test`. It signs with `--secret`, then `AIRBOX_WEBHOOK_SECRET` in the environment, then the one in `.env`, such as the listen secret.

## Docs

```bash
airbox docs search webhook signature
airbox docs read quickstart
```

No key needed.

The same pages are on the web:

- [Quickstart](https://airboxhq.dev/docs/quickstart) and [test mode](https://airboxhq.dev/docs/test-mode).
- [The CLI's page](https://airboxhq.dev/docs/cli): every command.
- [Webhooks](https://airboxhq.dev/docs/webhooks).
- [Connecting a client](https://airboxhq.dev/docs/connecting): connect links and the account key.
- [Agent sign-up](https://airboxhq.dev/docs/agent-signup): the whole flow by hand.
- [Going live](https://airboxhq.dev/docs/going-live) and [errors and retries](https://airboxhq.dev/docs/errors-retries).
- [The whole API in one file](https://airboxhq.dev/llms-full.txt) for a coding agent.

## Output

In a terminal, lists print as tables and errors as text with the API's code and request id. Through a pipe or into a file, and with `--json`, everything is JSON: the API's own objects on stdout, `{"error": {...}}` on stderr, exit code 1 on failure. `signup` and `claim` print plain lines to a pipe too, so an agent reads the link and the code, and JSON with `--json`. So does `webhooks listen`, one JSON object per line with `--json`. Lines give times in the computer's time zone with its offset, such as `until 14:05 (+05:00)`, and the JSON in UTC. Errors say what to run next: `workspace_required` names `--workspace` and `airbox workspaces list`, and `claim_expired` exits 4, to run `airbox signup` again.

## License

MIT
