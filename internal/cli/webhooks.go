package cli

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
)

// How airbox webhooks listen paces itself: a poll every two seconds unless the server says otherwise, a few tries
// with longer waits when the API can't be reached, and as long for the receiver as you'd give a local server.
const (
	secretVariable  = "AIRBOX_WEBHOOK_SECRET"
	listenInterval  = 2 * time.Second
	listenRetries   = 6
	receiverTimeout = 30 * time.Second
)

func (a *app) webhooksCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "webhooks", Short: "Try your webhook receiver"}
	cmd.AddCommand(a.triggerCommand(), a.listenCommand())

	return cmd
}

func (a *app) triggerCommand() *cobra.Command {
	var event, secret string
	cmd := &cobra.Command{
		Use:   "trigger <url>",
		Short: "Send a signed sample event to your receiver, such as one on localhost",
		Long: `Sends a sample event to the address, signed as Airbox signs its webhooks: the
webhook-id, webhook-timestamp and webhook-signature headers. Your receiver should
verify it with the same signing secret and answer 2xx.

The secret comes from --secret, then AIRBOX_WEBHOOK_SECRET in the environment, then
the project's .env, and starts with whsec_.`,
		Example: `  AIRBOX_WEBHOOK_SECRET=whsec_... airbox webhooks trigger http://localhost:3000/webhooks/airbox`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if secret == "" {
				secret = os.Getenv(secretVariable)
			}
			if _, env, err := projectOf(""); secret == "" && err == nil {
				secret, _ = readEnvValue(env, secretVariable)
			}
			key, err := signingKey(secret)
			if err != nil {
				return err
			}
			body, err := sampleEvent(event, time.Now().UTC())
			if err != nil {
				return err
			}

			id, stamp := newID(), strconv.FormatInt(time.Now().Unix(), 10)
			request, err := http.NewRequestWithContext(a.context(cmd), http.MethodPost, args[0], bytes.NewReader(body))
			if err != nil {
				return err
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("webhook-id", id)
			request.Header.Set("webhook-timestamp", stamp)
			request.Header.Set("webhook-signature", "v1,"+sign(key, id, stamp, body))

			response, err := a.http().Do(request)
			if err != nil {
				return err
			}
			defer response.Body.Close()
			answer, _ := io.ReadAll(io.LimitReader(response.Body, 4096))

			if a.json() {
				if err := a.print(map[string]any{"event": event, "url": args[0], "webhook_id": id, "status": response.StatusCode, "body": string(answer)}); err != nil {
					return err
				}
			} else {
				fmt.Fprintf(a.stdout, "%s → %s\n", event, response.Status)
				if text := strings.TrimSpace(string(answer)); text != "" {
					fmt.Fprintln(a.stdout, shorten(text, 300))
				}
			}
			if response.StatusCode < 200 || response.StatusCode > 299 {
				return fmt.Errorf("the receiver answered %d: Airbox would try again", response.StatusCode)
			}

			return nil
		},
	}
	cmd.Flags().StringVar(&event, "event", "message.received", "message.received, message.reaction, message.edited or webhook.test")
	cmd.Flags().StringVar(&secret, "secret", "", "the webhook's signing secret, whsec_...")

	return cmd
}

func signingKey(secret string) ([]byte, error) {
	if secret == "" {
		return nil, errors.New("pass --secret, or set AIRBOX_WEBHOOK_SECRET in the environment or the project's .env: the webhook's signing secret, whsec_...")
	}
	encoded := strings.TrimPrefix(secret, "whsec_")
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		key, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil || len(key) == 0 {
		return nil, errors.New("that is not a signing secret: copy it again from the Airbox area, it starts with whsec_")
	}

	return key, nil
}

// sign is the base64 HMAC-SHA256 of "id.timestamp.body", as in the webhook-signature header.
func sign(key []byte, id, stamp string, body []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(id + "." + stamp + "."))
	mac.Write(body)

	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// sampleEvent is an event as the docs show it, dated now.
func sampleEvent(event string, now time.Time) ([]byte, error) {
	at := now.Format(time.RFC3339)
	envelope := map[string]any{
		"type":      event,
		"timestamp": at,
		"workspace": map[string]string{"id": "0199c5e2-0d4b-7e21-a3f6-8c2b1e7d9a40", "name": "Test workspace"},
	}

	switch event {
	case "message.received":
		envelope["data"] = map[string]any{
			"id":              newID(),
			"contact_id":      "0199c5e2-1f0a-7a42-8d1e-5b7c9a2e4f10",
			"from":            "+77011234567",
			"user_id":         nil,
			"username":        nil,
			"name":            "Asel",
			"channel":         "whatsapp",
			"type":            "text",
			"text":            map[string]string{"body": "Hello! When will my order be ready?"},
			"reply_to":        nil,
			"edited_at":       nil,
			"received_at":     at,
			"free_text_until": now.Add(24 * time.Hour).Format(time.RFC3339),
		}
	case "message.reaction":
		envelope["data"] = map[string]any{
			"message_id": newID(),
			"contact_id": "0199c5e2-1f0a-7a42-8d1e-5b7c9a2e4f10",
			"from":       "+77011234567",
			"user_id":    nil,
			"username":   nil,
			"channel":    "whatsapp",
			"emoji":      "👍",
			"action":     "added",
			"reacted_at": at,
		}
	case "message.edited":
		envelope["data"] = map[string]any{
			"id":         newID(),
			"contact_id": "0199c5e2-1f0a-7a42-8d1e-5b7c9a2e4f10",
			"from":       "17841400000000000",
			"user_id":    nil,
			"username":   nil,
			"channel":    "instagram",
			"text":       "Hello! When will my order be ready for Friday?",
			"edit_count": 1,
			"edited_at":  at,
		}
	case "webhook.test":
		envelope["data"] = map[string]string{"message": "A test event from the Airbox CLI."}
	default:
		return nil, fmt.Errorf("no sample for %q: use message.received, message.reaction, message.edited or webhook.test", event)
	}

	return json.Marshal(envelope)
}

// newID is a random UUID, version 4.
func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80

	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func (a *app) listenCommand() *cobra.Command {
	var forwardTo, env string
	var events []string
	var force bool

	cmd := &cobra.Command{
		Use:   "listen",
		Short: "Forward your workspace's test events to your receiver, such as one on localhost",
		Long: `Opens a listening session for the workspace and forwards each of its test-mode
events to --forward-to as Airbox sent it: the same body and the same webhook-id,
webhook-timestamp and webhook-signature headers, byte for byte. Nothing has to be
public, so it works on localhost.

The events are signed with the workspace's listen secret, the same every session.
It is saved as AIRBOX_WEBHOOK_SECRET in .env, or the file --env names, so your
receiver checks them as it checks real ones. When the file holds another secret
it stops with exit code 6: name another file with --env, or pass --force to
replace it.

It runs until Ctrl-C, so a coding agent runs it in the background. Each event
prints one line: its type, its webhook-id and how the receiver answered. With
--json it prints one JSON object per line. It takes a test key or an agent's
sign-in, never a live key.

Exit codes: 0 stopped, 6 the file holds another secret, 1 anything else.`,
		Example: `  airbox webhooks listen --forward-to http://localhost:3000/webhooks/airbox
  airbox webhooks listen --forward-to http://localhost:8000/airbox --events message.received,message.status`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.plain = true
			target, err := url.Parse(forwardTo)
			if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
				return errors.New("--forward-to takes your receiver's http or https address, such as http://localhost:3000/webhooks/airbox")
			}
			_, envPath, err := projectOf(env)
			if err != nil {
				return err
			}
			ctx, stop := signal.NotifyContext(a.context(cmd), os.Interrupt, syscall.SIGTERM)
			defer stop()

			who, err := a.listenAs(ctx, env)
			if err != nil {
				return err
			}
			l := &listener{a: a, who: who, env: env, envPath: envPath, target: forwardTo, events: events, force: force,
				receiver: &http.Client{Timeout: receiverTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}

			return l.run(ctx)
		},
	}
	cmd.Flags().StringVar(&forwardTo, "forward-to", "", "your receiver's address, such as http://localhost:3000/webhooks/airbox")
	cmd.Flags().StringSliceVar(&events, "events", nil, "only these event types, such as message.received,message.status")
	cmd.Flags().StringVar(&env, "env", ".env", "the project's .env file, where the secret goes")
	cmd.Flags().BoolVar(&force, "force", false, "replace the secret the file holds")
	_ = cmd.MarkFlagRequired("forward-to")

	return cmd
}

// listenAs is the test key the project uses, or its agent's sign-in when it has no key. A live key's events go to its
// webhook address, so it is refused before any call.
func (a *app) listenAs(ctx context.Context, env string) (credential, error) {
	who := a.keyFor(env)
	if who.bearer == "" && hasAgent(env) {
		return a.agentFor(ctx, env)
	}
	switch {
	case who.bearer == "":
		return credential{}, noKey
	case mode(who.bearer) == "live":
		return credential{}, errors.New("that is a live key, and listen forwards test events only: pass a test key with --api-key or AIRBOX_API_KEY")
	}

	return who, nil
}

// listenSession is a listening session and the secret its events are signed with, the same every session.
type listenSession struct {
	ID        string `json:"id"`
	Secret    string `json:"secret"`
	ExpiresAt string `json:"expires_at"`
}

// listenEvent is one event as Airbox would have sent it: the raw body and its webhook headers.
type listenEvent struct {
	ID      string            `json:"id"`
	Type    string            `json:"type"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

type listenPage struct {
	Events     []listenEvent `json:"events"`
	Next       string        `json:"next"`
	RetryAfter float64       `json:"retry_after"`
}

// delivery is how the receiver answered one event, a line or a JSON object in the output.
type delivery struct {
	Event      string `json:"event"`
	WebhookID  string `json:"webhook_id"`
	Status     int    `json:"status,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	Body       string `json:"body,omitempty"`
	Error      string `json:"error,omitempty"`
}

type listener struct {
	a        *app
	who      credential
	env      string
	envPath  string
	target   string
	events   []string
	force    bool
	receiver *http.Client
	session  listenSession
}

func (l *listener) run(ctx context.Context) error {
	saved, err := l.open(ctx)
	if err != nil {
		return err
	}
	defer l.close()
	l.started(saved)

	cursor, failures, reopened, refreshed := "", 0, false, false
	for {
		page, err := l.poll(ctx, cursor)
		if ctx.Err() != nil {
			l.stopped()
			return nil
		}

		pause := listenInterval
		switch status := statusOf(err); {
		case err == nil:
			failures, reopened, refreshed = 0, false, false
			for _, event := range page.Events {
				l.forward(ctx, event)
			}
			if page.Next != "" {
				cursor = page.Next
			}
			if page.RetryAfter > 0 {
				pause = time.Duration(page.RetryAfter * float64(time.Second))
			}
		case status == http.StatusNotFound && !reopened:
			// The session ended, after a sleep or a lost connection: a new one hears the same events, signed the same.
			if _, err := l.open(ctx); err != nil {
				return err
			}
			cursor, reopened = "", true
			l.reopened()
			continue
		case status == http.StatusUnauthorized && l.who.agent && !refreshed:
			// An agent's access token lasts an hour, and listen runs longer.
			who, err := l.a.agentFor(ctx, l.env)
			if err != nil {
				return err
			}
			l.who, refreshed = who, true
			continue
		case status == 0 || status == http.StatusTooManyRequests || status >= 500:
			if failures++; failures > listenRetries {
				return err
			}
			pause = min(listenInterval<<(failures-1), 30*time.Second)
		default:
			return err
		}

		if err := l.a.wait(ctx, pause); err != nil {
			l.stopped()
			return nil
		}
	}
}

// open starts a session and keeps its secret in the project's file, as keys are kept: written when the file has none
// or the same one, and otherwise only with --force.
func (l *listener) open(ctx context.Context) (bool, error) {
	body := map[string]any{}
	if len(l.events) > 0 {
		body["events"] = l.events
	}
	var session listenSession
	if _, err := l.a.call(ctx, http.MethodPost, l.who.base+"/webhooks/listen", l.who.bearer, body, &session); err != nil {
		return false, err
	}
	l.session = session

	current, _ := readEnvValue(l.envPath, secretVariable)
	if current == session.Secret {
		return false, nil
	}
	if current != "" && !l.force {
		l.close()
		return false, &exitError{exitKeyInFile, fmt.Errorf("%s holds another %s: name another file with --env <file>, or pass --force to replace it", l.envPath, secretVariable)}
	}
	if err := writeEnvValue(l.envPath, secretVariable, session.Secret); err != nil {
		l.close()
		return false, err
	}

	return true, ignoreFile(l.envPath)
}

func (l *listener) poll(ctx context.Context, cursor string) (listenPage, error) {
	address := l.who.base + "/webhooks/listen/" + url.PathEscape(l.session.ID)
	if cursor != "" {
		address += "?after=" + url.QueryEscape(cursor)
	}
	var page listenPage
	_, err := l.a.call(ctx, http.MethodGet, address, l.who.bearer, nil, &page)

	return page, err
}

// close ends the session on the server, so it stops keeping events for it. It runs after Ctrl-C, on a fresh context.
func (l *listener) close() {
	if l.session.ID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = l.a.call(ctx, http.MethodDelete, l.who.base+"/webhooks/listen/"+url.PathEscape(l.session.ID), l.who.bearer, nil, nil)
}

// forward posts the event to the receiver as Airbox would: the body and headers it was sent with, and no redirects.
func (l *listener) forward(ctx context.Context, event listenEvent) {
	sent := delivery{Event: event.Type, WebhookID: event.ID}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, l.target, strings.NewReader(event.Body))
	if err == nil {
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("User-Agent", "airbox-cli/"+l.a.version)
		for name, value := range event.Headers {
			switch strings.ToLower(name) {
			case "host", "content-length", "transfer-encoding", "connection":
			case "content-type", "user-agent":
				request.Header.Set(name, value)
			case "webhook-id":
				sent.WebhookID = value
				request.Header[name] = []string{value}
			default:
				request.Header[name] = []string{value}
			}
		}

		started := time.Now()
		var response *http.Response
		response, err = l.receiver.Do(request)
		sent.DurationMS = time.Since(started).Milliseconds()
		if err == nil {
			answer, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
			response.Body.Close()
			sent.Status = response.StatusCode
			if response.StatusCode < 200 || response.StatusCode > 299 {
				sent.Body = shorten(string(answer), 120)
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		sent.Error = reason(err)
	}

	if l.a.json() {
		l.a.line(sent)
		return
	}
	switch {
	case sent.Error != "":
		fmt.Fprintf(l.a.stdout, "%s %s → no answer: %s\n", sent.Event, sent.WebhookID, sent.Error)
	case sent.Body != "":
		fmt.Fprintf(l.a.stdout, "%s %s → %d in %d ms: %s\n", sent.Event, sent.WebhookID, sent.Status, sent.DurationMS, sent.Body)
	default:
		fmt.Fprintf(l.a.stdout, "%s %s → %d in %d ms\n", sent.Event, sent.WebhookID, sent.Status, sent.DurationMS)
	}
}

func (l *listener) started(saved bool) {
	if l.a.json() {
		l.a.line(map[string]any{"listening": l.session.ID, "forward_to": l.target, "env": l.envPath, "variable": secretVariable, "saved": saved})
		return
	}
	if saved {
		fmt.Fprintf(l.a.stdout, "Saved %s to %s: restart your receiver if it's running, so it reads it.\n", secretVariable, l.envPath)
		fmt.Fprintf(l.a.stdout, "Forwarding test events to %s. Ctrl-C stops.\n", l.target)
		return
	}
	fmt.Fprintf(l.a.stdout, "Forwarding test events to %s. %s is in %s. Ctrl-C stops.\n", l.target, secretVariable, l.envPath)
}

func (l *listener) reopened() {
	if l.a.json() {
		l.a.line(map[string]any{"listening": l.session.ID, "reopened": true})
		return
	}
	fmt.Fprintln(l.a.stdout, "The session ended, so a new one is open.")
}

func (l *listener) stopped() {
	if l.a.json() {
		l.a.line(map[string]any{"stopped": true})
		return
	}
	fmt.Fprintln(l.a.stdout, "Stopped.")
}

// line prints value as one line of JSON, for output that goes on while it is read.
func (a *app) line(value any) {
	encoder := json.NewEncoder(a.stdout)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
}

// statusOf is the HTTP status of an API refusal, or 0 when the API wasn't reached.
func statusOf(err error) int {
	var refusal *airbox.Error
	if errors.As(err, &refusal) {
		return refusal.Status
	}
	var refused *oauthError
	if errors.As(err, &refused) {
		return refused.status
	}

	return 0
}

// reason is why the receiver didn't answer, in a few words.
func reason(err error) string {
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.As(err, &timeout) && timeout.Timeout():
		return fmt.Sprintf("timed out after %d s", int(receiverTimeout.Seconds()))
	}
	var dial *net.OpError
	if errors.As(err, &dial) {
		return dial.Err.Error()
	}
	var request *url.Error
	if errors.As(err, &request) {
		return request.Err.Error()
	}

	return err.Error()
}
