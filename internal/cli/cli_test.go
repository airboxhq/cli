package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airboxhq/airbox-go"
)

type result struct {
	stdout, stderr string
	code           int
}

// run runs the CLI against server as the API and the docs site, with no saved key unless a test saves one.
func run(t *testing.T, server *httptest.Server, stdin string, tty bool, args ...string) result {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if server != nil {
		t.Setenv("AIRBOX_BASE_URL", server.URL+"/v1")
		t.Setenv("AIRBOX_SITE_URL", server.URL)
	}

	var stdout, stderr bytes.Buffer
	a := &app{version: "1.2.3", stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr, tty: tty}
	code := a.run(args)

	return result{stdout.String(), stderr.String(), code}
}

func decode(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		t.Fatalf("the body is not JSON: %v", err)
	}

	return body
}

func TestSendTextPostsTheMessageWithTheKeyAndTheCLIsName(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := decode(t, r)
		switch {
		case r.Method != http.MethodPost || r.URL.Path != "/v1/messages":
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		case r.Header.Get("Authorization") != "Bearer abx_test_key":
			t.Errorf("got Authorization %q", r.Header.Get("Authorization"))
		case !strings.HasPrefix(r.Header.Get("User-Agent"), "airbox-cli/1.2.3 airbox-go/"):
			t.Errorf("got User-Agent %q", r.Header.Get("User-Agent"))
		case r.Header.Get("Idempotency-Key") != "order-1042":
			t.Errorf("got Idempotency-Key %q", r.Header.Get("Idempotency-Key"))
		case body["to"] != "+77011234567" || body["channel"] != "auto" || body["type"] != "text":
			t.Errorf("got body %v", body)
		case body["text"].(map[string]any)["body"] != "Your order is ready":
			t.Errorf("got text %v", body["text"])
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":"0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e","status":"sent"}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	got := run(t, server, "", false, "messages", "send", "--to", "+77011234567", "--text", "Your order is ready", "--idempotency-key", "order-1042")

	if got.code != 0 || !strings.Contains(got.stdout, `"status": "sent"`) {
		t.Fatalf("got %+v", got)
	}
}

func TestSendTemplateGoesOnWhatsAppWithItsParametersInOrder(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := decode(t, r)
		template := body["template"].(map[string]any)
		if body["channel"] != "whatsapp" || body["type"] != "template" || template["name"] != "order_ready" || template["language"] != "en" {
			t.Errorf("got body %v", body)
		}
		if params, _ := json.Marshal(template["parameters"]); string(params) != `["1042","Asel"]` {
			t.Errorf("got parameters %s", params)
		}
		_, _ = io.WriteString(w, `{"id":"1","status":"sent"}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	got := run(t, server, "", false, "messages", "send", "--to", "+77011234567", "--template", "order_ready", "--language", "en", "--param", "1042", "--param", "Asel")

	if got.code != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestSendDataReadsTheWholeBodyFromStandardInputAndToOverridesIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := decode(t, r)
		buttons := body["buttons"].(map[string]any)
		if body["to"] != "+77019998877" || body["type"] != "buttons" || buttons["body"] != "Confirm?" {
			t.Errorf("got body %v", body)
		}
		_, _ = io.WriteString(w, `{"id":"1","status":"sent"}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")
	data := `{"to":"+77011234567","channel":"whatsapp","type":"buttons","buttons":{"body":"Confirm?","options":[{"id":"yes","title":"Yes"}]}}`

	got := run(t, server, data, false, "messages", "send", "--data", "-", "--to", "+77019998877")

	if got.code != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestSendRefusesTwoThingsAtOnceAndAnUnknownField(t *testing.T) {
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	two := run(t, nil, "", false, "messages", "send", "--to", "+77011234567", "--text", "hi", "--image", "https://example.com/a.png")
	unknown := run(t, nil, `{"to":"+77011234567","txt":"hi"}`, false, "messages", "send", "--data", "-")

	if two.code != 1 || !strings.Contains(two.stderr, "not --text and --image") {
		t.Errorf("got %+v", two)
	}
	if unknown.code != 1 || !strings.Contains(unknown.stderr, `unknown field \"txt\"`) {
		t.Errorf("got %+v", unknown)
	}
}

func TestARefusalGivesTheAPIsCodeAndRequestIDAsJSONToAgentsAndAsTextInATerminal(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"error":{"code":"outside_window","message":"Send a template.","request_id":"req_1","message_id":"m_1"}}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	agent := run(t, server, "", false, "messages", "send", "--to", "+77011234567", "--text", "hi")
	person := run(t, server, "", true, "messages", "send", "--to", "+77011234567", "--text", "hi")

	var refusal struct {
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal([]byte(agent.stderr), &refusal); err != nil || agent.code != 1 {
		t.Fatalf("got %+v", agent)
	}
	if refusal.Error["code"] != "outside_window" || refusal.Error["request_id"] != "req_1" || refusal.Error["message_id"] != "m_1" || refusal.Error["status"] != float64(422) {
		t.Errorf("got %v", refusal.Error)
	}
	if person.stderr != "Error: Send a template.\n  code: outside_window\n  request: req_1\n" {
		t.Errorf("got %q", person.stderr)
	}
}

func TestContactsListPrintsATableInATerminalWithTheNextPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "1" {
			t.Errorf("got query %s", r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"c_1","name":"Asel","phone":"+77011234567","user_id":null,"channel":"whatsapp","consent":true},{"id":"c_2","name":"Dana","phone":null,"user_id":"KZ.13491208655302741918","channel":"whatsapp","consent":true}],"has_more":true}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	got := run(t, server, "", true, "contacts", "list", "--limit", "1")

	if !strings.Contains(got.stdout, "PHONE") || !strings.Contains(got.stdout, "USER ID") {
		t.Errorf("got stdout %q", got.stdout)
	}
	if !strings.Contains(got.stdout, "c_1  Asel  +77011234567                           whatsapp  true") {
		t.Errorf("got stdout %q", got.stdout)
	}
	if !strings.Contains(got.stdout, "c_2  Dana                KZ.13491208655302741918  whatsapp  true") || strings.Contains(got.stdout, "null") {
		t.Errorf("got stdout %q", got.stdout)
	}
	if got.stderr != "More: airbox contacts list --after c_2\n" {
		t.Errorf("got stderr %q", got.stderr)
	}
}

func TestLoginChecksTheKeySavesItForTheNextCommandsAndLogoutRemovesIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer abx_test_saved" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"Wrong key."}}`)
			return
		}
		_, _ = io.WriteString(w, `{"data":[{"channel":"whatsapp","status":"connected","sends_to":"simulator"}]}`)
	}))
	defer server.Close()
	config := t.TempDir()
	t.Setenv("AIRBOX_BASE_URL", server.URL+"/v1")

	var stdout, stderr bytes.Buffer
	steps := []struct {
		stdin string
		args  []string
		code  int
	}{
		{"sk_test_old\n", []string{"login"}, 1},
		{"abx_test_wrong\n", []string{"login"}, 1},
		{"abx_test_saved\n", []string{"login"}, 0},
		{"", []string{"channels", "list"}, 0},
		{"", []string{"logout"}, 0},
		{"", []string{"channels", "list"}, 1},
	}
	for _, step := range steps {
		t.Setenv("XDG_CONFIG_HOME", config)
		stdout.Reset()
		stderr.Reset()
		a := &app{version: "1.2.3", stdin: strings.NewReader(step.stdin), stdout: &stdout, stderr: &stderr}
		if code := a.run(step.args); code != step.code {
			t.Fatalf("%v gave %d, want %d: %s", step.args, code, step.code, stderr.String())
		}
		if step.args[0] == "login" && step.code == 0 {
			info, err := os.Stat(filepath.Join(config, "airbox", "config.json"))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("the key file: %v %v", info, err)
			}
		}
	}
	if !strings.Contains(stderr.String(), "no API key") {
		t.Errorf("after logout: %q", stderr.String())
	}
}

func TestWebhooksTriggerSignsAnEventTheSDKVerifiesWithTheSecretFromTheFlagTheEnvironmentOrTheFoldersEnv(t *testing.T) {
	secret := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		event, err := airbox.VerifyWebhook(body, r.Header, secret)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if message, ok := event.Data.(*airbox.InboundMessage); !ok || message.Text.Body == "" {
			t.Errorf("got %#v", event.Data)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	good := run(t, nil, "", false, "webhooks", "trigger", server.URL, "--secret", secret)
	wrong := run(t, nil, "", false, "webhooks", "trigger", server.URL, "--secret", "whsec_d3Jvbmc=")

	if good.code != 0 || !strings.Contains(good.stdout, `"status": 204`) {
		t.Errorf("got %+v", good)
	}
	if wrong.code != 1 || !strings.Contains(wrong.stderr, "answered 400") {
		t.Errorf("got %+v", wrong)
	}

	t.Chdir(filepath.Dir(project(t, "AIRBOX_WEBHOOK_SECRET="+secret)))
	t.Setenv("AIRBOX_WEBHOOK_SECRET", "")
	fromFile := run(t, nil, "", false, "webhooks", "trigger", server.URL)
	t.Setenv("AIRBOX_WEBHOOK_SECRET", "whsec_d3Jvbmc=")
	environmentFirst := run(t, nil, "", false, "webhooks", "trigger", server.URL)

	if fromFile.code != 0 || !strings.Contains(fromFile.stdout, `"status": 204`) {
		t.Errorf("got %+v", fromFile)
	}
	if environmentFirst.code != 1 || !strings.Contains(environmentFirst.stderr, "answered 400") {
		t.Errorf("got %+v", environmentFirst)
	}
}

func TestWebhooksTriggerSendsASampleOfEachEventWithTheKeysOfProductionsOpenAPI(t *testing.T) {
	secret := "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	keys := map[string][]string{
		"message.received": {"id", "contact_id", "from", "user_id", "username", "name", "channel", "type", "text", "reply_to", "edited_at", "received_at", "free_text_until"},
		"message.reaction": {"message_id", "contact_id", "from", "user_id", "username", "channel", "emoji", "action", "reacted_at"},
		"message.edited":   {"id", "contact_id", "from", "user_id", "username", "channel", "text", "edit_count", "edited_at"},
	}
	var seen []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if _, err := airbox.VerifyWebhook(body, r.Header, secret); err != nil {
			t.Errorf("not verified: %v", err)
		}
		var envelope map[string]any
		_ = json.Unmarshal(body, &envelope)
		seen = append(seen, envelope)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	for event, want := range keys {
		got := run(t, nil, "", false, "webhooks", "trigger", server.URL, "--secret", secret, "--event", event)
		if got.code != 0 {
			t.Fatalf("%s: %+v", event, got)
		}
		last := seen[len(seen)-1]
		data, _ := last["data"].(map[string]any)
		if last["type"] != event || len(data) != len(want) {
			t.Errorf("%s: got %v", event, last)
		}
		for _, key := range want {
			if _, ok := data[key]; !ok {
				t.Errorf("%s has no %s", event, key)
			}
		}
	}
}

func TestDocsSearchRanksATitleMatchFirstAndReadTakesAnAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/docs/search.json":
			_, _ = io.WriteString(w, `[
				{"t":"Sending messages","g":"","h":"Templates","u":"https://airboxhq.dev/docs/sending#templates","x":"Send a template","k":""},
				{"t":"Templates and consent","g":"","h":"","u":"https://airboxhq.dev/docs/templates","x":"Templates outside the window","k":""},
				{"t":"Webhooks","g":"","h":"","u":"https://airboxhq.dev/docs/webhooks","x":"Signed events","k":""}
			]`)
		case "/docs/webhooks.md":
			_, _ = io.WriteString(w, "# Webhooks\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	search := run(t, server, "", false, "docs", "search", "templates")
	read := run(t, server, "", false, "docs", "read", "https://airboxhq.dev/docs/webhooks#verifying-the-signature")
	missing := run(t, server, "", false, "docs", "read", "../etc/passwd")

	var hits []hit
	if err := json.Unmarshal([]byte(search.stdout), &hits); err != nil || len(hits) != 2 {
		t.Fatalf("got %+v", search)
	}
	if hits[0].Title != "Templates and consent" || hits[0].Markdown != server.URL+"/docs/templates.md" {
		t.Errorf("got %+v", hits[0])
	}
	if read.stdout != "# Webhooks\n" {
		t.Errorf("got %+v", read)
	}
	if missing.code != 1 {
		t.Errorf("got %+v", missing)
	}
}

func TestEveryCommandReadsTheKeyAndItsAddressFromTheFoldersEnvAfterTheFlagAndTheEnvironment(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
		}
		_, _ = io.WriteString(w, `{"id":"0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e","status":"delivered"}`)
	}))
	defer server.Close()
	env := project(t, "AIRBOX_API_KEY=abx_test_project", "AIRBOX_BASE_URL="+server.URL+"/v1")
	t.Chdir(filepath.Dir(env))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := saveConfig(config{APIKey: "abx_test_saved"}); err != nil {
		t.Fatal(err)
	}
	simulate := []string{"simulate", "--from", "+77011234567", "--text", "Hello"}
	get := []string{"messages", "get", "0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e"}

	steps := []struct {
		key, base string
		args      []string
		want      string
	}{
		{"", "", simulate, "POST /v1/test/inbound Bearer abx_test_project"},
		{"", "", get, "GET /v1/messages/0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e Bearer abx_test_project"},
		{"", server.URL + "/v1", append([]string{"--api-key", "abx_test_flag"}, simulate...), "POST /v1/test/inbound Bearer abx_test_flag"},
		{"abx_test_environment", server.URL + "/v1", get, "GET /v1/messages/0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e Bearer abx_test_environment"},
		{"", server.URL + "/v1", simulate, "POST /v1/test/inbound Bearer abx_test_saved"},
	}
	for number, step := range steps {
		if number == len(steps)-1 {
			if err := os.Remove(env); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("AIRBOX_API_KEY", step.key)
		t.Setenv("AIRBOX_BASE_URL", step.base)
		calls = nil
		var stdout, stderr bytes.Buffer
		a := &app{version: "1.2.3", stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr}
		if code := a.run(step.args); code != 0 || len(calls) != 1 || calls[0] != step.want {
			t.Fatalf("%v gave %d and %v, want %q: %s", step.args, code, calls, step.want, stderr.String())
		}
	}
}

func TestAWorkspaceNobodyClaimedInTimeSaysToSignUpAgainWithExitCode4(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"claim_expired","message":"Nobody claimed this workspace in time. Sign up again."}}`)
	}))
	defer server.Close()
	t.Setenv("AIRBOX_API_KEY", "abx_test_key")

	text := run(t, server, "", true, "messages", "get", "0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e")
	agent := run(t, server, "", false, "messages", "get", "0199c5e2-6a29-7b40-8e0d-2f1c3a4b5d6e")

	if text.code != exitClaimExpired || text.stderr != "Error: nobody claimed the workspace in time: run airbox signup again\n  code: claim_expired\n" {
		t.Errorf("in a terminal got %+v", text)
	}
	if agent.code != exitClaimExpired || !strings.Contains(agent.stderr, `"code":"claim_expired","message":"nobody claimed the workspace in time: run airbox signup again"`) {
		t.Errorf("through a pipe got %+v", agent)
	}
}

func TestLoginSavesAnAccountKeyNextToTheWorkspaceKeyAndLogoutRemovesBoth(t *testing.T) {
	api := newAgentAPI(t)
	api.account = `{"data":[]}`
	api.extra = map[string]func(http.ResponseWriter, *http.Request){
		"GET /v1/channels": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"data":[]}`)
		},
	}
	config := t.TempDir()
	path := filepath.Join(config, "airbox", "config.json")

	for _, key := range []string{"abx_test_saved", "abx_acct_saved"} {
		t.Setenv("XDG_CONFIG_HOME", config)
		t.Setenv("AIRBOX_BASE_URL", api.server.URL+"/v1")
		var stdout, stderr bytes.Buffer
		a := &app{version: "1.2.3", stdin: strings.NewReader(key + "\n"), stdout: &stdout, stderr: &stderr}
		if code := a.run([]string{"login"}); code != 0 {
			t.Fatalf("%s gave %d: %s", key, code, stderr.String())
		}
	}
	var saved map[string]string
	if err := json.Unmarshal([]byte(read(t, path)), &saved); err != nil || saved["api_key"] != "abx_test_saved" || saved["account_key"] != "abx_acct_saved" {
		t.Fatalf("saved %v: %v", saved, err)
	}

	var stdout, stderr bytes.Buffer
	a := &app{version: "1.2.3", stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr}
	if code := a.run([]string{"logout"}); code != 0 {
		t.Fatalf("logout gave %d", code)
	}
	if _, err := os.Stat(path); err == nil {
		t.Error("kept the file")
	}
}

func TestLoginRefusesAnAccountKeyTheAPIRefuses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"code":"unauthenticated","message":"Wrong key."}}`)
	}))
	defer server.Close()
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("AIRBOX_BASE_URL", server.URL+"/v1")

	var stdout, stderr bytes.Buffer
	a := &app{version: "1.2.3", stdin: strings.NewReader("abx_acct_wrong\n"), stdout: &stdout, stderr: &stderr}

	if code := a.run([]string{"login"}); code != 1 || !strings.Contains(stderr.String(), "unauthenticated") {
		t.Fatalf("gave %d: %s", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(config, "airbox", "config.json")); err == nil {
		t.Error("saved the key")
	}
}
