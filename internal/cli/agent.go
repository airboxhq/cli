package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/airboxhq/airbox-go"
	"github.com/spf13/cobra"
)

// The grants of auth.md's user-claimed flow: the identity assertion buys tokens, the claim token polls for the claim.
const (
	jwtBearerGrant = "urn:ietf:params:oauth:grant-type:jwt-bearer"
	claimGrant     = "urn:workos:agent-auth:grant-type:claim"
	keyVariable    = "AIRBOX_API_KEY"
	baseVariable   = "AIRBOX_BASE_URL"
	// goLive names the command that shows the workspace and what is left to go live, in its one place.
	goLive = "workspaces current"
)

// The exit codes of airbox claim beside 0 and 1, so an agent that ran it in the background knows what to do next.
const (
	exitCodeExpired  = 3
	exitClaimExpired = 4
	exitRateLimited  = 5
	exitKeyInFile    = 6
)

// exitError ends a command with its own exit code.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }

func (e *exitError) Unwrap() error { return e.err }

// agentState is what airbox signup keeps for one project, outside it: never the key, which goes to the project's .env.
type agentState struct {
	RegistrationID   string        `json:"registration_id"`
	Name             string        `json:"name,omitempty"`
	BaseURL          string        `json:"base_url"`
	TokenEndpoint    string        `json:"token_endpoint"`
	ClaimEndpoint    string        `json:"claim_endpoint"`
	Assertion        string        `json:"identity_assertion"`
	AssertionExpires string        `json:"assertion_expires,omitempty"`
	ClaimToken       string        `json:"claim_token,omitempty"`
	ClaimBy          string        `json:"claim_token_expires,omitempty"`
	Attempt          *claimAttempt `json:"claim_attempt,omitempty"`
	// ClaimEmail is the email of the last claim started, for airbox claim --new to start the next one with.
	ClaimEmail string `json:"claim_email,omitempty"`
	// ClaimLang is the person's language the last claim started with, which the next one keeps.
	ClaimLang string `json:"claim_lang,omitempty"`
	ClaimedAt string `json:"claimed_at,omitempty"`
}

type claimAttempt struct {
	Email           string `json:"email"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"`
	ExpiresAt       string `json:"expires_at"`
}

func (c *claimAttempt) open(now time.Time) bool {
	expires, err := time.Parse(time.RFC3339, c.ExpiresAt)

	return err == nil && now.Before(expires)
}

// endpoints are where an agent signs up, found from the API itself.
type endpoints struct {
	identity string
	claim    string
	token    string
}

// oauthError is an answer from the sign-up, claim or token endpoints that refused.
type oauthError struct {
	status      int
	code        string
	description string
	requestID   string
	// reason says why a claim stopped: "expired" or "locked".
	reason string
}

func (e *oauthError) Error() string {
	if e.description != "" {
		return e.description
	}
	if e.code != "" {
		return e.code
	}

	return fmt.Sprintf("the server answered %d", e.status)
}

func (a *app) signupCommand() *cobra.Command {
	var name, env string
	var force bool

	command := &cobra.Command{
		Use:   "signup",
		Short: "Sign up as an agent and save a test key in the project's .env",
		Long: `Signs up for a workspace in test mode, the way auth.md's user-claimed flow
does, and saves a test key in the project's .env as AIRBOX_API_KEY. .env goes into
.gitignore. The claim token and the identity assertion stay in ~/.config/airbox,
outside the project, and no key or token is printed.

To go live, the person claims it first: run airbox claim with their email.
Unclaimed, it's deleted after 72 hours.

With a key in the file already it stops with exit code 6: name another file with
--env, or pass --force to sign up again and replace the key.

Prints plain lines, also to a pipe. Pass --json for JSON.`,
		Example: `  airbox signup --name "Claude Code, shop-backend"`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a.plain = true
			ctx := a.context(cmd)
			project, envPath, err := projectOf(env)
			if err != nil {
				return err
			}
			if current, _ := readEnvValue(envPath, keyVariable); current != "" && !force {
				return &exitError{exitKeyInFile, fmt.Errorf("%s already holds %s: name another file with --env <file>, or pass --force to sign up again and replace it", envPath, keyVariable)}
			}

			base := baseURL()
			found, err := a.discover(ctx, base)
			if err != nil {
				return err
			}

			body := map[string]string{"type": "anonymous"}
			if name = strings.TrimSpace(name); name != "" {
				body["name"] = name
			}
			var registration struct {
				RegistrationID    string `json:"registration_id"`
				IdentityAssertion string `json:"identity_assertion"`
				AssertionExpires  string `json:"assertion_expires"`
				ClaimToken        string `json:"claim_token"`
				ClaimTokenExpires string `json:"claim_token_expires"`
			}
			if err := a.postJSON(ctx, found.identity, body, &registration); err != nil {
				return signupRefusal(err)
			}

			state := agentState{
				RegistrationID:   registration.RegistrationID,
				Name:             name,
				BaseURL:          base,
				TokenEndpoint:    found.token,
				ClaimEndpoint:    found.claim,
				Assertion:        registration.IdentityAssertion,
				AssertionExpires: registration.AssertionExpires,
				ClaimToken:       registration.ClaimToken,
				ClaimBy:          registration.ClaimTokenExpires,
			}
			if _, err := saveAgent(project, &state); err != nil {
				return err
			}

			token, err := a.token(ctx, found.token, url.Values{"grant_type": {jwtBearerGrant}, "assertion": {state.Assertion}})
			if err != nil {
				return err
			}
			key, err := a.newKey(ctx, base, token.AccessToken, name)
			if err != nil {
				return err
			}
			if err := saveKey(envPath, key, base); err != nil {
				return err
			}

			if a.asJSON {
				return a.print(map[string]string{"registration_id": state.RegistrationID, "env": envPath, "variable": keyVariable, "mode": "test", "claim_by": state.ClaimBy})
			}
			fmt.Fprintf(a.stdout, "Signed up. Saved a test key to %s as %s.\n", envPath, keyVariable)
			fmt.Fprintf(a.stdout, "To go live, the person claims it first: ask for their email and run airbox claim <email>. Unclaimed, it's deleted at %s.\n", a.clockTime(state.ClaimBy))

			return nil
		},
	}
	command.Flags().StringVar(&name, "name", "", `who you are, your product and the project, such as "Claude Code, shop-backend"`)
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file")
	command.Flags().BoolVar(&force, "force", false, "sign up again though .env has a key")

	return command
}

func (a *app) claimCommand() *cobra.Command {
	var env string
	var fresh bool
	var lang string

	command := &cobra.Command{
		Use:   "claim [email]",
		Short: "Have the person claim this agent into their account",
		Long: `Starts the claim with the person's email, prints the link and the code, and then
the reply to the person, ready to copy: the link on a line of its own, the email in
bold, as the link works only for that address, and the code with the time it runs
out. They open the link, sign up or sign in with that email and no other, and type
the code. airbox claim waits for them, so run it in the background.

The workspace then moves into the person's account and the key in .env keeps
working. airbox claim keeps only the identity assertion the claim gave and forgets
the claim token.

Run it with no email after an interruption: it prints the same link and code again
and goes on waiting, or once the code ran out, still finishes the claim if the
person typed the code in time. It never asks for input.

--new ends the open claim and starts a fresh one with a new link and code, for the
email given or the last one. The old link and code stop working.

--lang sends the person's language, such as --lang ru, so the link and the pages
come in it. A new claim keeps it. With ru the reply lines come in Russian, in the
words of the Russian pages: send them as they are.

Exit codes: 0 claimed, 3 the code ran out or was typed wrong five times, as the
message says (run airbox claim --new for a new code), 4 nobody claimed the workspace
in time (run airbox signup again), 5 too many tries (wait a minute), 1 anything else.`,
		Example: `  airbox claim person@example.com
  airbox claim person@example.com --lang ru
  airbox claim --new`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a.plain = true
			ctx := a.context(cmd)
			project, envPath, err := projectOf(env)
			if err != nil {
				return err
			}
			state, err := loadAgent(project)
			if err != nil {
				return err
			}
			if state.ClaimedAt != "" {
				a.say("Already claimed at %s. Run airbox %s for what is left to go live.", a.clockTime(state.ClaimedAt), goLive)
				return nil
			}

			email := ""
			if len(args) == 1 {
				email = strings.TrimSpace(args[0])
			}
			attempt := state.Attempt
			if fresh && email == "" {
				email = state.ClaimEmail
				if email == "" && attempt != nil {
					email = attempt.Email
				}
				if email == "" {
					return errors.New("pass the person's email: airbox claim --new <email>")
				}
			}
			resume := !fresh && attempt != nil && attempt.open(a.now()) && (email == "" || strings.EqualFold(email, attempt.Email))
			if !resume && email == "" {
				// The server pays out a claim the person confirmed even after its code ran out, so ask before giving up.
				token, err := a.claimOnce(ctx, state)
				if attempt != nil && (token == nil && err == nil || claimEnded(err)) {
					state.Attempt = nil
					_, _ = saveAgent(project, state)
				}
				if err != nil {
					return err
				}
				if token != nil {
					return a.claimed(project, envPath, state, token)
				}
				if attempt != nil {
					return claimStopped("expired")
				}
				return errors.New("pass the person's email: airbox claim <email>")
			}
			if !resume {
				if lang == "" {
					lang = state.ClaimLang
				}
				started, err := a.startClaim(ctx, state, email, lang)
				var refused *oauthError
				if errors.As(err, &refused) && refused.code == "claimed_or_in_flight" {
					// The person confirmed already: the claim pays out on this poll unless a run before took it.
					if token, pollErr := a.claimOnce(ctx, state); pollErr == nil && token != nil {
						return a.claimed(project, envPath, state, token)
					}
				}
				if err != nil {
					return claimRefusal(err)
				}
				attempt = started
				state.Attempt = attempt
				state.ClaimEmail = email
				state.ClaimLang = lang
				if _, err := saveAgent(project, state); err != nil {
					return err
				}
			}

			if err := a.showClaim(attempt, state.ClaimLang); err != nil {
				return err
			}

			token, err := a.pollClaim(ctx, state, attempt)
			if err != nil {
				if claimEnded(err) {
					state.Attempt = nil
					_, _ = saveAgent(project, state)
				}
				return err
			}

			return a.claimed(project, envPath, state, token)
		},
	}
	command.Flags().StringVar(&env, "env", ".env", "the project's .env file")
	command.Flags().BoolVar(&fresh, "new", false, "end the open claim and start a fresh one with a new link and code")
	command.Flags().StringVar(&lang, "lang", "", "the person's language, such as ru, for the claim link and the pages")

	return command
}

// claimed keeps the assertion the claim paid out, once, and forgets the claim token. The key in .env keeps working.
func (a *app) claimed(project, envPath string, state *agentState, token *claimToken) error {
	state.Assertion = token.IdentityAssertion
	state.AssertionExpires = token.AssertionExpires
	state.ClaimToken = ""
	state.ClaimBy = ""
	state.Attempt = nil
	state.ClaimEmail = ""
	state.ClaimLang = ""
	state.ClaimedAt = a.now().UTC().Format(time.RFC3339)
	if _, err := saveAgent(project, state); err != nil {
		return err
	}

	if a.asJSON {
		return a.print(map[string]string{"status": "claimed", "env": envPath, "variable": keyVariable})
	}
	fmt.Fprintf(a.stdout, "Claimed. The workspace is in the person's account now, and the key in %s keeps working.\n", envPath)
	fmt.Fprintf(a.stdout, "Run airbox %s for what is left to go live.\n", goLive)

	return nil
}

// claimOnce asks for the claim's token once. It answers nil with no error when the person hasn't confirmed, the code
// ran out or the claim paid out before.
func (a *app) claimOnce(ctx context.Context, state *agentState) (*claimToken, error) {
	if state.ClaimToken == "" {
		return nil, nil
	}
	token, err := a.token(ctx, state.TokenEndpoint, url.Values{"grant_type": {claimGrant}, "claim_token": {state.ClaimToken}})
	if err == nil {
		if token.IdentityAssertion == "" {
			return nil, errors.New("the claim answered without an identity assertion")
		}
		return token, nil
	}
	var refused *oauthError
	if errors.As(err, &refused) && refused.status < 500 {
		if refused.status == http.StatusTooManyRequests {
			return nil, claimRefusal(err)
		}
		if refused.code == "expired_token" {
			return nil, claimStopped(refused.reason)
		}
		return nil, nil
	}

	return nil, err
}

// discover finds the sign-up endpoints from the API itself, as auth.md has an agent do: a call with no key names the
// resource's metadata, which names the authorization server, whose metadata lists them under agent_auth.
func (a *app) discover(ctx context.Context, base string) (endpoints, error) {
	var found endpoints
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/account", nil)
	if err != nil {
		return found, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := a.http().Do(request)
	if err != nil {
		return found, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<16))
	response.Body.Close()

	resource := resourceMetadata(response.Header.Values("WWW-Authenticate"))
	if response.StatusCode != http.StatusUnauthorized || resource == "" {
		return found, fmt.Errorf("%s does not say where an agent signs up (no resource_metadata on its 401)", base)
	}

	var protected struct {
		AuthorizationServers []string `json:"authorization_servers"`
	}
	if err := a.getJSON(ctx, resource, &protected); err != nil {
		return found, err
	}
	if len(protected.AuthorizationServers) == 0 {
		return found, fmt.Errorf("%s names no authorization server", resource)
	}

	var server struct {
		TokenEndpoint string `json:"token_endpoint"`
		AgentAuth     struct {
			IdentityEndpoint string `json:"identity_endpoint"`
			ClaimEndpoint    string `json:"claim_endpoint"`
		} `json:"agent_auth"`
	}
	metadata, err := serverMetadataURL(protected.AuthorizationServers[0])
	if err != nil {
		return found, err
	}
	if err := a.getJSON(ctx, metadata, &server); err != nil {
		return found, err
	}
	if server.AgentAuth.IdentityEndpoint == "" || server.AgentAuth.ClaimEndpoint == "" || server.TokenEndpoint == "" {
		return found, fmt.Errorf("%s offers no agent sign-up", metadata)
	}

	return endpoints{identity: server.AgentAuth.IdentityEndpoint, claim: server.AgentAuth.ClaimEndpoint, token: server.TokenEndpoint}, nil
}

var resourceMetadataPattern = regexp.MustCompile(`resource_metadata="([^"]+)"`)

func resourceMetadata(headers []string) string {
	for _, header := range headers {
		if match := resourceMetadataPattern.FindStringSubmatch(header); match != nil {
			return match[1]
		}
	}

	return ""
}

// serverMetadataURL is RFC 8414's address for an issuer: the well-known path goes before the issuer's own path.
func serverMetadataURL(issuer string) (string, error) {
	parsed, err := url.Parse(issuer)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("the authorization server %q is not a URL", issuer)
	}
	parsed.Path = "/.well-known/oauth-authorization-server" + strings.TrimRight(parsed.Path, "/")
	parsed.RawQuery = ""

	return parsed.String(), nil
}

func (a *app) startClaim(ctx context.Context, state *agentState, email, lang string) (*claimAttempt, error) {
	if state.ClaimToken == "" {
		return nil, errors.New("this project's sign-up has no claim token: run airbox signup again")
	}
	var started struct {
		ExpiresAt string `json:"expires_at"`
		Attempt   struct {
			UserCode        string `json:"user_code"`
			ExpiresIn       int    `json:"expires_in"`
			VerificationURI string `json:"verification_uri"`
			Interval        int    `json:"interval"`
		} `json:"claim_attempt"`
	}
	body := map[string]string{"claim_token": state.ClaimToken, "email": email}
	if lang = strings.TrimSpace(lang); lang != "" {
		body["ui_locales"] = lang
	}
	if err := a.postJSON(ctx, state.ClaimEndpoint, body, &started); err != nil {
		return nil, err
	}

	expires := started.ExpiresAt
	if _, err := time.Parse(time.RFC3339, expires); err != nil {
		expires = a.now().Add(time.Duration(started.Attempt.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	}

	return &claimAttempt{Email: email, UserCode: started.Attempt.UserCode, VerificationURI: started.Attempt.VerificationURI, Interval: started.Attempt.Interval, ExpiresAt: expires}, nil
}

// showClaim prints the link and the code, then the reply to the person ready to copy, in the same lines every time.
func (a *app) showClaim(attempt *claimAttempt, lang string) error {
	until, _, _ := strings.Cut(a.clockTime(attempt.ExpiresAt), " (")
	lines := []string{
		"Sign up or sign in as **" + attempt.Email + "**: the link works only for that address. A new account confirms the email first.",
		"Code: **" + attempt.UserCode + "**, until " + until + ".",
	}
	if russian(lang) {
		lines = []string{
			"Зарегистрируйтесь или войдите как **" + attempt.Email + "**: ссылка работает только для этого адреса. При регистрации сначала подтвердите почту по ссылке из письма.",
			"Код: **" + attempt.UserCode + "**, до " + a.untilInRussian(attempt.ExpiresAt) + ".",
		}
	}
	reply := strings.Join(append([]string{attempt.VerificationURI}, lines...), "\n")
	if a.asJSON {
		return a.print(map[string]any{"status": "waiting", "verification_uri": attempt.VerificationURI, "user_code": attempt.UserCode, "email": attempt.Email, "expires_at": attempt.ExpiresAt, "reply": reply})
	}
	fmt.Fprintf(a.stdout, "Claim link: %s\n", attempt.VerificationURI)
	fmt.Fprintf(a.stdout, "Code: %s\n", attempt.UserCode)
	fmt.Fprintf(a.stdout, "Waiting until %s. Reply with these lines, and say you'll report when it goes through:\n\n%s\n", a.clockTime(attempt.ExpiresAt), reply)

	return nil
}

// russian tells whether the claim's language is Russian. Like the server, the first of ru and en among the tags wins.
func russian(lang string) bool {
	for _, tag := range strings.Fields(strings.ToLower(lang)) {
		primary, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
		switch primary {
		case "ru":
			return true
		case "en":
			return false
		}
	}

	return false
}

var monthsInRussian = [...]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября", "октября", "ноября", "декабря"}

// untilInRussian is the code's last minute for a Russian reply: the time alone today, with the date otherwise.
func (a *app) untilInRussian(stamp string) string {
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return stamp
	}
	at, today := a.local(at)
	if !today {
		return fmt.Sprintf("%d %s %s", at.Day(), monthsInRussian[at.Month()-1], at.Format("15:04"))
	}

	return at.Format("15:04")
}

type claimToken struct {
	AccessToken       string `json:"access_token"`
	IdentityAssertion string `json:"identity_assertion"`
	AssertionExpires  string `json:"assertion_expires"`
}

// pollClaim asks for the claim's token every interval, five seconds slower on each slow_down, until the person types
// the code or the server refuses for good. Only the server says the code ran out: it pays out a claim the person
// confirmed in time even when the poll comes after the code's last minute.
func (a *app) pollClaim(ctx context.Context, state *agentState, attempt *claimAttempt) (*claimToken, error) {
	interval := time.Duration(max(attempt.Interval, 1)) * time.Second
	failures := 0

	for {
		if err := a.wait(ctx, interval); err != nil {
			return nil, err
		}

		token, err := a.token(ctx, state.TokenEndpoint, url.Values{"grant_type": {claimGrant}, "claim_token": {state.ClaimToken}})
		if err == nil {
			if token.IdentityAssertion == "" {
				return nil, errors.New("the claim answered without an identity assertion")
			}
			return token, nil
		}

		var refused *oauthError
		if !errors.As(err, &refused) || refused.status >= 500 {
			// The network or the server: try again a few times before giving up.
			if failures++; failures > 5 {
				return nil, err
			}
			continue
		}
		failures = 0
		switch {
		case refused.code == "authorization_pending":
		case refused.code == "slow_down", refused.status == http.StatusTooManyRequests:
			interval += 5 * time.Second
		case refused.code == "expired_token":
			return nil, claimStopped(refused.reason)
		default:
			return nil, fmt.Errorf("the claim stopped: %s", refused.Error())
		}
	}
}

// claimStopped says why the server stopped the claim, by the reason it gave: a new code, or a new sign-up when nobody
// claimed the workspace in time.
func claimStopped(reason string) error {
	why := "the code ran out or was typed wrong too often"
	switch reason {
	case "claim_expired":
		return &exitError{exitClaimExpired, errors.New(unclaimed)}
	case "expired":
		why = "the code ran out"
	case "locked":
		why = "the code was typed wrong five times"
	}

	return &exitError{exitCodeExpired, errors.New(why + ": run airbox claim --new for a new one")}
}

// claimEnded tells whether the claim can't go on: its code stopped, or nobody claimed the workspace in time.
func claimEnded(err error) bool {
	var stopped *exitError

	return errors.As(err, &stopped) && (stopped.code == exitCodeExpired || stopped.code == exitClaimExpired)
}

func signupRefusal(err error) error {
	var refused *oauthError
	if errors.As(err, &refused) && refused.status == http.StatusTooManyRequests {
		return &exitError{exitRateLimited, errors.New("too many sign-ups from this address: wait and try again later")}
	}

	return err
}

func claimRefusal(err error) error {
	var refused *oauthError
	if !errors.As(err, &refused) {
		return err
	}
	switch {
	case refused.status == http.StatusTooManyRequests:
		return &exitError{exitRateLimited, errors.New("too many claim tries: wait a minute and run airbox claim again")}
	case refused.code == "claim_expired":
		return &exitError{exitClaimExpired, errors.New(unclaimed)}
	case refused.code == "claimed_or_in_flight":
		return fmt.Errorf("a person already claimed this agent: run airbox %s", goLive)
	case refused.code == "invalid_claim_token":
		return errors.New("the server does not know this claim token: run airbox signup again")
	}

	return err
}

func (a *app) token(ctx context.Context, endpoint string, form url.Values) (*claimToken, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")

	var token claimToken
	if _, err := a.send(request, &token); err != nil {
		return nil, err
	}
	if token.AccessToken == "" {
		return nil, errors.New("the token endpoint answered without an access token")
	}

	return &token, nil
}

// newKey makes a test key with an agent's access token. POST /v1/keys shows its value this once.
func (a *app) newKey(ctx context.Context, base, accessToken, name string) (string, error) {
	if name == "" {
		name = "Agent key"
	}
	var created struct {
		Key string `json:"key"`
	}
	if _, err := a.call(ctx, http.MethodPost, base+"/keys", accessToken, map[string]string{"name": shorten(name, 80)}, &created); err != nil {
		return "", err
	}
	if mode(created.Key) != "test" {
		return "", errors.New("POST /v1/keys answered without a test key")
	}

	return created.Key, nil
}

// call sends to the API with a key or a token, and turns a refusal into the SDK's error, as the other commands get.
func (a *app) call(ctx context.Context, method, address, bearer string, body any, into any) ([]byte, error) {
	return a.callWith(ctx, method, address, bearer, body, into, "")
}

// callWith is call with an Idempotency-Key, so a retried POST does its work once.
func (a *app) callWith(ctx context.Context, method, address, bearer string, body any, into any, idempotency string) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(raw)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+bearer)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if idempotency != "" {
		request.Header.Set("Idempotency-Key", idempotency)
	}

	raw, err := a.send(request, into)
	var refused *oauthError
	if errors.As(err, &refused) {
		var answer struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &answer)
		if answer.Error.Message != "" {
			return raw, &airbox.Error{Status: refused.status, Code: answer.Error.Code, Message: answer.Error.Message, RequestID: refused.requestID}
		}
	}

	return raw, err
}

func (a *app) postJSON(ctx context.Context, address string, body any, into any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	_, err = a.send(request, into)

	return err
}

func (a *app) getJSON(ctx context.Context, address string, into any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	_, err = a.send(request, into)

	return err
}

// send reads a JSON answer into into, or an OAuth-style refusal into an oauthError.
func (a *app) send(request *http.Request, into any) ([]byte, error) {
	response, err := a.http().Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}

	if response.StatusCode >= 300 {
		var refusal struct {
			Error       any    `json:"error"`
			Description string `json:"error_description"`
			Reason      string `json:"reason"`
		}
		_ = json.Unmarshal(raw, &refusal)
		code, _ := refusal.Error.(string)

		return raw, &oauthError{status: response.StatusCode, code: code, description: refusal.Description, requestID: response.Header.Get("X-Request-Id"), reason: refusal.Reason}
	}
	if into != nil {
		if err := json.Unmarshal(raw, into); err != nil {
			return raw, fmt.Errorf("%s %s did not answer JSON", request.Method, request.URL.Redacted())
		}
	}

	return raw, nil
}

func baseURL() string {
	if base := os.Getenv(baseVariable); base != "" {
		return strings.TrimRight(base, "/")
	}

	return airbox.DefaultBaseURL
}

func (a *app) now() time.Time {
	if a.clock != nil {
		return a.clock()
	}

	return time.Now()
}

func (a *app) wait(ctx context.Context, interval time.Duration) error {
	if a.sleep != nil {
		return a.sleep(ctx, interval)
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// say prints a line for a person, or an object with it for --json.
func (a *app) say(format string, args ...any) {
	if a.asJSON {
		_ = a.print(map[string]string{"message": fmt.Sprintf(format, args...)})
		return
	}
	fmt.Fprintf(a.stdout, format+"\n", args...)
}

func orDash(text string) string {
	if text == "" {
		return "-"
	}

	return text
}

// projectOf is the project's folder, the one its .env is in, and that file's absolute path.
func projectOf(env string) (string, string, error) {
	if env == "" {
		env = ".env"
	}
	path, err := filepath.Abs(env)
	if err != nil {
		return "", "", err
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		path = filepath.Join(path, ".env")
	}

	return filepath.Dir(path), path, nil
}

func agentsPath() (string, error) {
	path, err := configPath()
	if err != nil {
		return "", err
	}

	return filepath.Join(filepath.Dir(path), "agents.json"), nil
}

func loadAgents() (map[string]*agentState, error) {
	agents := map[string]*agentState{}
	path, err := agentsPath()
	if err != nil {
		return agents, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return agents, nil
	}
	if err != nil {
		return agents, err
	}
	if err := json.Unmarshal(raw, &agents); err != nil {
		return map[string]*agentState{}, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}

	return agents, nil
}

func loadAgent(project string) (*agentState, error) {
	agents, err := loadAgents()
	if err != nil {
		return nil, err
	}
	state, ok := agents[project]
	if !ok || state == nil {
		return nil, fmt.Errorf("no sign-up for %s: run airbox signup first", project)
	}

	return state, nil
}

// saveAgent keeps the project's sign-up in agents.json beside config.json, readable by you only.
func saveAgent(project string, state *agentState) (string, error) {
	agents, err := loadAgents()
	if err != nil {
		return "", err
	}
	agents[project] = state
	path, err := agentsPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(agents, "", "  ")
	if err != nil {
		return "", err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, append(raw, '\n'), 0o600); err != nil {
		return "", err
	}

	return path, os.Rename(temporary, path)
}

// readEnvValue is a variable's value in a .env file, quotes taken off, or nothing.
func readEnvValue(path, name string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := envAssignment(strings.TrimRight(line, "\r"), name); ok {
			return value, nil
		}
	}

	return "", nil
}

func envAssignment(line, name string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
	key, value, found := strings.Cut(trimmed, "=")
	if !found || strings.TrimSpace(key) != name {
		return "", false
	}
	value = strings.TrimSpace(value)
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}

	return value, true
}

// writeEnvValue sets a variable in a .env file: in place when it is there, at the end otherwise, in the file's own line
// endings. A new file is readable by you only.
func writeEnvValue(path, name, value string) error {
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text := string(raw)
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}

	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	assignment := name + "=" + value
	replaced := false
	kept := lines[:0]
	for _, line := range lines {
		if _, ok := envAssignment(line, name); ok {
			if !replaced {
				kept = append(kept, assignment)
				replaced = true
			}
			continue
		}
		kept = append(kept, line)
	}
	if !replaced {
		kept = append(kept, assignment)
	}

	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	return os.WriteFile(path, []byte(strings.Join(kept, newline)+newline), mode)
}

// saveKey writes a test key into the project's .env, with the API's address when it is not the default one, so a key
// for a local or staging server always carries its server, and keeps .env out of git.
func saveKey(envPath, key, base string) error {
	if err := writeEnvValue(envPath, keyVariable, key); err != nil {
		return err
	}
	if base != airbox.DefaultBaseURL {
		if err := writeEnvValue(envPath, baseVariable, base); err != nil {
			return err
		}
	}

	return ignoreFile(envPath)
}

// ignoreFile adds a file to the .gitignore beside it, unless a pattern there already covers it.
func ignoreFile(path string) error {
	name := filepath.Base(path)
	ignore := filepath.Join(filepath.Dir(path), ".gitignore")
	raw, err := os.ReadFile(ignore)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	text := string(raw)
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		pattern := strings.TrimPrefix(strings.TrimSpace(line), "/")
		if pattern == "" || strings.HasPrefix(pattern, "#") || strings.HasPrefix(pattern, "!") {
			continue
		}
		if matched, _ := filepath.Match(pattern, name); matched {
			return nil
		}
	}

	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += newline
	}

	return os.WriteFile(ignore, []byte(text+name+newline), 0o644)
}
