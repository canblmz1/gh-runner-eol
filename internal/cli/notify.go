package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/canblmz1/gh-runner-eol/internal/report"
)

const webhookURLEnv = "RUNNER_EOL_WEBHOOK_URL"

func newNotifyCmd(client *http.Client) *cobra.Command {
	var provider string
	cmd := &cobra.Command{
		Use:   "notify REPORT.json",
		Short: "Send runner EOL report counts to Slack or Teams",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if provider != "slack" && provider != "teams" {
				return fmt.Errorf("provide --provider slack or --provider teams")
			}
			endpoint, err := url.Parse(strings.TrimSpace(os.Getenv(webhookURLEnv)))
			if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" ||
				endpoint.User != nil || endpoint.Fragment != "" {
				return fmt.Errorf("%s must contain a valid HTTPS webhook URL", webhookURLEnv)
			}
			data, err := os.ReadFile(args[0])
			if err != nil {
				return fmt.Errorf("read report: %w", err)
			}
			var r struct {
				Tool    string          `json:"tool"`
				Command string          `json:"command"`
				Summary *report.Summary `json:"summary"`
			}
			if err := json.Unmarshal(data, &r); err != nil {
				return fmt.Errorf("decode JSON report: %w", err)
			}
			if r.Tool != "runner-eol" || (r.Command != "audit" && r.Command != "scan") || r.Summary == nil {
				return fmt.Errorf("expected a runner-eol audit or scan JSON report")
			}

			s := r.Summary
			message := fmt.Sprintf("Runner EOL %s: %d runners (%d overdue, %d warning, %d unknown), %d pinned refs (%d overdue, %d warning, %d floating).",
				r.Command, s.Runners, s.Overdue, s.Warning, s.Unknown, s.PinnedTotal, s.PinnedOverdue, s.PinnedWarning, s.PinnedFloating)
			body, err := json.Marshal(webhookPayload(provider, message))
			if err != nil {
				return fmt.Errorf("encode webhook payload: %w", err)
			}
			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodPost, endpoint.String(), bytes.NewReader(body))
			if err != nil {
				return fmt.Errorf("could not create webhook request")
			}
			req.Header.Set("Content-Type", "application/json")
			delivery := *client
			delivery.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			resp, err := delivery.Do(req)
			if err != nil {
				// Transport errors can include the full URL, which is a secret.
				return fmt.Errorf("webhook request failed")
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&provider, "provider", "", "webhook provider: slack or teams")
	return cmd
}

func webhookPayload(provider, message string) map[string]any {
	if provider == "slack" {
		return map[string]any{
			"text": message,
			"blocks": []any{map[string]any{
				"type": "section",
				"text": map[string]string{"type": "plain_text", "text": message},
			}},
		}
	}
	return map[string]any{
		"type": "message",
		"attachments": []any{map[string]any{
			"contentType": "application/vnd.microsoft.card.adaptive",
			"content": map[string]any{
				"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
				"type":    "AdaptiveCard",
				"version": "1.2",
				"body":    []any{map[string]any{"type": "TextBlock", "text": message, "wrap": true}},
			},
		}},
	}
}
