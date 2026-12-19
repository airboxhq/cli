package cli

import (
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

func TestWorkspacesListWithAKeyShowsItsOwnWorkspace(t *testing.T) {
	api := newAgentAPI(t)
	project := t.TempDir()
	env := filepath.Join(project, ".env")
	_ = os.WriteFile(env, []byte("AIRBOX_API_KEY=abx_test_saved\n"), 0o600)
	api.workspaces = `{"data":[],"has_more":false}`

	got := agentRun(t, api, t.TempDir(), true, nil, "workspaces", "list", "--env", env)

	if got.code != 0 || len(api.bearers) != 1 || api.bearers[0] != "Bearer abx_test_saved" || strings.TrimSpace(got.stdout) != "None." {
		t.Fatalf("got %+v with %v", got, api.bearers)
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

	for _, args := range [][]string{{"keys", "create"}, {"workspaces", "create", "Shop"}} {
		got := agentRun(t, api, t.TempDir(), false, nil, append(args, "--env", filepath.Join(project, ".env"))...)

		if got.code != 1 || !strings.Contains(got.stderr, "airbox signup and airbox claim") || !strings.Contains(got.stderr, "customer area") {
			t.Errorf("%v got %+v", args, got)
		}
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
