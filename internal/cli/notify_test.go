package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNotify(t *testing.T) {
	const summary = "Runner EOL audit: 2 runners (1 overdue, 0 warning, 0 unknown), 3 pinned refs (0 overdue, 1 warning, 1 floating)."
	for _, provider := range []string{"slack", "teams"} {
		t.Run(provider, func(t *testing.T) {
			requests := make(chan map[string]json.RawMessage, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]json.RawMessage
				if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" ||
					json.NewDecoder(r.Body).Decode(&payload) != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				requests <- payload
				w.WriteHeader(http.StatusAccepted)
			}))
			defer server.Close()

			t.Setenv("RUNNER_EOL_WEBHOOK_URL", server.URL+"/secret-path")
			cmd := newNotifyCmd(server.Client())
			cmd.SetArgs([]string{writeNotifyFixture(t), "--provider", provider})
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			select {
			case payload := <-requests:
				if provider == "slack" {
					if !strings.Contains(string(payload["blocks"]), summary) ||
						!strings.Contains(string(payload["blocks"]), "plain_text") {
						t.Fatalf("unexpected Slack blocks: %s", payload["blocks"])
					}
				} else if string(payload["type"]) != `"message"` ||
					!strings.Contains(string(payload["attachments"]), "application/vnd.microsoft.card.adaptive") ||
					!strings.Contains(string(payload["attachments"]), summary) {
					t.Fatalf("unexpected Teams payload: %v", payload)
				}
			default:
				t.Fatal("no webhook POST received")
			}
		})
	}
}

func TestNotifyRefusesRedirectWithoutExposingURL(t *testing.T) {
	const secret = "sensitive-path"
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("webhook request followed a redirect")
		w.WriteHeader(http.StatusOK)
	}))
	defer destination.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", destination.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	t.Setenv("RUNNER_EOL_WEBHOOK_URL", server.URL+"/"+secret)
	cmd := newNotifyCmd(server.Client())
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	cmd.SetArgs([]string{writeNotifyFixture(t), "--provider", "slack"})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "307") || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected a safe HTTP 307 error, got %v", err)
	}
}

func writeNotifyFixture(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(path, []byte(`{"tool":"runner-eol","command":"audit","summary":{"runners":2,"overdue_runners":1,"pinned_refs":3,"pinned_warning":1,"pinned_floating":1}}`), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
