package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

// zone stands in for the computer's time zone, five hours ahead of UTC.
var zone = time.FixedZone("", 5*60*60)

// agentAPI stands in for the API and its authorization server, which lives under /area so discovery has to follow
// RFC 8414 for an issuer with a path.
type agentAPI struct {
	t      *testing.T
	server *httptest.Server

	mu         sync.Mutex
	identity   map[string]any
	claims     []map[string]any
	keyTokens  []string
	keys       []string
	polls      []func(w http.ResponseWriter)
	claimReply func(w http.ResponseWriter)
	account    string
	calls      []string
	workspaces string
	bearers    []string
	headers    []http.Header
	created    map[string]any
	keyRefusal string
	// listen answers /v1/webhooks/listen, for airbox webhooks listen with the agent's sign-in.
	listen http.HandlerFunc
}

func newAgentAPI(t *testing.T) *agentAPI {
	t.Helper()
	api := &agentAPI{t: t, keys: []string{"abx_test_first", "abx_test_second"}}
	api.server = httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(api.server.Close)

	return api
}

func (api *agentAPI) serve(w http.ResponseWriter, r *http.Request) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.calls = append(api.calls, r.Method+" "+r.URL.Path)
	url := api.server.URL
	w.Header().Set("Content-Type", "application/json")

	switch r.Method + " " + r.URL.Path {
	case "GET /v1/account":
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+url+`/.well-known/oauth-protected-resource/v1"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"No key."}}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer abx_test_saved" {
			api.t.Errorf("GET /v1/account with %q", r.Header.Get("Authorization"))
		}
		_, _ = io.WriteString(w, api.account)
	case "GET /.well-known/oauth-protected-resource/v1":
		_, _ = io.WriteString(w, `{"resource":"`+url+`/v1","authorization_servers":["`+url+`/area"]}`)
	case "GET /.well-known/oauth-authorization-server/area":
		_, _ = io.WriteString(w, `{"issuer":"`+url+`/area","token_endpoint":"`+url+`/area/oauth/token","agent_auth":{"identity_endpoint":"`+url+`/area/agent/identity","claim_endpoint":"`+url+`/area/agent/identity/claim","identity_types_supported":["anonymous"]}}`)
	case "POST /area/agent/identity":
		_ = json.NewDecoder(r.Body).Decode(&api.identity)
		_, _ = io.WriteString(w, `{"registration_id":"0199c5e2-6a29-7b40-8e0d-2f1c3acffb3c","registration_type":"anonymous","identity_assertion":"assertion-before","assertion_expires":"2027-01-11T12:00:00Z","pre_claim_scopes":["test:keys:write"],"claim_url":"`+url+`/area/agent/claim","claim_token":"claim-secret","claim_token_expires":"2026-12-15T12:00:00Z","post_claim_scopes":["test:keys:write"]}`)
	case "POST /area/oauth/token":
		_ = r.ParseForm()
		switch r.Form.Get("grant_type") {
		case jwtBearerGrant:
			if r.Form.Get("assertion") != "assertion-before" {
				api.t.Errorf("traded assertion %q", r.Form.Get("assertion"))
			}
			_, _ = io.WriteString(w, `{"token_type":"Bearer","expires_in":3600,"access_token":"token-before"}`)
		case claimGrant:
			if r.Form.Get("claim_token") != "claim-secret" {
				api.t.Errorf("polled with %q", r.Form.Get("claim_token"))
			}
			if len(api.polls) == 0 {
				api.t.Errorf("polled once too often")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			poll := api.polls[0]
			api.polls = api.polls[1:]
			poll(w)
		default:
			api.t.Errorf("grant %q", r.Form.Get("grant_type"))
		}
	case "POST /area/agent/identity/claim":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		api.claims = append(api.claims, body)
		if api.claimReply != nil {
			api.claimReply(w)
			return
		}
		_, _ = io.WriteString(w, `{"registration_id":"0199c5e2-6a29-7b40-8e0d-2f1c3acffb3c","claim_attempt_id":"a1","status":"initiated","expires_at":"2026-12-12T12:10:00Z","claim_attempt":{"user_code":"482915","expires_in":600,"verification_uri":"`+url+`/area/agent/claim/abc123","interval":5}}`)
	case "GET /v1/workspaces":
		api.bearers = append(api.bearers, r.Header.Get("Authorization"))
		api.headers = append(api.headers, r.Header.Clone())
		_, _ = io.WriteString(w, api.workspaces)
	case "POST /v1/workspaces":
		api.bearers = append(api.bearers, r.Header.Get("Authorization"))
		api.headers = append(api.headers, r.Header.Clone())
		_ = json.NewDecoder(r.Body).Decode(&api.created)
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"w2","name":"Shop staging","live":false,"to_go_live":[]}`)
	case "POST /v1/keys":
		api.keyTokens = append(api.keyTokens, r.Header.Get("Authorization"))
		api.headers = append(api.headers, r.Header.Clone())
		if api.keyRefusal != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"code":"`+api.keyRefusal+`","message":"Name the workspace in the Workspace header: your account runs 2."}}`)
			return
		}
		key := api.keys[0]
		api.keys = api.keys[1:]
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"k1","name":"Claude Code, shop-backend","mode":"test","key":"`+key+`","created_at":"2026-12-12T12:00:00Z"}`)
	default:
		if api.listen != nil && strings.HasPrefix(r.URL.Path, "/v1/webhooks/listen") {
			api.headers = append(api.headers, r.Header.Clone())
			api.listen(w, r)
			return
		}
		api.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func refuse(status int, code string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":"`+code+`","error_description":"Refused: `+code+`."}`)
	}
}

// refuseBecause answers a stopped claim as the server does, with the reason beside the code.
func refuseBecause(status int, code, reason string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":"`+code+`","error_description":"Refused: `+code+`.","reason":"`+reason+`"}`)
	}
}

func claimed(w http.ResponseWriter) {
	_, _ = io.WriteString(w, `{"token_type":"Bearer","expires_in":3600,"access_token":"token-after","identity_assertion":"assertion-after","assertion_expires":"2027-01-11T12:00:00Z","scope":"test:keys:write"}`)
}

// agentRun runs the CLI with config as its config folder, a fixed clock, and the waits it asks for recorded.
func agentRun(t *testing.T, api *agentAPI, config string, tty bool, waits *[]time.Duration, args ...string) result {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("AIRBOX_BASE_URL", api.server.URL+"/v1")
	t.Setenv("AIRBOX_API_KEY", "")

	var stdout, stderr bytes.Buffer
	a := &app{version: "1.2.3", stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, tty: tty, clock: func() time.Time { return now }, zone: zone, sleep: func(_ context.Context, d time.Duration) error {
		if waits != nil {
			*waits = append(*waits, d)
		}
		return nil
	}}
	code := a.run(args)

	return result{stdout.String(), stderr.String(), code}
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(raw)
}

func savedAgent(t *testing.T, config, project string) agentState {
	t.Helper()
	var agents map[string]agentState
	if err := json.Unmarshal([]byte(read(t, filepath.Join(config, "airbox", "agents.json"))), &agents); err != nil {
		t.Fatal(err)
	}

	return agents[project]
}

func signedUp(t *testing.T, api *agentAPI) (config, project string) {
	t.Helper()
	config, project = t.TempDir(), t.TempDir()
	if got := agentRun(t, api, config, false, nil, "signup", "--name", "Claude Code, shop-backend", "--env", filepath.Join(project, ".env")); got.code != 0 {
		t.Fatalf("signup: %+v", got)
	}

	return config, project
}

func TestSignupFindsTheEndpointsFromTheAPIAndPutsOnlyTheKeyInTheProject(t *testing.T) {
	api := newAgentAPI(t)
	config, project := t.TempDir(), t.TempDir()
	env := filepath.Join(project, ".env")

	got := agentRun(t, api, config, false, nil, "signup", "--name", "Claude Code, shop-backend", "--env", env)

	if got.code != 0 || !strings.Contains(got.stdout, "Saved a test key to "+env+" as AIRBOX_API_KEY.") || !strings.Contains(got.stdout, "airbox claim <email>") {
		t.Fatalf("got %+v", got)
	}
	for _, secret := range []string{"abx_test_first", "token-before", "assertion-before", "claim-secret"} {
		if strings.Contains(got.stdout+got.stderr, secret) {
			t.Errorf("printed %s", secret)
		}
	}
	if api.identity["type"] != "anonymous" || api.identity["name"] != "Claude Code, shop-backend" {
		t.Errorf("signed up with %v", api.identity)
	}
	if len(api.keyTokens) != 1 || api.keyTokens[0] != "Bearer token-before" {
		t.Errorf("made keys with %v", api.keyTokens)
	}
	if read(t, env) != "AIRBOX_API_KEY=abx_test_first\nAIRBOX_BASE_URL="+api.server.URL+"/v1\n" {
		t.Errorf(".env is %q", read(t, env))
	}
	if read(t, filepath.Join(project, ".gitignore")) != ".env\n" {
		t.Errorf(".gitignore is %q", read(t, filepath.Join(project, ".gitignore")))
	}

	state := savedAgent(t, config, project)
	if state.ClaimToken != "claim-secret" || state.Assertion != "assertion-before" || state.ClaimEndpoint != api.server.URL+"/area/agent/identity/claim" || state.TokenEndpoint != api.server.URL+"/area/oauth/token" {
		t.Errorf("kept %+v", state)
	}
	if info, err := os.Stat(filepath.Join(config, "airbox", "agents.json")); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("agents.json is %v, %v", info, err)
	}
	if info, _ := os.Stat(env); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf(".env is %v", info.Mode())
	}
}

func TestSignupStopsWhenTheAPIDoesNotSayWhereAgentsSignUp(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AIRBOX_BASE_URL", server.URL+"/v1")
	var stdout, stderr bytes.Buffer
	a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr}

	code := a.run([]string{"signup", "--env", filepath.Join(t.TempDir(), ".env")})

	if code != 1 || !strings.Contains(stderr.String(), "no resource_metadata") || strings.HasPrefix(stderr.String(), "{") {
		t.Fatalf("got %d %q", code, stderr.String())
	}
}

func TestSignupLeavesAKeyInEnvAloneUnlessForced(t *testing.T) {
	api := newAgentAPI(t)
	config, project := t.TempDir(), t.TempDir()
	env := filepath.Join(project, ".env")
	_ = os.WriteFile(env, []byte("APP_NAME=shop\nAIRBOX_API_KEY=abx_test_old\n"), 0o644)

	got := agentRun(t, api, config, false, nil, "signup", "--env", env)

	if got.code != exitKeyInFile || !strings.Contains(got.stderr, "--env <file>") || !strings.Contains(got.stderr, "--force") || len(api.calls) != 0 {
		t.Fatalf("got %+v after %v", got, api.calls)
	}

	got = agentRun(t, api, config, false, nil, "signup", "--env", env, "--force")

	if got.code != 0 || read(t, env) != "APP_NAME=shop\nAIRBOX_API_KEY=abx_test_first\nAIRBOX_BASE_URL="+api.server.URL+"/v1\n" {
		t.Fatalf("got %+v, .env %q", got, read(t, env))
	}
	if info, _ := os.Stat(env); runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
		t.Errorf(".env became %v", info.Mode())
	}
}

func TestEnvAndGitignoreKeepTheirLinesAndLineEndings(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")

	_ = os.WriteFile(env, []byte("FOO=1\r\nexport AIRBOX_API_KEY=\"abx_test_old\"\r\nBAR=2"), 0o600)
	if value, _ := readEnvValue(env, keyVariable); value != "abx_test_old" {
		t.Errorf("read %q", value)
	}
	if err := writeEnvValue(env, keyVariable, "abx_test_new"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, env); got != "FOO=1\r\nAIRBOX_API_KEY=abx_test_new\r\nBAR=2\r\n" {
		t.Errorf("replaced into %q", got)
	}

	_ = os.WriteFile(env, []byte("FOO=1\r\n# AIRBOX_API_KEY=commented\r\n"), 0o600)
	_ = writeEnvValue(env, keyVariable, "abx_test_new")
	if got := read(t, env); got != "FOO=1\r\n# AIRBOX_API_KEY=commented\r\nAIRBOX_API_KEY=abx_test_new\r\n" {
		t.Errorf("appended into %q", got)
	}

	ignore := filepath.Join(dir, ".gitignore")
	_ = os.WriteFile(ignore, []byte("node_modules\r\n/.env*\r\n"), 0o644)
	_ = ignoreFile(env)
	if got := read(t, ignore); got != "node_modules\r\n/.env*\r\n" {
		t.Errorf("a covered .env changed .gitignore to %q", got)
	}
	_ = os.WriteFile(ignore, []byte("node_modules\r\n!.env.example"), 0o644)
	_ = ignoreFile(env)
	if got := read(t, ignore); got != "node_modules\r\n!.env.example\r\n.env\r\n" {
		t.Errorf("added into %q", got)
	}
}

func TestClaimPrintsTheLinkAndCodeWaitsThroughPendingAndSlowDownAndKeepsTheKey(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.polls = []func(http.ResponseWriter){refuse(400, "authorization_pending"), refuse(400, "slow_down"), refuse(400, "authorization_pending"), claimed}
	var waits []time.Duration

	got := agentRun(t, api, config, false, &waits, "claim", "person@shop.kz", "--env", filepath.Join(project, ".env"))

	want := "Claim link: " + api.server.URL + "/area/agent/claim/abc123\nCode: 482915\n"
	reply := "Reply with these lines, and say you'll report when it goes through:\n\n" + api.server.URL + "/area/agent/claim/abc123\nSign up or sign in as **person@shop.kz**: the link works only for that address. A new account confirms the email first.\nCode: **482915**, until 17:10.\n"
	if got.code != 0 || !strings.HasPrefix(got.stdout, want) || !strings.Contains(got.stdout, reply) || !strings.Contains(got.stdout, "keeps working") {
		t.Fatalf("got %+v", got)
	}
	if len(api.claims) != 1 || api.claims[0]["email"] != "person@shop.kz" || api.claims[0]["claim_token"] != "claim-secret" {
		t.Errorf("claimed with %v", api.claims)
	}
	if strings.Join(durations(waits), " ") != "5s 5s 10s 10s" {
		t.Errorf("waited %v", waits)
	}
	if len(api.keyTokens) != 1 {
		t.Errorf("made keys with %v", api.keyTokens)
	}
	if read(t, filepath.Join(project, ".env")) != "AIRBOX_API_KEY=abx_test_first\nAIRBOX_BASE_URL="+api.server.URL+"/v1\n" {
		t.Errorf(".env is %q", read(t, filepath.Join(project, ".env")))
	}
	state := savedAgent(t, config, project)
	if state.ClaimToken != "" || state.Attempt != nil || state.Assertion != "assertion-after" || state.ClaimedAt == "" {
		t.Errorf("kept %+v", state)
	}
	if strings.Contains(read(t, filepath.Join(config, "airbox", "agents.json")), "assertion-before") {
		t.Error("kept the first assertion")
	}

	again := agentRun(t, api, config, false, nil, "claim", "--env", filepath.Join(project, ".env"))
	if again.code != 0 || !strings.Contains(again.stdout, "Already claimed") || len(api.claims) != 1 {
		t.Errorf("a second claim got %+v", again)
	}
}

func TestClaimWithNoEmailShowsTheOpenAttemptAgainWithoutStartingANewOne(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")
	api.polls = []func(http.ResponseWriter){refuse(500, "server_error"), refuse(400, "expired_token")}

	first := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--env", env)
	if first.code != exitCodeExpired || !strings.Contains(first.stderr, "run airbox claim --new for a new one") || savedAgent(t, config, project).Attempt != nil {
		t.Fatalf("an expired code got %+v", first)
	}

	api.polls = []func(http.ResponseWriter){refuse(400, "authorization_pending")}
	api.claimReply = nil
	ctx, cancel := context.WithCancel(context.Background())
	interrupted := agentRunContext(t, api, config, ctx, cancel, "claim", "person@shop.kz", "--env", env)
	if interrupted.code != 1 || len(api.claims) != 2 {
		t.Fatalf("the interrupted claim got %+v", interrupted)
	}

	api.polls = []func(http.ResponseWriter){claimed}
	resumed := agentRun(t, api, config, false, nil, "claim", "--env", env)

	if resumed.code != 0 || len(api.claims) != 2 || !strings.HasPrefix(resumed.stdout, "Claim link: "+api.server.URL+"/area/agent/claim/abc123\nCode: 482915\n") {
		t.Fatalf("resumed with %+v after %d claims", resumed, len(api.claims))
	}
}

// agentRunFrom runs the CLI with a clock that starts at start and moves on by each wait it asks for.
func agentRunFrom(t *testing.T, api *agentAPI, config string, start time.Time, args ...string) result {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("AIRBOX_BASE_URL", api.server.URL+"/v1")
	t.Setenv("AIRBOX_API_KEY", "")

	clock := start
	var stdout, stderr bytes.Buffer
	a := &app{version: "1.2.3", stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, clock: func() time.Time { return clock }, zone: zone, sleep: func(_ context.Context, d time.Duration) error {
		clock = clock.Add(d)
		return nil
	}}
	code := a.run(args)

	return result{stdout.String(), stderr.String(), code}
}

func TestClaimPollsPastTheCodesLastMinuteForAClaimThePersonConfirmedInTime(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.claimReply = func(w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"expires_at":"2026-12-12T12:10:00Z","claim_attempt":{"user_code":"482915","expires_in":600,"verification_uri":"`+api.server.URL+`/area/agent/claim/abc123","interval":300}}`)
	}
	api.polls = []func(http.ResponseWriter){refuse(400, "authorization_pending"), claimed}

	got := agentRunFrom(t, api, config, now, "claim", "person@shop.kz", "--env", filepath.Join(project, ".env"))

	if got.code != 0 || !strings.Contains(got.stdout, "Claimed.") || len(api.polls) != 0 || savedAgent(t, config, project).Assertion != "assertion-after" {
		t.Fatalf("got %+v", got)
	}
}

func TestARerunWithNoEmailAfterTheCodeRanOutAsksTheServerBeforeGivingUp(t *testing.T) {
	interrupted := func(t *testing.T) (*agentAPI, string, string) {
		api := newAgentAPI(t)
		config, project := signedUp(t, api)
		api.polls = []func(http.ResponseWriter){refuse(400, "authorization_pending")}
		ctx, cancel := context.WithCancel(context.Background())
		if got := agentRunContext(t, api, config, ctx, cancel, "claim", "person@shop.kz", "--env", filepath.Join(project, ".env")); got.code != 1 || savedAgent(t, config, project).Attempt == nil {
			t.Fatalf("the interrupted claim got %+v", got)
		}

		return api, config, project
	}

	t.Run("confirmed at minute 9, back at minute 15", func(t *testing.T) {
		api, config, project := interrupted(t)
		api.polls = []func(http.ResponseWriter){claimed}

		got := agentRunFrom(t, api, config, now.Add(15*time.Minute), "claim", "--env", filepath.Join(project, ".env"))

		state := savedAgent(t, config, project)
		if got.code != 0 || !strings.Contains(got.stdout, "Claimed.") || strings.Contains(got.stdout, "Code:") || len(api.claims) != 1 {
			t.Fatalf("got %+v after %d claims", got, len(api.claims))
		}
		if state.Assertion != "assertion-after" || state.ClaimToken != "" || state.Attempt != nil || state.ClaimedAt != "2026-12-12T12:15:00Z" {
			t.Errorf("kept %+v", state)
		}
	})

	t.Run("never confirmed", func(t *testing.T) {
		api, config, project := interrupted(t)
		api.polls = []func(http.ResponseWriter){refuseBecause(400, "expired_token", "expired")}

		got := agentRunFrom(t, api, config, now.Add(15*time.Minute), "claim", "--env", filepath.Join(project, ".env"))

		if got.code != exitCodeExpired || !strings.Contains(got.stderr, "the code ran out: run airbox claim --new for a new one") || len(api.claims) != 1 || savedAgent(t, config, project).Attempt != nil {
			t.Fatalf("got %+v after %d claims", got, len(api.claims))
		}
	})
}

func TestANewClaimThatFindsThePersonConfirmedAlreadyPollsOnceAndKeepsTheClaim(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.claimReply = refuse(http.StatusBadRequest, "claimed_or_in_flight")
	api.polls = []func(http.ResponseWriter){claimed}

	got := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--env", filepath.Join(project, ".env"))

	if got.code != 0 || !strings.Contains(got.stdout, "Claimed.") || savedAgent(t, config, project).Assertion != "assertion-after" {
		t.Fatalf("got %+v", got)
	}
}

// agentRunContext runs a claim that is interrupted after its first poll, as an agent's stopped shell would.
func agentRunContext(t *testing.T, api *agentAPI, config string, ctx context.Context, cancel context.CancelFunc, args ...string) result {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("AIRBOX_BASE_URL", api.server.URL+"/v1")
	var stdout, stderr bytes.Buffer
	polled := 0
	a := &app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, clock: func() time.Time { return now }, zone: zone, sleep: func(ctx context.Context, _ time.Duration) error {
		if polled++; polled > 1 {
			cancel()
		}
		return ctx.Err()
	}}
	root := a.command()
	root.SetArgs(args)
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	code := 0
	if err := root.ExecuteContext(ctx); err != nil {
		a.fail(err)
		code = 1
	}

	return result{stdout.String(), stderr.String(), code}
}

func TestTimesPrintInTheComputersTimeZoneWithItsOffset(t *testing.T) {
	api := newAgentAPI(t)
	config, project := t.TempDir(), t.TempDir()
	env := filepath.Join(project, ".env")

	signup := agentRun(t, api, config, false, nil, "signup", "--name", "Claude Code, shop-backend", "--env", env)
	api.polls = []func(http.ResponseWriter){claimed}
	claim := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--env", env)
	again := agentRun(t, api, config, false, nil, "claim", "--env", env)

	if !strings.Contains(signup.stdout, "To go live, the person claims it first: ask for their email and run airbox claim <email>. Unclaimed, it's deleted at 15 Dec 17:00 (+05:00).") {
		t.Errorf("signup said %q", signup.stdout)
	}
	if !strings.Contains(claim.stdout, "Waiting until 17:10 (+05:00).") {
		t.Errorf("claim said %q", claim.stdout)
	}
	if !strings.Contains(again.stdout, "Already claimed at 17:00 (+05:00).") {
		t.Errorf("a second claim said %q", again.stdout)
	}
}

func TestClaimWithJSONGivesTheReplyReadyToCopyToo(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.polls = []func(http.ResponseWriter){claimed}

	got := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--json", "--env", filepath.Join(project, ".env"))

	var waiting struct {
		Reply string `json:"reply"`
	}
	first, _, _ := strings.Cut(got.stdout, "\n}")
	if err := json.Unmarshal([]byte(first+"\n}"), &waiting); err != nil || waiting.Reply != api.server.URL+"/area/agent/claim/abc123\nSign up or sign in as **person@shop.kz**: the link works only for that address. A new account confirms the email first.\nCode: **482915**, until 17:10." {
		t.Fatalf("got %q (%v)", got.stdout, err)
	}
}

func TestClaimInRussianPrintsOnlyTheReplyInRussianAlsoWhenItResumes(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")
	reply := api.server.URL + "/area/agent/claim/abc123\nЗарегистрируйтесь или войдите как **person@shop.kz**: ссылка работает только для этого адреса. При регистрации сначала подтвердите почту по ссылке из письма.\nКод: **482915**, до 17:10.\n"

	api.polls = []func(http.ResponseWriter){refuse(http.StatusBadRequest, "authorization_pending")}
	ctx, cancel := context.WithCancel(context.Background())
	first := agentRunContext(t, api, config, ctx, cancel, "claim", "person@shop.kz", "--lang", "ru-RU", "--env", env)
	api.polls = []func(http.ResponseWriter){claimed}
	resumed := agentRun(t, api, config, false, nil, "claim", "--env", env)

	for name, got := range map[string]result{"first": first, "resumed": resumed} {
		if !strings.Contains(got.stdout, "Code: 482915\nWaiting until 17:10 (+05:00). Reply with these lines, and say you'll report when it goes through:\n\n"+reply) || strings.Contains(got.stdout, "Sign up or sign in") {
			t.Errorf("%s printed %q", name, got.stdout)
		}
	}
}

func TestOnlyRussianFirstAmongTheTagsMakesTheReplyRussian(t *testing.T) {
	for lang, want := range map[string]bool{"ru": true, "ru-RU": true, "ru_RU": true, "RU": true, "fr ru": true, "en ru": false, "fr": false, "": false} {
		if got := russian(lang); got != want {
			t.Errorf("russian(%q) = %v", lang, got)
		}
	}

	a := &app{clock: func() time.Time { return now }, zone: zone}
	if got := a.untilInRussian("2026-12-12T19:30:00Z"); got != "13 декабря 00:30" {
		t.Errorf("past midnight %q", got)
	}
}

func TestClaimNewEndsTheOpenClaimAndStartsAFreshOneForTheLastEmail(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")

	if got := agentRun(t, api, config, false, nil, "claim", "--new", "--env", env); got.code != 1 || !strings.Contains(got.stderr, "airbox claim --new <email>") || len(api.claims) != 0 {
		t.Fatalf("--new with no claim before got %+v", got)
	}

	api.polls = []func(http.ResponseWriter){refuse(400, "authorization_pending")}
	ctx, cancel := context.WithCancel(context.Background())
	if got := agentRunContext(t, api, config, ctx, cancel, "claim", "person@shop.kz", "--env", env); got.code != 1 || len(api.claims) != 1 {
		t.Fatalf("the interrupted claim got %+v", got)
	}

	api.claimReply = func(w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"expires_at":"2026-12-12T12:10:00Z","claim_attempt":{"user_code":"730114","expires_in":600,"verification_uri":"`+api.server.URL+`/area/agent/claim/def456","interval":5}}`)
	}
	api.polls = []func(http.ResponseWriter){claimed}
	got := agentRun(t, api, config, false, nil, "claim", "--new", "--env", env)

	if got.code != 0 || !strings.HasPrefix(got.stdout, "Claim link: "+api.server.URL+"/area/agent/claim/def456\nCode: 730114\n") || len(api.claims) != 2 || api.claims[1]["email"] != "person@shop.kz" {
		t.Fatalf("--new got %+v after claims %v", got, api.claims)
	}
	if state := savedAgent(t, config, project); state.ClaimEmail != "" || state.Attempt != nil || state.ClaimedAt == "" {
		t.Errorf("kept %+v", state)
	}
}

func TestClaimSendsThePersonsLanguageOnlyWhenGivenAndANewClaimKeepsIt(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")

	for _, args := range [][]string{{"claim", "person@shop.kz"}, {"claim", "--new", "--lang", "ru"}} {
		api.polls = []func(http.ResponseWriter){refuse(http.StatusBadRequest, "authorization_pending")}
		ctx, cancel := context.WithCancel(context.Background())
		if got := agentRunContext(t, api, config, ctx, cancel, append(args, "--env", env)...); got.code != 1 {
			t.Fatalf("%v got %+v", args, got)
		}
	}
	api.polls = []func(http.ResponseWriter){claimed}
	got := agentRun(t, api, config, false, nil, "claim", "--new", "--env", env)

	if got.code != 0 || len(api.claims) != 3 {
		t.Fatalf("got %+v after claims %v", got, api.claims)
	}
	if _, sent := api.claims[0]["ui_locales"]; sent {
		t.Errorf("a claim with no --lang sent %v", api.claims[0])
	}
	if api.claims[1]["ui_locales"] != "ru" || api.claims[2]["ui_locales"] != "ru" || api.claims[2]["email"] != "person@shop.kz" {
		t.Errorf("--lang ru and the --new after it sent %v", api.claims[1:])
	}
	if state := savedAgent(t, config, project); state.ClaimLang != "" || state.ClaimedAt == "" {
		t.Errorf("kept %+v", state)
	}
}

func TestClaimEndsWithAnExitCodeForWhatToDoNext(t *testing.T) {
	cases := map[string]struct {
		reply func(http.ResponseWriter)
		polls []func(http.ResponseWriter)
		code  int
		says  string
	}{
		"nobody claimed in time": {refuse(http.StatusGone, "claim_expired"), nil, exitClaimExpired, "nobody claimed the workspace in time: run airbox signup again"},
		"the code ran out":       {nil, []func(http.ResponseWriter){refuseBecause(http.StatusBadRequest, "expired_token", "expired")}, exitCodeExpired, "the code ran out: run airbox claim --new for a new one"},
		"five wrong codes":       {nil, []func(http.ResponseWriter){refuseBecause(http.StatusBadRequest, "expired_token", "locked")}, exitCodeExpired, "the code was typed wrong five times: run airbox claim --new for a new one"},
		"an older server":        {nil, []func(http.ResponseWriter){refuse(http.StatusBadRequest, "expired_token")}, exitCodeExpired, "the code ran out or was typed wrong too often: run airbox claim --new"},
		"too many tries":         {refuse(http.StatusTooManyRequests, "rate_limited"), nil, exitRateLimited, "wait a minute"},
		"already claimed":        {refuse(http.StatusBadRequest, "claimed_or_in_flight"), []func(http.ResponseWriter){refuse(http.StatusBadRequest, "invalid_grant")}, 1, "already claimed"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			api := newAgentAPI(t)
			config, project := signedUp(t, api)
			api.claimReply = c.reply
			api.polls = c.polls

			got := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--env", filepath.Join(project, ".env"))

			if got.code != c.code || !strings.Contains(got.stderr, c.says) || strings.Count(strings.TrimSpace(got.stderr), "\n") != 0 {
				t.Fatalf("got %+v", got)
			}
		})
	}
}

func TestAWorkspaceNobodyClaimedInTimeEndsTheClaimWithExitCode4WhileItWaitsAndOnARerun(t *testing.T) {
	gone := refuseBecause(http.StatusBadRequest, "expired_token", "claim_expired")
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")

	api.polls = []func(http.ResponseWriter){refuse(http.StatusBadRequest, "authorization_pending"), gone}
	waiting := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--env", env)
	if waiting.code != exitClaimExpired || !strings.Contains(waiting.stderr, unclaimed) || strings.Contains(waiting.stderr, "--new") || savedAgent(t, config, project).Attempt != nil {
		t.Fatalf("the waiting claim got %+v", waiting)
	}

	api.polls = []func(http.ResponseWriter){refuse(http.StatusBadRequest, "authorization_pending")}
	ctx, cancel := context.WithCancel(context.Background())
	if interrupted := agentRunContext(t, api, config, ctx, cancel, "claim", "person@shop.kz", "--env", env); interrupted.code != 1 {
		t.Fatalf("the interrupted claim got %+v", interrupted)
	}

	api.polls = []func(http.ResponseWriter){gone}
	rerun := agentRunFrom(t, api, config, now.Add(30*time.Minute), "claim", "--env", env)
	if rerun.code != exitClaimExpired || !strings.Contains(rerun.stderr, unclaimed) || strings.Contains(rerun.stderr, "--new") || savedAgent(t, config, project).Attempt != nil {
		t.Fatalf("the rerun got %+v", rerun)
	}
}

func TestClaimWithNoSignUpOrNoEmailSaysWhatToRun(t *testing.T) {
	api := newAgentAPI(t)
	config, project := t.TempDir(), t.TempDir()

	if got := agentRun(t, api, config, false, nil, "claim", "person@shop.kz", "--env", filepath.Join(project, ".env")); got.code != 1 || !strings.Contains(got.stderr, "run airbox signup first") {
		t.Errorf("no sign-up got %+v", got)
	}

	config, project = signedUp(t, api)
	api.polls = []func(http.ResponseWriter){refuse(http.StatusBadRequest, "invalid_grant")}
	if got := agentRun(t, api, config, false, nil, "claim", "--env", filepath.Join(project, ".env")); got.code != 1 || !strings.Contains(got.stderr, "airbox claim <email>") {
		t.Errorf("no email got %+v", got)
	}
}

func TestWorkspaceShowsTheStepsLeftToGoLiveOrOnlyTheWorkspace(t *testing.T) {
	api := newAgentAPI(t)
	project := t.TempDir()
	env := filepath.Join(project, ".env")
	_ = os.WriteFile(env, []byte("AIRBOX_API_KEY=abx_test_saved\n"), 0o600)
	api.account = `{"workspace":{"id":"w1","name":"Shop"},"sandbox_until":"2026-12-15T12:00:00Z","live":false,"to_go_live":[{"step":"claim","done":false,"by":"agent","description":"The person you work for claims this sandbox.","endpoint":"https://area/agent/identity/claim"},{"step":"channel","done":true,"by":"person","description":"Connect a WhatsApp number or an Instagram account","url":"https://area/workspaces/w1/channels"},{"step":"payment","done":false,"by":"person","description":"Pay the month of every connected channel","url":"https://area/billing"},{"step":"live_key","done":false,"by":"person","description":"Make a live key","url":null}]}`

	got := agentRun(t, api, t.TempDir(), true, nil, "workspaces", "current", "--env", env)

	want := "Workspace: Shop (w1), test key\nTo go live:\n  1. Have the person claim the workspace: run airbox claim <email>\n  2. Pay the month of every connected channel: https://area/billing\n  3. Make a live key\n"
	if got.code != 0 || got.stdout != want {
		t.Fatalf("got %+v", got)
	}

	piped := agentRun(t, api, t.TempDir(), false, nil, "workspaces", "current", "--env", env)
	if piped.code != 0 || strings.TrimSpace(piped.stdout) != api.account {
		t.Errorf("piped %+v", piped)
	}

	api.account = `{"workspace":{"id":"w1","name":"Shop"},"sandbox_until":null,"live":true,"to_go_live":[{"step":"live_key","done":true,"description":"Make a live key","url":null}]}`
	if done := agentRun(t, api, t.TempDir(), true, nil, "workspaces", "current", "--env", env); done.stdout != "Workspace: Shop (w1), test key\n" {
		t.Errorf("all done %+v", done)
	}
}

func durations(waits []time.Duration) []string {
	out := make([]string, len(waits))
	for i, wait := range waits {
		out[i] = wait.String()
	}

	return out
}
