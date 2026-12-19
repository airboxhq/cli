// Package cli holds the airbox commands. Each one calls the Airbox API through the Go SDK and prints JSON when its
// output is not a terminal, so a coding agent or a script reads the same objects the API returns.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
)

// DefaultSiteURL is where the docs live. AIRBOX_SITE_URL points the docs commands elsewhere.
const DefaultSiteURL = "https://airboxhq.dev"

// unclaimed is what any command says when nobody claimed the agent's workspace in time and the server ended it.
const unclaimed = "nobody claimed the workspace in time: run airbox signup again"

// noKey is what a command that needs a key says without one.
var noKey = errors.New("no API key: run airbox login, or set AIRBOX_API_KEY in the environment or the project's .env. A test key comes with sign-up: https://airboxhq.dev/docs/quickstart")

type app struct {
	version   string
	apiKey    string
	workspace string
	asJSON    bool
	stdin     io.Reader
	stdout    io.Writer
	stderr    io.Writer
	tty       bool
	// plain keeps a command's lines plain to a pipe too, JSON only with --json.
	plain bool
	// clock and sleep stand in for time in tests, and zone for the computer's time zone.
	clock func() time.Time
	sleep func(context.Context, time.Duration) error
	zone  *time.Location
}

// Execute runs the command line it was started with and returns the exit code.
func Execute(version string) int {
	a := &app{version: version, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr, tty: isTerminal(os.Stdout)}

	return a.run(os.Args[1:])
}

func (a *app) run(args []string) int {
	return a.runContext(context.Background(), args)
}

// runContext is run until ctx ends, as a long command does when it is stopped.
func (a *app) runContext(ctx context.Context, args []string) int {
	root := a.command()
	root.SetArgs(args)
	root.SetIn(a.stdin)
	root.SetOut(a.stdout)
	root.SetErr(a.stderr)

	if err := root.ExecuteContext(ctx); err != nil {
		err = inCLIWords(err)
		a.fail(err)
		var exit *exitError
		if errors.As(err, &exit) {
			return exit.code
		}
		return 1
	}

	return 0
}

func (a *app) command() *cobra.Command {
	root := &cobra.Command{
		Use:   "airbox",
		Short: "WhatsApp and Instagram messages through the Airbox API",
		Long: `airbox sends and reads WhatsApp and Instagram messages through the Airbox API.

A test key sends to the simulator, so nothing reaches a real phone. Save one with
airbox login, or set AIRBOX_API_KEY in the environment or the project's .env.
A coding agent with no key runs airbox signup.
Output is JSON when it goes to a pipe or a file, and with --json.

Docs: https://airboxhq.dev/docs`,
		Version:       a.version,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringVar(&a.apiKey, "api-key", "", "API key or account key (abx_acct_), instead of AIRBOX_API_KEY, AIRBOX_ACCOUNT_KEY, the project's .env or the saved ones")
	root.PersistentFlags().BoolVar(&a.asJSON, "json", false, "print JSON, also in a terminal")
	root.PersistentFlags().StringVar(&a.workspace, "workspace", "", "the workspace an agent's account works in, by id")

	root.AddCommand(
		a.loginCommand(),
		a.logoutCommand(),
		a.messagesCommand(),
		a.contactsCommand(),
		a.templatesCommand(),
		a.channelsCommand(),
		a.mediaCommand(),
		a.simulateCommand(),
		a.webhooksCommand(),
		a.docsCommand(),
		a.signupCommand(),
		a.claimCommand(),
		a.workspacesCommand(),
		a.keysCommand(),
		a.connectLinkCommand(),
	)

	return root
}

// client calls the API with the key keyFor finds, reading the .env of the folder it runs in.
func (a *app) client() (*airbox.Client, error) {
	who := a.keyFor("")
	if who.bearer == "" {
		return nil, noKey
	}

	return airbox.NewClient(who.bearer, airbox.WithBaseURL(who.base), airbox.WithHTTPClient(a.http())), nil
}

// http names the CLI in the user agent, before the SDK's own name, and sends --workspace as the Workspace header.
func (a *app) http() *http.Client {
	return &http.Client{Timeout: 60 * time.Second, Transport: userAgent{next: http.DefaultTransport, product: "airbox-cli/" + a.version, workspace: a.workspace}}
}

type userAgent struct {
	next      http.RoundTripper
	product   string
	workspace string
}

func (u userAgent) RoundTrip(request *http.Request) (*http.Response, error) {
	request = request.Clone(request.Context())
	request.Header.Set("User-Agent", strings.TrimSpace(u.product+" "+request.Header.Get("User-Agent")))
	if u.workspace != "" {
		request.Header.Set("Workspace", u.workspace)
	}

	return u.next.RoundTrip(request)
}

func (a *app) context(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}

	return context.Background()
}

func (a *app) json() bool {
	return a.asJSON || (!a.tty && !a.plain)
}

func (a *app) print(value any) error {
	encoder := json.NewEncoder(a.stdout)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)

	return encoder.Encode(value)
}

// table prints rows for a person in a terminal, and value as JSON for everyone else.
func (a *app) table(value any, header []string, rows [][]string) error {
	if a.json() {
		return a.print(value)
	}
	if len(rows) == 0 {
		_, err := fmt.Fprintln(a.stdout, "None.")
		return err
	}

	writer := tabwriter.NewWriter(a.stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(writer, strings.Join(header, "\t"))
	for _, row := range rows {
		fmt.Fprintln(writer, strings.Join(row, "\t"))
	}

	return writer.Flush()
}

// note tells a person in a terminal what to do next. Scripts and agents get only the data.
func (a *app) note(format string, args ...any) {
	if !a.json() {
		fmt.Fprintf(a.stderr, format+"\n", args...)
	}
}

// fail prints an error on stderr: as JSON for an agent, with the API's code and request id for a person.
func (a *app) fail(err error) {
	var refusal *airbox.Error
	isRefusal := errors.As(err, &refusal)

	if a.json() {
		details := map[string]any{"message": err.Error()}
		if isRefusal {
			details = map[string]any{"status": refusal.Status, "code": refusal.Code, "message": refusal.Message}
			if refusal.RequestID != "" {
				details["request_id"] = refusal.RequestID
			}
			if refusal.MessageID != "" {
				details["message_id"] = refusal.MessageID
			}
		}
		encoder := json.NewEncoder(a.stderr)
		encoder.SetEscapeHTML(false)
		_ = encoder.Encode(map[string]any{"error": details})
		return
	}

	if !isRefusal {
		fmt.Fprintf(a.stderr, "Error: %s\n", err)
		return
	}

	fmt.Fprintf(a.stderr, "Error: %s\n  code: %s\n", refusal.Message, refusal.Code)
	if refusal.RequestID != "" {
		fmt.Fprintf(a.stderr, "  request: %s\n", refusal.RequestID)
	}
}

// inCLIWords says an API refusal the way the CLI is run, with its flags and commands rather than the API's headers.
func inCLIWords(err error) error {
	var refusal *airbox.Error
	if !errors.As(err, &refusal) {
		return err
	}
	said := *refusal
	switch refusal.Code {
	case "workspace_required":
		said.Message = "name a workspace with --workspace: airbox workspaces list shows their ids"
		return &said
	case "account_key_required":
		said.Message = "this needs an account key, and the key given is not one. Make an account key on " + settingsPage + ", then run airbox login or set " + accountVariable
		return &said
	case "workspace_key_required":
		said.Message = "this needs a workspace key (abx_test_ or abx_live_), and the key given is an account key. Use a workspace key from --api-key, AIRBOX_API_KEY or airbox login"
		return &said
	case "claim_expired":
		said.Message = unclaimed
		return &exitError{exitClaimExpired, &said}
	}

	return err
}

// clockTime is a time the API gave in the computer's time zone with its offset, such as 14:05 (+05:00), and with the
// day when it is not today.
func (a *app) clockTime(stamp string) string {
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return stamp
	}
	at, today := a.local(at)
	if !today {
		return at.Format("2 Jan 15:04 (-07:00)")
	}

	return at.Format("15:04 (-07:00)")
}

// local is at in the computer's time zone, and whether that is today there.
func (a *app) local(at time.Time) (time.Time, bool) {
	zone := a.zone
	if zone == nil {
		zone = time.Local
	}
	at = at.In(zone)

	return at, at.Format(time.DateOnly) == a.now().In(zone).Format(time.DateOnly)
}

func isTerminal(file *os.File) bool {
	info, err := file.Stat()

	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func value(text *string) string {
	if text == nil {
		return ""
	}

	return *text
}

func shorten(text string, size int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len([]rune(text)) <= size {
		return text
	}

	return string([]rune(text)[:size-1]) + "…"
}
