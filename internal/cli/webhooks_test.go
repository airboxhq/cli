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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airboxhq/airbox-go"
)

const listenSecret = "whsec_c2VjcmV0LWZvci1saXN0ZW5pbmctaW4tdGVzdHM="

// listenAPI stands in for /v1/webhooks/listen: it opens sessions, answers each poll with the next page, and stops the
// CLI, as Ctrl-C would, once its pages run out.
type listenAPI struct {
	t      *testing.T
	server *httptest.Server
	stop   context.CancelFunc

	mu       sync.Mutex
	calls    []string
	opened   []map[string]any
	bearers  []string
	sessions []string
	pages    []func(w http.ResponseWriter)
}

func newListenAPI(t *testing.T, pages ...func(w http.ResponseWriter)) *listenAPI {
	t.Helper()
	api := &listenAPI{t: t, sessions: []string{"lsn_1", "lsn_2"}, pages: pages}
	api.server = httptest.NewServer(http.HandlerFunc(api.serve))
	t.Cleanup(api.server.Close)

	return api
}

func (api *listenAPI) serve(w http.ResponseWriter, r *http.Request) {
	api.mu.Lock()
	defer api.mu.Unlock()
	api.calls = append(api.calls, r.Method+" "+r.URL.RequestURI())
	api.bearers = append(api.bearers, r.Header.Get("Authorization"))
	w.Header().Set("Content-Type", "application/json")

	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/webhooks/listen":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		api.opened = append(api.opened, body)
		id := api.sessions[0]
		api.sessions = api.sessions[1:]
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"`+id+`","secret":"`+listenSecret+`","expires_at":"2026-12-12T12:10:00Z"}`)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/webhooks/listen/"):
		if len(api.pages) == 0 {
			api.stop()
			_, _ = io.WriteString(w, `{"events":[],"next":null,"retry_after":2}`)
			return
		}
		page := api.pages[0]
		api.pages = api.pages[1:]
		page(w)
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/webhooks/listen/"):
		w.WriteHeader(http.StatusNoContent)
	default:
		api.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func (api *listenAPI) called() []string {
	api.mu.Lock()
	defer api.mu.Unlock()

	return append([]string(nil), api.calls...)
}

// page answers a poll with these events, each signed with the listen secret as the server signs them.
func page(next string, retryAfter int, events ...[2]string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		key, _ := signingKey(listenSecret)
		stamp := strconv.FormatInt(time.Now().Unix(), 10)
		list := []map[string]any{}
		for i, event := range events {
			id := "msg_" + strconv.Itoa(i+1)
			list = append(list, map[string]any{"id": id, "type": event[0], "body": event[1], "headers": map[string]string{
				"webhook-id": id, "webhook-timestamp": stamp, "webhook-signature": "v1," + sign(key, id, stamp, []byte(event[1])),
			}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"events": list, "next": next, "retry_after": retryAfter})
	}
}

// listenRun runs the CLI until api stops it, with config as its config folder and the waits it asks for recorded.
func listenRun(t *testing.T, base, config string, stop *context.CancelFunc, waits *[]time.Duration, args ...string) result {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("AIRBOX_BASE_URL", base+"/v1")
	t.Setenv("AIRBOX_API_KEY", "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	*stop = cancel

	var stdout, stderr bytes.Buffer
	a := &app{version: "1.2.3", stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, sleep: func(ctx context.Context, d time.Duration) error {
		if waits != nil {
			*waits = append(*waits, d)
		}
		return ctx.Err()
	}}
	code := a.runContext(ctx, args)

	return result{stdout.String(), stderr.String(), code}
}

// project is a folder whose .env holds these lines.
func project(t *testing.T, lines ...string) string {
	t.Helper()
	env := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(env, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	return env
}

const received = `{"type":"message.received",  "mode":"test","timestamp":"2026-12-12T12:00:00Z","workspace":{"id":"w1","name":"Shop"},"data":{"id":"0199c5e2-1f0a-7a42-8d1e-5b7c9a2e4f11","contact_id":"0199c5e2-1f0a-7a42-8d1e-5b7c9a2e4f10","from":"+77011234567","channel":"whatsapp","type":"text","text":{"body":"Привет! <b>&</b>"},"received_at":"2026-12-12T12:00:00Z"}}`

func TestListenForwardsEachEventByteForByteAndSavesTheSecret(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	var headers []http.Header
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies, headers = append(bodies, string(body)), append(headers, r.Header.Clone())
		mu.Unlock()
		if strings.Contains(string(body), "webhook.test") {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, "boom\n")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer receiver.Close()
	api := newListenAPI(t, page("c1", 0, [2]string{"message.received", received}, [2]string{"webhook.test", `{"type":"webhook.test","data":{}}`}), page("c2", 5))
	env := project(t, "APP_NAME=shop", "AIRBOX_API_KEY=abx_test_key")
	var waits []time.Duration

	got := listenRun(t, api.server.URL, t.TempDir(), &api.stop, &waits, "webhooks", "listen", "--forward-to", receiver.URL+"/webhooks/airbox", "--events", "message.received,webhook.test", "--env", env)

	if got.code != 0 {
		t.Fatalf("got %+v", got)
	}
	want := []string{"POST /v1/webhooks/listen", "GET /v1/webhooks/listen/lsn_1", "GET /v1/webhooks/listen/lsn_1?after=c1", "GET /v1/webhooks/listen/lsn_1?after=c2", "DELETE /v1/webhooks/listen/lsn_1"}
	if calls := api.called(); strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("called %q", calls)
	}
	if api.bearers[0] != "Bearer abx_test_key" || len(api.opened[0]["events"].([]any)) != 2 {
		t.Errorf("opened with %q and %v", api.bearers[0], api.opened[0])
	}
	if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != 5*time.Second {
		t.Errorf("waited %v", waits)
	}

	if read(t, env) != "APP_NAME=shop\nAIRBOX_API_KEY=abx_test_key\nAIRBOX_WEBHOOK_SECRET="+listenSecret+"\n" || !strings.Contains(read(t, filepath.Join(filepath.Dir(env), ".gitignore")), ".env") {
		t.Errorf("saved %q", read(t, env))
	}
	if len(bodies) != 2 || bodies[0] != received || headers[0].Get("Content-Type") != "application/json" || headers[0].Get("webhook-id") != "msg_1" {
		t.Fatalf("forwarded %q with %v", bodies, headers)
	}
	secret, _ := readEnvValue(env, secretVariable)
	if _, err := airbox.VerifyWebhook([]byte(bodies[0]), headers[0], secret); err != nil {
		t.Errorf("the forwarded event does not verify with the saved secret: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(got.stdout), "\n")
	patterns := []string{
		`^Saved AIRBOX_WEBHOOK_SECRET to .+\.env: restart your receiver if it's running, so it reads it\.$`,
		`^Forwarding test events to http://127\.0\.0\.1:\d+/webhooks/airbox\. Ctrl-C stops\.$`,
		`^message\.received msg_1 → 204 in \d+ ms$`,
		`^webhook\.test msg_2 → 500 in \d+ ms: boom$`,
		`^Stopped\.$`,
	}
	if len(lines) != len(patterns) {
		t.Fatalf("printed %q", got.stdout)
	}
	for i, pattern := range patterns {
		if !regexp.MustCompile(pattern).MatchString(lines[i]) {
			t.Errorf("line %d is %q", i+1, lines[i])
		}
	}
}

func TestListenKeepsTheSecretRuleOfKeys(t *testing.T) {
	cases := map[string]struct {
		holds string
		force bool
		code  int
		says  string
		calls int
	}{
		"the same secret":         {listenSecret, false, 0, "AIRBOX_WEBHOOK_SECRET is in", 3},
		"another secret":          {"whsec_b3RoZXI=", false, exitKeyInFile, "pass --force to replace it", 2},
		"another secret, --force": {"whsec_b3RoZXI=", true, 0, "Saved AIRBOX_WEBHOOK_SECRET", 3},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			api := newListenAPI(t)
			env := project(t, "AIRBOX_API_KEY=abx_test_key", "AIRBOX_WEBHOOK_SECRET="+c.holds)
			args := []string{"webhooks", "listen", "--forward-to", "http://localhost:3000/hooks", "--env", env}
			if c.force {
				args = append(args, "--force")
			}

			got := listenRun(t, api.server.URL, t.TempDir(), &api.stop, nil, args...)

			if got.code != c.code || !strings.Contains(got.stdout+got.stderr, c.says) || len(api.called()) != c.calls || api.called()[c.calls-1] != "DELETE /v1/webhooks/listen/lsn_1" {
				t.Fatalf("got %+v after %q", got, api.called())
			}
			kept, _ := readEnvValue(env, secretVariable)
			if want := map[bool]string{true: c.holds, false: listenSecret}[c.code == exitKeyInFile]; kept != want {
				t.Errorf("the file holds %q", kept)
			}
		})
	}
}

func TestListenOpensANewSessionWhenOneEndsAndGoesOnWhenTheReceiverIsDown(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	ended := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"not_found","message":"No such listening session."}}`)
	}
	api := newListenAPI(t, ended, page("c1", 0, [2]string{"message.received", received}))
	env := project(t, "AIRBOX_API_KEY=abx_test_key")

	got := listenRun(t, api.server.URL, t.TempDir(), &api.stop, nil, "webhooks", "listen", "--forward-to", down.URL, "--env", env)

	want := []string{"POST /v1/webhooks/listen", "GET /v1/webhooks/listen/lsn_1", "POST /v1/webhooks/listen", "GET /v1/webhooks/listen/lsn_2", "GET /v1/webhooks/listen/lsn_2?after=c1", "DELETE /v1/webhooks/listen/lsn_2"}
	if got.code != 0 || strings.Join(api.called(), "\n") != strings.Join(want, "\n") {
		t.Fatalf("got %+v after %q", got, api.called())
	}
	if !strings.Contains(got.stdout, "The session ended, so a new one is open.\nmessage.received msg_1 → no answer: connection refused\n") {
		t.Errorf("printed %q", got.stdout)
	}

	again := newListenAPI(t, ended, ended)
	stuck := listenRun(t, again.server.URL, t.TempDir(), &again.stop, nil, "webhooks", "listen", "--forward-to", down.URL, "--env", env)
	if stuck.code != 1 || !strings.Contains(stuck.stderr, "No such listening session.") {
		t.Errorf("a session that ends at once got %+v", stuck)
	}
}

func TestListenPrintsOneJSONObjectPerLine(t *testing.T) {
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer receiver.Close()
	api := newListenAPI(t, page("c1", 0, [2]string{"message.received", received}))
	env := project(t, "AIRBOX_API_KEY=abx_test_key")

	got := listenRun(t, api.server.URL, t.TempDir(), &api.stop, nil, "webhooks", "listen", "--forward-to", receiver.URL, "--env", env, "--json")

	var objects []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(got.stdout), "\n") {
		var object map[string]any
		if err := json.Unmarshal([]byte(line), &object); err != nil {
			t.Fatalf("%q is not one JSON object: %v", line, err)
		}
		objects = append(objects, object)
	}
	if got.code != 0 || len(objects) != 3 || objects[0]["listening"] != "lsn_1" || objects[0]["saved"] != true || objects[2]["stopped"] != true {
		t.Fatalf("got %+v", got)
	}
	if event := objects[1]; event["event"] != "message.received" || event["webhook_id"] != "msg_1" || event["status"] != float64(200) || event["duration_ms"] == nil {
		t.Errorf("printed %v", event)
	}
}

func TestListenRefusesALiveKeyAndAnAddressThatIsNotHTTPBeforeAnyCall(t *testing.T) {
	api := newListenAPI(t)
	env := project(t, "APP_NAME=shop")

	live := listenRun(t, api.server.URL, t.TempDir(), &api.stop, nil, "webhooks", "listen", "--forward-to", "http://localhost:3000/hooks", "--env", env, "--api-key", "abx_live_key")
	local := listenRun(t, api.server.URL, t.TempDir(), &api.stop, nil, "webhooks", "listen", "--forward-to", "localhost:3000/hooks", "--env", env, "--api-key", "abx_test_key")

	if live.code != 1 || !strings.Contains(live.stderr, "live key") || local.code != 1 || !strings.Contains(local.stderr, "http or https") || len(api.called()) != 0 {
		t.Errorf("live %+v, local %+v, called %q", live, local, api.called())
	}
}

func TestListenWithTheAgentsSignInSendsTheWorkspaceAndRenewsTheToken(t *testing.T) {
	api := newAgentAPI(t)
	config, folder := signedUp(t, api)
	var stop context.CancelFunc
	polls := 0
	api.listen = func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":"lsn_1","secret":"`+listenSecret+`","expires_at":"2026-12-12T12:10:00Z"}`)
		case r.Method == http.MethodGet && polls == 0:
			polls++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"The token ran out."}}`)
		case r.Method == http.MethodGet:
			stop()
			_, _ = io.WriteString(w, `{"events":[],"next":null,"retry_after":2}`)
		}
	}
	trades := func() int { return strings.Count(strings.Join(api.calls, "\n"), "POST /area/oauth/token") }
	before := trades()

	got := listenRun(t, api.server.URL, config, &stop, nil, "webhooks", "listen", "--forward-to", "http://localhost:3000/hooks", "--workspace", "w2", "--env", filepath.Join(folder, ".env.listen"))

	if got.code != 0 || trades()-before != 2 {
		t.Fatalf("got %+v after %q", got, api.calls)
	}
	opened := api.headers[len(api.headers)-4]
	if opened.Get("Authorization") != "Bearer token-before" || opened.Get("Workspace") != "w2" {
		t.Errorf("opened with %v", opened)
	}
	if secret, _ := readEnvValue(filepath.Join(folder, ".env.listen"), secretVariable); secret != listenSecret {
		t.Errorf("saved %q", secret)
	}
}
