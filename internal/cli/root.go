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

// noKey is what a command that needs a key says without one.
var noKey = errors.New("no API key: run airbox login, or set AIRBOX_API_KEY. A test key comes with sign-up: https://airboxhq.dev/docs/quickstart")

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
	// clock and sleep stand in for time in tests.
	clock func() time.Time
	sleep func(context.Context, time.Duration) error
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
airbox login, or set AIRBOX_API_KEY. A coding agent with no key runs airbox signup.
Output is JSON when it goes to a pipe or a file, and with --json.

Docs: https://airboxhq.dev/docs`,
		Version:       a.version,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.PersistentFlags().StringVar(&a.apiKey, "api-key", "", "API key, instead of AIRBOX_API_KEY or the saved one")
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
	)

	return root
}

// key is the API key to use: the flag, then AIRBOX_API_KEY, then the one airbox login saved.
func (a *app) key() string {
	if a.apiKey != "" {
		return a.apiKey
	}
	if key := os.Getenv("AIRBOX_API_KEY"); key != "" {
		return key
	}

	return loadConfig().APIKey
}

func (a *app) client() (*airbox.Client, error) {
	key := a.key()
	if key == "" {
		return nil, noKey
	}

	return airbox.NewClient(key, airbox.WithHTTPClient(a.http())), nil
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
