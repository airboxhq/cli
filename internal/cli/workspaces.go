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

// noAgent is what a command that only an agent's sign-in can run says without one. A person with an account makes
// keys and workspaces in the customer area: airbox signup would make them a workspace they don't want.
var noAgent = errors.New("this needs an agent's sign-in. A coding agent gets one with airbox signup and airbox claim. To make a key or a workspace yourself, use the customer area")

// goLiveStep is one of the steps left before real messages go: the agent's to do with an endpoint, or the person's
// with a page.
type goLiveStep struct {
	Step        string  `json:"step"`
	Done        bool    `json:"done"`
	By          string  `json:"by"`
	Description string  `json:"description"`
	URL         *string `json:"url"`
	Endpoint    *string `json:"endpoint"`
}

type workspace struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Live     bool         `json:"live"`
	ToGoLive []goLiveStep `json:"to_go_live"`
}

// claimStep names the command that claims the workspace, the one step that is the CLI's own.
const claimStep = "airbox claim <email>"

func (s goLiveStep) line() string {
	if s.Step == "claim" {
		return "The person claims the workspace with their email: " + claimStep
	}
	switch {
	case s.URL != nil && *s.URL != "":
		return s.Description + ": " + *s.URL
	case s.Endpoint != nil && *s.Endpoint != "":
		return s.Description + ": " + *s.Endpoint
	}

	return s.Description
}

func (s goLiveStep) short() string {
	if s.Step == "claim" {
		return claimStep
	}

	return s.Step
}

func left(steps []goLiveStep) []goLiveStep {
	var open []goLiveStep
	for _, step := range steps {
		if !step.Done {
			open = append(open, step)
		}
	}

	return open
}

// credential is what a command sends as its bearer and where: a key, or an agent's access token for its account.
type credential struct {
	bearer string
	base   string
	agent  bool
}

// keyFor is a key and its API: --api-key, AIRBOX_API_KEY, the project's .env with its AIRBOX_BASE_URL, then the key
// airbox login saved.
func (a *app) keyFor(env string) credential {
	if a.apiKey != "" {
		return credential{bearer: a.apiKey, base: baseURL()}
	}
	if key := os.Getenv(keyVariable); key != "" {
		return credential{bearer: key, base: baseURL()}
	}
	if _, envPath, err := projectOf(env); err == nil {
		if key, _ := readEnvValue(envPath, keyVariable); key != "" {
			base := baseURL()
			if os.Getenv(baseVariable) == "" {
				if fromEnv, _ := readEnvValue(envPath, baseVariable); fromEnv != "" {
					base = strings.TrimRight(fromEnv, "/")
				}
			}
			return credential{bearer: key, base: base}
		}
	}

	return credential{bearer: loadConfig().APIKey, base: baseURL()}
}

// agentFor trades the project's saved identity assertion for an access token, which it keeps nowhere.
func (a *app) agentFor(ctx context.Context, env string) (credential, error) {
	project, _, err := projectOf(env)
	if err != nil {
		return credential{}, err
	}
	state, err := loadAgent(project)
	if err != nil {
		return credential{}, noAgent
	}
	token, err := a.token(ctx, state.TokenEndpoint, url.Values{"grant_type": {jwtBearerGrant}, "assertion": {state.Assertion}})
	var refused *oauthError
	if errors.As(err, &refused) && refused.code == "invalid_grant" {
		return credential{}, fmt.Errorf("the agent's sign-in no longer works: %s", refused.Error())
	}
	if err != nil {
		return credential{}, err
	}

	return credential{bearer: token.AccessToken, base: state.BaseURL, agent: true}, nil
}

// hasAgent tells whether the project has an agent's sign-in saved.
func hasAgent(env string) bool {
	project, _, err := projectOf(env)
	if err != nil {
		return false
	}
	_, err = loadAgent(project)

	return err == nil
}

func (a *app) workspacesCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "workspaces",
		Short: "Your workspaces and what each needs to go live",
		Long: `A workspace key works in its own workspace. An account key (airbox login with
abx_acct_, or AIRBOX_ACCOUNT_KEY) and an agent's sign-in work across the person's
account: pick one of its workspaces with --workspace.`,
		Args: cobra.NoArgs,
	}
	group.AddCommand(a.currentWorkspaceCommand(), a.listWorkspacesCommand(), a.getWorkspaceCommand(), a.createWorkspaceCommand())

	return group
}

func (a *app) currentWorkspaceCommand() *cobra.Command {
	var env string

	command := &cobra.Command{
		Use:   "current",
		Short: "The workspace this key works in, and what is left to go live",
		Long: `Shows the workspace this key works in and whether the key is a test or a live one,
then the steps left before real messages go, each with the page where the person
does it. With nothing left it shows only the workspace.

The key comes from --api-key, AIRBOX_API_KEY, the project's .env or airbox login.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			key := a.keyFor(env)
			if key.bearer == "" {
				return errors.New("no API key: run airbox login, or set AIRBOX_API_KEY. A coding agent with none runs airbox signup")
			}

			var account struct {
				Workspace struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"workspace"`
				ToGoLive []goLiveStep `json:"to_go_live"`
			}
			raw, err := a.call(a.context(cmd), http.MethodGet, key.base+"/workspace", key.bearer, nil, &account)
			if err != nil {
				return err
			}
			if a.json() {
				_, err := a.stdout.Write(append(bytes.TrimSpace(raw), '\n'))
				return err
			}

			fmt.Fprintf(a.stdout, "Workspace: %s (%s), %s key\n", account.Workspace.Name, account.Workspace.ID, orDash(mode(key.bearer)))
			open := left(account.ToGoLive)
			if len(open) == 0 {
				return nil
			}
			fmt.Fprintln(a.stdout, "To go live:")
			for number, step := range open {
				fmt.Fprintf(a.stdout, "  %d. %s\n", number+1, step.line())
			}

			return nil
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, read when no other key is set")

	return command
}

func (a *app) listWorkspacesCommand() *cobra.Command {
	var env string

	command := &cobra.Command{
		Use:   "list",
		Short: "Every workspace you work in, and what each needs to go live",
		Long: `Lists the workspaces of the person's account with an account key or an agent's
sign-in. With only a workspace key it lists that one workspace.

It uses an account key from --api-key, AIRBOX_ACCOUNT_KEY, then the project's
agent sign-in, then the account key airbox login saved. With none of them it
uses the workspace key from --api-key, AIRBOX_API_KEY, the project's .env or
airbox login.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := a.context(cmd)
			if a.apiKey == "" || isAccountKey(a.apiKey) {
				who, err := a.accountFor(ctx, env)
				if err == nil {
					return a.listAccount(ctx, who)
				}
				if !errors.Is(err, noAccountKey) {
					return err
				}
			}

			return a.listOwn(ctx, env)
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, to find its agent sign-in or its key")

	return command
}

func (a *app) listAccount(ctx context.Context, who credential) error {
	var page struct {
		Data []workspace `json:"data"`
	}
	raw, err := a.call(ctx, http.MethodGet, who.base+"/account/workspaces", who.bearer, nil, &page)
	if err != nil {
		return err
	}
	if a.json() {
		_, err := a.stdout.Write(append(bytes.TrimSpace(raw), '\n'))
		return err
	}

	return a.workspaceTable(page.Data)
}

// listOwn is the one workspace a workspace key works in, in the shape the account's list has.
func (a *app) listOwn(ctx context.Context, env string) error {
	key := a.keyFor(env)
	if key.bearer == "" {
		return errors.New("no key: run airbox login, or set AIRBOX_API_KEY or AIRBOX_ACCOUNT_KEY. A coding agent with none runs airbox signup")
	}

	var current struct {
		Workspace struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"workspace"`
		Live     bool         `json:"live"`
		ToGoLive []goLiveStep `json:"to_go_live"`
	}
	if _, err := a.call(ctx, http.MethodGet, key.base+"/workspace", key.bearer, nil, &current); err != nil {
		return err
	}
	own := workspace{ID: current.Workspace.ID, Name: current.Workspace.Name, Live: current.Live, ToGoLive: current.ToGoLive}
	if a.json() {
		return a.print(map[string]any{"data": []workspace{own}, "has_more": false})
	}

	return a.workspaceTable([]workspace{own})
}

func (a *app) workspaceTable(workspaces []workspace) error {
	rows := make([][]string, 0, len(workspaces))
	for _, each := range workspaces {
		steps := make([]string, 0, len(each.ToGoLive))
		for _, step := range left(each.ToGoLive) {
			steps = append(steps, step.short())
		}
		rows = append(rows, []string{each.ID, each.Name, yesNo(each.Live), orDash(strings.Join(steps, ", "))})
	}

	return a.table(nil, []string{"ID", "NAME", "LIVE", "LEFT TO GO LIVE"}, rows)
}

func (a *app) createWorkspaceCommand() *cobra.Command {
	var env, idempotency string

	command := &cobra.Command{
		Use:   "create <name>",
		Short: "Make a workspace in the person's account",
		Long: `Makes a workspace in the account with an account key or the project's agent
sign-in.

With an account key the workspace gets a live and a test key, and they are
printed once: the CLI saves none, so copy them now. An agent's workspace is a test
one: make its key with airbox keys create --workspace <id>.`,
		Example: `  airbox workspaces create "Shop staging"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := a.context(cmd)
			who, err := a.accountFor(ctx, env)
			if err != nil {
				return err
			}

			var created struct {
				workspace
				keysOfCreated
			}
			raw, err := a.callWith(ctx, http.MethodPost, who.base+"/account/workspaces", who.bearer, map[string]string{"name": args[0]}, &created, idempotency)
			if err != nil {
				return err
			}
			if a.json() {
				_, err := a.stdout.Write(append(bytes.TrimSpace(raw), '\n'))
				return err
			}
			fmt.Fprintf(a.stdout, "Made workspace %s (%s).\n", created.Name, created.ID)
			if created.Keys != nil {
				fmt.Fprintln(a.stdout, "Its keys, shown this once and saved nowhere. Copy them now:")
				fmt.Fprintf(a.stdout, "  live: %s\n  test: %s\n", created.Keys.Live.Key, created.Keys.Test.Key)
				return nil
			}
			if !who.agent {
				fmt.Fprintln(a.stdout, "A call with this idempotency key made it before, and its keys were shown then.")
				return nil
			}
			fmt.Fprintf(a.stdout, "Make its key with: airbox keys create --workspace %s\n", created.ID)

			return nil
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, to find its agent sign-in")
	command.Flags().StringVar(&idempotency, "idempotency-key", "", "make it at most once for this key")

	return command
}

func (a *app) keysCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "keys",
		Short: "Make a test key for the project",
		Args:  cobra.NoArgs,
	}
	group.AddCommand(a.createKeyCommand())

	return group
}

func (a *app) createKeyCommand() *cobra.Command {
	var env, name string
	var force bool

	command := &cobra.Command{
		Use:   "create",
		Short: "Make a test key and save it in the project's .env",
		Long: `Makes a test key with the project's agent sign-in and saves it as AIRBOX_API_KEY
in .env, or the file --env names. The key is never printed. With several
workspaces in the account, name one with --workspace: airbox workspaces list shows
their ids.

When the file holds a key already it makes none and stops: save the new key in
another file with --env, such as one for each client, or pass --force to replace it.

Exit codes: 0 saved, 6 the file holds a key already, 1 anything else.`,
		Example: `  airbox keys create --workspace 0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e --env .env.shop`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := a.context(cmd)
			_, envPath, err := projectOf(env)
			if err != nil {
				return err
			}
			if current, _ := readEnvValue(envPath, keyVariable); current != "" && !force {
				return &exitError{exitKeyInFile, fmt.Errorf("%s already holds %s: save the new key in another file with --env <file>, or pass --force to replace it", envPath, keyVariable)}
			}
			agent, err := a.agentFor(ctx, env)
			if err != nil {
				return err
			}
			if name == "" {
				if project, _, err := projectOf(env); err == nil {
					if state, err := loadAgent(project); err == nil {
						name = state.Name
					}
				}
			}

			key, err := a.newKey(ctx, agent.base, agent.bearer, name)
			if err != nil {
				return err
			}
			if err := saveKey(envPath, key, agent.base); err != nil {
				return err
			}

			if a.json() {
				return a.print(map[string]string{"env": envPath, "variable": keyVariable, "mode": "test", "workspace": a.workspace})
			}
			where := ""
			if a.workspace != "" {
				where = " for workspace " + a.workspace
			}
			fmt.Fprintf(a.stdout, "Saved a test key%s to %s as %s.\n", where, envPath, keyVariable)

			return nil
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file")
	command.Flags().StringVar(&name, "name", "", "the key's name, the agent's own by default")
	command.Flags().BoolVar(&force, "force", false, "replace the key the file holds")

	return command
}
