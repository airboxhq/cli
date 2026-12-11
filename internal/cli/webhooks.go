package cli

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func (a *app) webhooksCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "webhooks", Short: "Try your webhook receiver"}
	cmd.AddCommand(a.triggerCommand())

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

The secret comes from --secret or AIRBOX_WEBHOOK_SECRET and starts with whsec_.`,
		Example: `  AIRBOX_WEBHOOK_SECRET=whsec_... airbox webhooks trigger http://localhost:3000/webhooks/airbox`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if secret == "" {
				secret = os.Getenv("AIRBOX_WEBHOOK_SECRET")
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
	cmd.Flags().StringVar(&event, "event", "message.received", "message.received or webhook.test")
	cmd.Flags().StringVar(&secret, "secret", "", "the webhook's signing secret, whsec_...")

	return cmd
}

func signingKey(secret string) ([]byte, error) {
	if secret == "" {
		return nil, errors.New("pass --secret or set AIRBOX_WEBHOOK_SECRET: the webhook's signing secret, whsec_...")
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
			"name":            "Asel",
			"channel":         "whatsapp",
			"type":            "text",
			"text":            map[string]string{"body": "Hello! When will my order be ready?"},
			"received_at":     at,
			"free_text_until": now.Add(24 * time.Hour).Format(time.RFC3339),
		}
	case "webhook.test":
		envelope["data"] = map[string]string{"message": "A test event from the Airbox CLI."}
	default:
		return nil, fmt.Errorf("no sample for %q: use message.received or webhook.test", event)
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
