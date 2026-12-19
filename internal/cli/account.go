package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

const (
	accountPrefix   = "abx_acct_"
	accountVariable = "AIRBOX_ACCOUNT_KEY"
	settingsPage    = "the Settings page of your Airbox account (app.airboxhq.dev/settings)"
)

// noAccountKey is what a command that needs the account says when it finds no way in.
var noAccountKey = errors.New("no account key: make one on " + settingsPage + ", then run airbox login or set " + accountVariable + ". A coding agent with none runs airbox signup and airbox claim")

func isAccountKey(key string) bool {
	return strings.HasPrefix(key, accountPrefix)
}

// accountFor is the way into the person's account: --api-key, AIRBOX_ACCOUNT_KEY, the project's agent sign-in, then the
// account key airbox login saved. A workspace key in --api-key is passed on as given, so the API's refusal names it.
func (a *app) accountFor(ctx context.Context, env string) (credential, error) {
	if a.apiKey != "" {
		return credential{bearer: a.apiKey, base: baseURL()}, nil
	}
	if key := os.Getenv(accountVariable); key != "" {
		return credential{bearer: key, base: baseURL()}, nil
	}
	if hasAgent(env) {
		return a.agentFor(ctx, env)
	}
	if key := loadConfig().AccountKey; key != "" {
		return credential{bearer: key, base: baseURL()}, nil
	}

	return credential{}, noAccountKey
}

// accountKeyFor is accountFor without the agent: the endpoints that take an account key only never get its token.
func (a *app) accountKeyFor() (credential, error) {
	if a.apiKey != "" {
		return credential{bearer: a.apiKey, base: baseURL()}, nil
	}
	if key := os.Getenv(accountVariable); key != "" {
		return credential{bearer: key, base: baseURL()}, nil
	}
	if key := loadConfig().AccountKey; key != "" {
		return credential{bearer: key, base: baseURL()}, nil
	}

	return credential{}, noAccountKey
}

type workspaceDetail struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Live     bool         `json:"live"`
	ToGoLive []goLiveStep `json:"to_go_live"`
	Channels []struct {
		Channel string `json:"channel"`
		Status  string `json:"status"`
	} `json:"channels"`
}

func (a *app) getWorkspaceCommand() *cobra.Command {
	var env string

	command := &cobra.Command{
		Use:   "get <id>",
		Short: "One workspace of the account, its channels and what is left to go live",
		Long: `Shows a workspace of the account: whether it is live, its channels and the steps
left before real messages go. It takes an account key, with airbox login,
AIRBOX_ACCOUNT_KEY or --api-key.`,
		Example: `  airbox workspaces get 0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := a.context(cmd)
			who, err := a.accountKeyFor()
			if err != nil {
				return err
			}

			var detail workspaceDetail
			raw, err := a.call(ctx, http.MethodGet, who.base+"/account/workspaces/"+url.PathEscape(args[0]), who.bearer, nil, &detail)
			if err != nil {
				return err
			}
			if a.json() {
				_, err := a.stdout.Write(append(bytes.TrimSpace(raw), '\n'))
				return err
			}

			fmt.Fprintf(a.stdout, "Workspace: %s (%s), live: %s\n", detail.Name, detail.ID, yesNo(detail.Live))
			for _, channel := range detail.Channels {
				fmt.Fprintf(a.stdout, "Channel: %s, %s\n", channel.Channel, channel.Status)
			}
			if open := left(detail.ToGoLive); len(open) > 0 {
				fmt.Fprintln(a.stdout, "To go live:")
				for number, step := range open {
					fmt.Fprintf(a.stdout, "  %d. %s\n", number+1, step.line())
				}
			}

			return nil
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, to find its agent sign-in")

	return command
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}

	return "no"
}

type newKey struct {
	Key string `json:"key"`
}

// keysOfCreated are the first keys of a workspace made with an account key, shown once.
type keysOfCreated struct {
	Keys *struct {
		Live newKey `json:"live"`
		Test newKey `json:"test"`
	} `json:"keys"`
}

// connectLinkFlags are the pre-fill fields of a connect link, named as the API names them.
type connectLinkFlags struct {
	language, category, displayName, description             string
	businessID, businessName, businessEmail, businessWebsite string
	businessCountry, businessPhone                           string
}

func (f connectLinkFlags) body() map[string]any {
	body := map[string]any{}
	set := func(into map[string]any, key, value string) {
		if value != "" {
			into[key] = value
		}
	}
	set(body, "language", f.language)
	phone := map[string]any{}
	set(phone, "display_name", f.displayName)
	set(phone, "category", f.category)
	set(phone, "description", f.description)
	if len(phone) > 0 {
		body["phone"] = phone
	}
	business := map[string]any{}
	set(business, "id", f.businessID)
	set(business, "name", f.businessName)
	set(business, "email", f.businessEmail)
	set(business, "website", f.businessWebsite)
	set(business, "country", f.businessCountry)
	set(business, "phone", f.businessPhone)
	if len(business) > 0 {
		body["business"] = business
	}

	return body
}

func (a *app) connectLinkCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "connect-link",
		Short: "A link where a client connects their own WhatsApp and Instagram",
		Long: `A connect link is a page you send your client. They connect WhatsApp and Instagram
there, and the channels land in the workspace. It works seven days.

Making one takes a live workspace key (abx_live_), a test key is refused. With a
live workspace key it is the key's own workspace. With an account key, name the
workspace with --workspace <id>: airbox workspaces list shows their ids.`,
		Args: cobra.NoArgs,
	}
	group.AddCommand(a.createConnectLinkCommand(), a.getConnectLinkCommand(), a.revokeConnectLinkCommand())

	return group
}

// connectLinkAddress is the path of the workspace's connect link and the credential for it.
func (a *app) connectLinkAddress(ctx context.Context, env string) (string, credential, error) {
	if a.workspace == "" {
		who := a.keyFor(env)
		if who.bearer == "" {
			return "", credential{}, noKey
		}

		return who.base + "/connect_link", who, nil
	}
	who, err := a.accountKeyFor()
	if err != nil {
		return "", credential{}, err
	}

	return who.base + "/account/workspaces/" + url.PathEscape(a.workspace) + "/connect_link", who, nil
}

type connectLink struct {
	URL               string   `json:"url"`
	ExpiresAt         string   `json:"expires_at"`
	ConnectedChannels []string `json:"connected_channels"`
}

func (a *app) showConnectLink(raw []byte, link connectLink) error {
	if a.json() {
		_, err := a.stdout.Write(append(bytes.TrimSpace(raw), '\n'))
		return err
	}
	fmt.Fprintln(a.stdout, link.URL)
	fmt.Fprintf(a.stderr, "Works until %s.\n", a.clockTime(link.ExpiresAt))
	if len(link.ConnectedChannels) > 0 {
		fmt.Fprintf(a.stderr, "Connected: %s.\n", strings.Join(link.ConnectedChannels, ", "))
	}

	return nil
}

func (a *app) createConnectLinkCommand() *cobra.Command {
	var env, idempotency string
	var f connectLinkFlags

	command := &cobra.Command{
		Use:   "create",
		Short: "Make the connect link and print its address",
		Long: `Makes the connect link and prints its address: send it to your client. A link
the workspace has already is replaced. The pre-fill flags set what the page shows
before the client starts, and each takes the API's field value.

Pass --idempotency-key to make a retry return the same link.`,
		Example: `  airbox connect-link create --language ru --business-name "Dostar Clinic"
  airbox connect-link create --workspace 0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := a.context(cmd)
			address, who, err := a.connectLinkAddress(ctx, env)
			if err != nil {
				return err
			}

			var link connectLink
			raw, err := a.callWith(ctx, http.MethodPost, address, who.bearer, f.body(), &link, idempotency)
			if err != nil {
				return err
			}

			return a.showConnectLink(raw, link)
		},
	}
	flags := command.Flags()
	flags.StringVar(&env, "env", ".env", "the project's .env file, read when no other key is set")
	flags.StringVar(&idempotency, "idempotency-key", "", "make it at most once for this key")
	flags.StringVar(&f.language, "language", "", "the page's language, ru or en")
	flags.StringVar(&f.displayName, "phone-display-name", "", "the display name of the number")
	flags.StringVar(&f.description, "phone-description", "", "the number's business description")
	flags.StringVar(&f.category, "phone-category", "", "the number's business category, such as HEALTH or RETAIL")
	flags.StringVar(&f.businessID, "business-id", "", "the client's Meta business id")
	flags.StringVar(&f.businessName, "business-name", "", "the client's business name")
	flags.StringVar(&f.businessEmail, "business-email", "", "the client's business email")
	flags.StringVar(&f.businessWebsite, "business-website", "", "the client's website")
	flags.StringVar(&f.businessCountry, "business-country", "", "the client's country code, such as KZ, or auto")
	flags.StringVar(&f.businessPhone, "business-phone", "", "the client's business phone")

	return command
}

func (a *app) getConnectLinkCommand() *cobra.Command {
	var env string

	command := &cobra.Command{
		Use:   "get",
		Short: "Show the connect link and what the client connected",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := a.context(cmd)
			address, who, err := a.connectLinkAddress(ctx, env)
			if err != nil {
				return err
			}

			var link connectLink
			raw, err := a.call(ctx, http.MethodGet, address, who.bearer, nil, &link)
			if err != nil {
				return err
			}

			return a.showConnectLink(raw, link)
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, read when no other key is set")

	return command
}

func (a *app) revokeConnectLinkCommand() *cobra.Command {
	var env string

	command := &cobra.Command{
		Use:   "revoke",
		Short: "Stop the connect link from working",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := a.context(cmd)
			address, who, err := a.connectLinkAddress(ctx, env)
			if err != nil {
				return err
			}
			if _, err := a.call(ctx, http.MethodDelete, address, who.bearer, nil, nil); err != nil {
				return err
			}
			a.say("Revoked the connect link.")

			return nil
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, read when no other key is set")

	return command
}
