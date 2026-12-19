package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// last is the headers of the latest call to /v1/account/workspaces or /v1/keys.
func (api *agentAPI) last() http.Header {
	api.mu.Lock()
	defer api.mu.Unlock()

	return api.headers[len(api.headers)-1]
}

const twoWorkspaces = `{"data":[{"id":"w1","name":"Agent workspace cffb3c","live":false,"to_go_live":[{"step":"claim","done":false,"by":"agent","description":"Claim","endpoint":"https://area/agent/identity/claim"},{"step":"channel","done":false,"by":"person","description":"Connect","url":"https://area/workspaces/w1/channels"}]},{"id":"w2","name":"Shop","live":true,"to_go_live":[{"step":"live_key","done":true,"by":"person","description":"Make a live key","url":null}]}],"has_more":false}`

func TestWorkspacesListUsesTheAgentSignInAndShowsTheClaimAsACommand(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.workspaces = twoWorkspaces

	got := agentRun(t, api, config, true, nil, "workspaces", "list", "--env", filepath.Join(project, ".env"))

	if got.code != 0 || len(api.bearers) != 1 || api.bearers[0] != "Bearer token-before" || api.last().Get("Workspace") != "" {
		t.Fatalf("got %+v with %v", got, api.bearers)
	}
	lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "ID") || !strings.Contains(lines[1], "airbox claim <email>, channel") || !strings.Contains(lines[2], "yes") || !strings.HasSuffix(lines[2], "-") {
		t.Errorf("printed %q", got.stdout)
	}

	piped := agentRun(t, api, config, false, nil, "workspaces", "list", "--env", filepath.Join(project, ".env"))
	if strings.TrimSpace(piped.stdout) != twoWorkspaces {
		t.Errorf("piped %q", piped.stdout)
	}
}

func TestWorkspacesListWithOnlyAWorkspaceKeyShowsItsOwnWorkspace(t *testing.T) {
	api := newAgentAPI(t)
	project := t.TempDir()
	env := filepath.Join(project, ".env")
	_ = os.WriteFile(env, []byte("AIRBOX_API_KEY=abx_test_saved\n"), 0o600)
	api.account = `{"workspace":{"id":"w1","name":"Shop"},"claim_by":null,"live":false,"to_go_live":[{"step":"claim","done":false,"by":"person","description":"Claim"},{"step":"channel","done":false,"by":"person","description":"Connect","url":"https://area/channels"}]}`

	got := agentRun(t, api, t.TempDir(), true, nil, "workspaces", "list", "--env", env)

	lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
	if got.code != 0 || len(lines) != 2 || !strings.Contains(lines[1], "w1") || !strings.Contains(lines[1], "Shop") || !strings.Contains(lines[1], "airbox claim <email>, channel") {
		t.Fatalf("got %+v", got)
	}
	if strings.Join(api.calls, ",") != "GET /v1/workspace" {
		t.Errorf("called %v", api.calls)
	}

	piped := agentRun(t, api, t.TempDir(), false, nil, "workspaces", "list", "--env", env)
	var page struct {
		Data []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"data"`
		HasMore bool `json:"has_more"`
	}
	if err := json.Unmarshal([]byte(piped.stdout), &page); err != nil || len(page.Data) != 1 || page.Data[0].ID != "w1" || page.HasMore {
		t.Errorf("piped %q: %v", piped.stdout, err)
	}
}

func TestWorkspacesListWithAnAccountKeyListsTheAccountFromTheFlagTheVariableOrTheSavedKey(t *testing.T) {
	api := newAgentAPI(t)
	api.workspaces = twoWorkspaces
	config := t.TempDir()
	_ = os.MkdirAll(filepath.Join(config, "airbox"), 0o700)
	_ = os.WriteFile(filepath.Join(config, "airbox", "config.json"), []byte(`{"api_key":"abx_test_saved","account_key":"abx_acct_saved"}`), 0o600)

	saved := agentRun(t, api, config, false, nil, "workspaces", "list", "--env", filepath.Join(t.TempDir(), ".env"))
	flagged := agentRun(t, api, config, false, nil, "workspaces", "list", "--api-key", "abx_acct_flag", "--env", filepath.Join(t.TempDir(), ".env"))
	t.Setenv("AIRBOX_ACCOUNT_KEY", "abx_acct_variable")
	variable := agentRun(t, api, config, false, nil, "workspaces", "list", "--env", filepath.Join(t.TempDir(), ".env"))

	if saved.code != 0 || flagged.code != 0 || variable.code != 0 || strings.TrimSpace(saved.stdout) != twoWorkspaces {
		t.Fatalf("got %+v %+v %+v", saved, flagged, variable)
	}
	want := []string{"Bearer abx_acct_saved", "Bearer abx_acct_flag", "Bearer abx_acct_variable"}
	if strings.Join(api.bearers, ",") != strings.Join(want, ",") {
		t.Errorf("sent %v, want %v", api.bearers, want)
	}
}

func TestAnAgentSignInComesBeforeTheSavedAccountKey(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.workspaces = twoWorkspaces
	path := filepath.Join(config, "airbox", "config.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte(`{"account_key":"abx_acct_saved"}`), 0o600)

	got := agentRun(t, api, config, false, nil, "workspaces", "list", "--env", filepath.Join(project, ".env"))

	if got.code != 0 || len(api.bearers) != 1 || api.bearers[0] != "Bearer token-before" {
		t.Fatalf("got %+v with %v", got, api.bearers)
	}
}

func TestWorkspacesGetShowsOneWorkspaceOfTheAccount(t *testing.T) {
	api := newAgentAPI(t)
	api.extra = map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/account/workspaces/w1": func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer abx_acct_flag" {
				t.Errorf("sent %q", r.Header.Get("Authorization"))
			}
			_, _ = io.WriteString(w, `{"id":"w1","name":"Shop","live":false,"to_go_live":[{"step":"channel","done":false,"by":"person","description":"Connect","url":"https://area/channels"}],"channels":[{"channel":"whatsapp","status":"connected"}]}`)
		},
	}

	got := agentRun(t, api, t.TempDir(), true, nil, "workspaces", "get", "w1", "--api-key", "abx_acct_flag", "--env", filepath.Join(t.TempDir(), ".env"))

	if got.code != 0 || !strings.Contains(got.stdout, "Workspace: Shop (w1), live: no") || !strings.Contains(got.stdout, "Channel: whatsapp, connected") || !strings.Contains(got.stdout, "1. Connect: https://area/channels") {
		t.Fatalf("got %+v", got)
	}
}

func TestWorkspacesGetAndConnectLinkUseTheSavedAccountKeyNotTheAgentSignIn(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	path := filepath.Join(config, "airbox", "config.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = os.WriteFile(path, []byte(`{"account_key":"abx_acct_saved"}`), 0o600)
	var seen []string
	answer := func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"id":"w1","name":"Shop","live":false,"to_go_live":[],"channels":[]}`)
	}
	api.extra = map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/account/workspaces/w1":              answer,
		"GET /v1/account/workspaces/w1/connect_link": answer,
	}
	env := filepath.Join(project, ".env")

	got := agentRun(t, api, config, false, nil, "workspaces", "get", "w1", "--env", env)
	link := agentRun(t, api, config, false, nil, "connect-link", "get", "--workspace", "w1", "--env", env)

	if got.code != 0 || link.code != 0 || strings.Join(seen, ",") != "Bearer abx_acct_saved,Bearer abx_acct_saved" {
		t.Fatalf("got %+v %+v, sent %v", got, link, seen)
	}
}

func TestWorkspacesCreateWithAnAccountKeyPrintsBothKeysOnceAndSavesNone(t *testing.T) {
	api := newAgentAPI(t)
	api.createReply = `{"id":"w3","name":"Shop staging","live":false,"to_go_live":[],"keys":{"live":{"id":"k1","name":"Live","mode":"live","key":"abx_live_new","created_at":"2026-12-19T10:00:00Z"},"test":{"id":"k2","name":"Test","mode":"test","key":"abx_test_new","created_at":"2026-12-19T10:00:00Z"}}}`
	config := t.TempDir()
	project := t.TempDir()
	env := filepath.Join(project, ".env")

	got := agentRun(t, api, config, true, nil, "workspaces", "create", "Shop staging", "--api-key", "abx_acct_flag", "--idempotency-key", "ws-9", "--env", env)

	if got.code != 0 || api.created["name"] != "Shop staging" || api.bearers[0] != "Bearer abx_acct_flag" || api.last().Get("Idempotency-Key") != "ws-9" {
		t.Fatalf("got %+v, sent %v", got, api.created)
	}
	for _, want := range []string{"Made workspace Shop staging (w3).", "shown this once", "live: abx_live_new", "test: abx_test_new"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("missing %q in %q", want, got.stdout)
		}
	}
	if _, err := os.Stat(env); err == nil {
		t.Error("saved a .env")
	}
	if _, err := os.Stat(filepath.Join(config, "airbox", "config.json")); err == nil {
		t.Error("saved a config")
	}

	piped := agentRun(t, api, config, false, nil, "workspaces", "create", "Shop staging", "--api-key", "abx_acct_flag", "--env", env)
	if !strings.Contains(piped.stdout, `"abx_live_new"`) {
		t.Errorf("piped %q", piped.stdout)
	}
}

func TestAnAccountCommandGivenAWorkspaceKeySaysWhereToMakeAnAccountKey(t *testing.T) {
	api := newAgentAPI(t)
	api.extra = map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/account/workspaces/w1": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"code":"account_key_required","message":"Use an account key."}}`)
		},
	}

	got := agentRun(t, api, t.TempDir(), true, nil, "workspaces", "get", "w1", "--api-key", "abx_test_wrong", "--env", filepath.Join(t.TempDir(), ".env"))

	if got.code != 1 || !strings.Contains(got.stderr, "the Settings page of your Airbox account (app.airboxhq.dev/settings)") || !strings.Contains(got.stderr, "code: account_key_required") {
		t.Fatalf("got %+v", got)
	}
}

func TestAWorkspaceCommandGivenAnAccountKeyNamesTheWorkspaceKey(t *testing.T) {
	api := newAgentAPI(t)
	api.extra = map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/connect_link": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"error":{"code":"workspace_key_required","message":"Use a workspace key."}}`)
		},
	}

	got := agentRun(t, api, t.TempDir(), true, nil, "connect-link", "get", "--api-key", "abx_acct_flag", "--env", filepath.Join(t.TempDir(), ".env"))

	if got.code != 1 || !strings.Contains(got.stderr, "needs a workspace key") || !strings.Contains(got.stderr, "code: workspace_key_required") {
		t.Fatalf("got %+v", got)
	}
}

func TestAnAccountCommandWithNoKeyAtAllSaysHowToGetOne(t *testing.T) {
	api := newAgentAPI(t)

	got := agentRun(t, api, t.TempDir(), false, nil, "workspaces", "get", "w1", "--env", filepath.Join(t.TempDir(), ".env"))

	if got.code != 1 || !strings.Contains(got.stderr, "no account key") || !strings.Contains(got.stderr, "app.airboxhq.dev/settings") || len(api.calls) != 0 {
		t.Fatalf("got %+v, called %v", got, api.calls)
	}
}

const link = `{"url":"https://area.example/connect/abc","expires_at":"2026-12-26T12:00:00Z","connected_channels":["whatsapp"],"created_at":"2026-12-19T12:00:00Z"}`

func TestConnectLinkWithAWorkspaceKeyMakesReadsAndRevokesTheKeysOwn(t *testing.T) {
	api := newAgentAPI(t)
	var body map[string]any
	var methods []string
	api.extra = map[string]func(http.ResponseWriter, *http.Request){}
	for _, method := range []string{"POST", "GET", "DELETE"} {
		api.extra[method+" /v1/connect_link"] = func(w http.ResponseWriter, r *http.Request) {
			methods = append(methods, r.Method+" "+r.Header.Get("Authorization")+" "+r.Header.Get("Idempotency-Key"))
			switch r.Method {
			case "POST":
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, link)
			case "GET":
				_, _ = io.WriteString(w, link)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		}
	}
	env := filepath.Join(t.TempDir(), ".env")
	_ = os.WriteFile(env, []byte("AIRBOX_API_KEY=abx_live_key\n"), 0o600)
	config := t.TempDir()

	made := agentRun(t, api, config, true, nil, "connect-link", "create", "--language", "ru", "--business-name", "Dostar", "--business-country", "KZ", "--phone-category", "HEALTH", "--phone-description", "Dental", "--idempotency-key", "client-1", "--env", env)
	got := agentRun(t, api, config, true, nil, "connect-link", "get", "--env", env)
	revoked := agentRun(t, api, config, false, nil, "connect-link", "revoke", "--env", env)

	if made.code != 0 || got.code != 0 || revoked.code != 0 {
		t.Fatalf("made %+v, got %+v, revoked %+v", made, got, revoked)
	}
	if made.stdout != "https://area.example/connect/abc\n" || !strings.Contains(made.stderr, "Works until") || !strings.Contains(got.stderr, "Connected: whatsapp.") {
		t.Errorf("printed %q %q and %q", made.stdout, made.stderr, got.stderr)
	}
	want := []string{"POST Bearer abx_live_key client-1", "GET Bearer abx_live_key ", "DELETE Bearer abx_live_key "}
	if strings.Join(methods, "|") != strings.Join(want, "|") {
		t.Errorf("sent %v", methods)
	}
	business, _ := body["business"].(map[string]any)
	phone, _ := body["phone"].(map[string]any)
	if body["language"] != "ru" || business["name"] != "Dostar" || business["country"] != "KZ" || phone["category"] != "HEALTH" || len(business) != 2 || len(phone) != 2 || phone["description"] != "Dental" {
		t.Errorf("body %v", body)
	}
	if !strings.Contains(revoked.stdout, "Revoked") {
		t.Errorf("revoke printed %q", revoked.stdout)
	}
}

func TestConnectLinkWithAnAccountKeyNeedsTheWorkspaceAndUsesTheAccountPath(t *testing.T) {
	api := newAgentAPI(t)
	var seen string
	api.extra = map[string]func(http.ResponseWriter, *http.Request){
		"POST /v1/account/workspaces/w1/connect_link": func(w http.ResponseWriter, r *http.Request) {
			seen = r.Header.Get("Authorization")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, link)
		},
	}
	env := filepath.Join(t.TempDir(), ".env")

	got := agentRun(t, api, t.TempDir(), false, nil, "connect-link", "create", "--workspace", "w1", "--api-key", "abx_acct_flag", "--env", env)

	if got.code != 0 || seen != "Bearer abx_acct_flag" || !strings.Contains(got.stdout, `"url": "https://area.example/connect/abc"`) && !strings.Contains(got.stdout, `"url":"https://area.example/connect/abc"`) {
		t.Fatalf("got %+v with %q", got, seen)
	}
}

func TestWorkspacesCreateAndKeysCreateWorkInTheNamedWorkspaceAndSaveTheKey(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")

	made := agentRun(t, api, config, true, nil, "workspaces", "create", "Shop staging", "--idempotency-key", "ws-1", "--env", env)

	if made.code != 0 || api.created["name"] != "Shop staging" || api.bearers[0] != "Bearer token-before" || api.last().Get("Idempotency-Key") != "ws-1" {
		t.Fatalf("made %+v, sent %v", made, api.created)
	}
	if !strings.Contains(made.stdout, "Made workspace Shop staging (w2).") || !strings.Contains(made.stdout, "airbox keys create --workspace w2") {
		t.Errorf("printed %q", made.stdout)
	}

	client := filepath.Join(project, ".env.shop")
	key := agentRun(t, api, config, false, nil, "keys", "create", "--workspace", "w2", "--env", client)

	if key.code != 0 || api.keyTokens[1] != "Bearer token-before" || api.last().Get("Workspace") != "w2" {
		t.Fatalf("got %+v, keys %v", key, api.keyTokens)
	}
	if strings.Contains(key.stdout+key.stderr, "abx_test_second") {
		t.Error("printed the key")
	}
	if got := read(t, client); !strings.HasPrefix(got, "AIRBOX_API_KEY=abx_test_second\n") {
		t.Errorf("%s is %q", client, got)
	}
	if got := read(t, env); !strings.HasPrefix(got, "AIRBOX_API_KEY=abx_test_first\n") {
		t.Errorf(".env is %q", got)
	}
}

func TestKeysCreateLeavesAFileThatHoldsAKeyAloneUnlessForced(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	env := filepath.Join(project, ".env")

	refused := agentRun(t, api, config, false, nil, "keys", "create", "--workspace", "w2", "--env", env)

	if refused.code != exitKeyInFile || !strings.Contains(refused.stderr, "--env <file>") || !strings.Contains(refused.stderr, "--force") || len(api.keyTokens) != 1 || len(api.bearers) != 0 {
		t.Fatalf("got %+v, keys %v", refused, api.keyTokens)
	}
	if got := read(t, env); !strings.HasPrefix(got, "AIRBOX_API_KEY=abx_test_first\n") {
		t.Errorf(".env is %q", got)
	}

	forced := agentRun(t, api, config, false, nil, "keys", "create", "--workspace", "w2", "--env", env, "--force")

	if forced.code != 0 || !strings.HasPrefix(read(t, env), "AIRBOX_API_KEY=abx_test_second\n") {
		t.Fatalf("got %+v, .env %q", forced, read(t, env))
	}
}

func TestKeysCreateSaysWhenTheAccountNeedsAWorkspaceNamed(t *testing.T) {
	api := newAgentAPI(t)
	config, project := signedUp(t, api)
	api.keyRefusal = "workspace_required"

	got := agentRun(t, api, config, true, nil, "keys", "create", "--env", filepath.Join(project, ".env"), "--force")

	if got.code != 1 || !strings.Contains(got.stderr, "Error: name a workspace with --workspace: airbox workspaces list shows their ids\n") || !strings.Contains(got.stderr, "code: workspace_required") {
		t.Fatalf("got %+v", got)
	}
	if !strings.HasPrefix(read(t, filepath.Join(project, ".env")), "AIRBOX_API_KEY=abx_test_first\n") {
		t.Error("changed .env")
	}
}

func TestWithoutAnAgentSignInMakingAKeyOrAWorkspacePointsToTheCustomerArea(t *testing.T) {
	api := newAgentAPI(t)
	project := t.TempDir()

	got := agentRun(t, api, t.TempDir(), false, nil, "keys", "create", "--env", filepath.Join(project, ".env"))
	if got.code != 1 || !strings.Contains(got.stderr, "airbox signup and airbox claim") || !strings.Contains(got.stderr, "customer area") {
		t.Errorf("keys create got %+v", got)
	}
	made := agentRun(t, api, t.TempDir(), false, nil, "workspaces", "create", "Shop", "--env", filepath.Join(project, ".env"))
	if made.code != 1 || !strings.Contains(made.stderr, "no account key") || !strings.Contains(made.stderr, "airbox signup and airbox claim") {
		t.Errorf("workspaces create got %+v", made)
	}
	if len(api.calls) != 0 {
		t.Errorf("called %v", api.calls)
	}
}

func TestTheWorkspaceFlagGoesWithEveryCallAsTheWorkspaceHeader(t *testing.T) {
	var header string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Get("Workspace")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e","status":"sent"}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	got := run(t, server, "", false, "messages", "send", "--to", "+77011234567", "--text", "Hi", "--workspace", "w2")

	if got.code != 0 || header != "w2" {
		t.Fatalf("got %+v with Workspace %q", got, header)
	}
}
