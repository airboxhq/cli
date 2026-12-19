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
		Long: `A key works in its own workspace. An agent's sign-in works across the person's
account: pick one of its workspaces with --workspace.`,
		Args: cobra.NoArgs,
	}
	group.AddCommand(a.currentWorkspaceCommand(), a.listWorkspacesCommand(), a.createWorkspaceCommand())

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
		Long: `Lists the workspaces of the person's account with an agent's sign-in, or the key's
own workspace with a key.

It uses --api-key when given, then the project's agent sign-in, then a key from
AIRBOX_API_KEY, the project's .env or airbox login.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := a.context(cmd)
			who := a.keyFor(env)
			if a.apiKey == "" && hasAgent(env) {
				agent, err := a.agentFor(ctx, env)
				if err != nil {
					return err
				}
				who = agent
			}
			if who.bearer == "" {
				return errors.New("no API key: run airbox login, or set AIRBOX_API_KEY. A coding agent with none runs airbox signup")
			}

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

			rows := make([][]string, 0, len(page.Data))
			for _, each := range page.Data {
				steps := make([]string, 0, len(each.ToGoLive))
				for _, step := range left(each.ToGoLive) {
					steps = append(steps, step.short())
				}
				live := "no"
				if each.Live {
					live = "yes"
				}
				rows = append(rows, []string{each.ID, each.Name, live, orDash(strings.Join(steps, ", "))})
			}

			return a.table(nil, []string{"ID", "NAME", "LIVE", "LEFT TO GO LIVE"}, rows)
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file, to find its agent sign-in or its key")

	return command
}

func (a *app) createWorkspaceCommand() *cobra.Command {
	var env, idempotency string

	command := &cobra.Command{
		Use:   "create <name>",
		Short: "Make a workspace in the person's account",
		Long: `Makes a test workspace in the person's account with the project's agent sign-in.
Make a key in it with airbox keys create --workspace <id>.`,
		Example: `  airbox workspaces create "Shop staging"`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := a.context(cmd)
			agent, err := a.agentFor(ctx, env)
			if err != nil {
				return err
			}

			var created workspace
			raw, err := a.callWith(ctx, http.MethodPost, agent.base+"/account/workspaces", agent.bearer, map[string]string{"name": args[0]}, &created, idempotency)
			if err != nil {
				return err
			}
			if a.json() {
				_, err := a.stdout.Write(append(bytes.TrimSpace(raw), '\n'))
				return err
			}
			fmt.Fprintf(a.stdout, "Made workspace %s (%s).\n", created.Name, created.ID)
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
