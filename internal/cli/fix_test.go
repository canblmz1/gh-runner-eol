package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/canblmz1/gh-runner-eol/internal/gh"
)

type fixAPI func(string) (string, error)

func (f fixAPI) Get(_ context.Context, path string, out any) error {
	body, err := f(path)
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(body), out)
}

func TestFixPlansOnlyExactAtRiskUpgrades(t *testing.T) {
	dir := t.TempDir()
	source := "ARG RUNNER_VERSION=v2.336.9 # example 2.336.9\r\n" +
		"FROM ghcr.io/actions/actions-runner:latest\r\n" +
		"FROM ghcr.io/actions/actions-runner:2.336.9-custom\r\n" +
		"FROM ghcr.io/actions/actions-runner:2.336.9@sha256:example\r\n" +
		"ARG RUNNER_VERSION=2.336.11\r\n" +
		"ARG RUNNER_VERSION=2.336.8\r\n" +
		"FROM ghcr.io/actions/actions-runner:v2.336.7\r\n"
	path := filepath.Join(dir, "Dockerfile")
	if err := os.WriteFile(path, []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}

	prefix := "orgs/example/actions/runners/deprecations/"
	api := fixAPI(func(path string) (string, error) {
		switch path {
		case "repos/actions/runner/releases/latest":
			return `{"tag_name":"v2.336.10"}`, nil
		case prefix + "2.336.9", prefix + "2.336.11":
			return `{"runtime_deprecates_at":"2026-12-01T00:00:00Z"}`, nil
		case prefix + "2.336.7":
			return `{"runtime_deprecates_at":"2026-12-22T00:00:00Z"}`, nil
		case prefix + "2.336.8", prefix + "2.336.10":
			return `{"runtime_deprecates_at":null}`, nil
		default:
			return "", fmt.Errorf("unexpected API path %q", path)
		}
	})
	output, err := runFix(t, dir, api)
	if err != nil {
		t.Fatal(err)
	}
	want := "Dockerfile:1:21 2.336.9 -> 2.336.10\nDockerfile:7:38 2.336.7 -> 2.336.10\n"
	if output != want {
		t.Fatalf("got %q, want %q", output, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != source {
		t.Fatal("dry-run changed the source file")
	}

	if _, err := runFix(t, dir, api, "--apply"); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	wantSource := strings.Replace(source, "VERSION=v2.336.9", "VERSION=v2.336.10", 1)
	wantSource = strings.Replace(wantSource, "actions-runner:v2.336.7", "actions-runner:v2.336.10", 1)
	if string(data) != wantSource {
		t.Fatalf("applied source = %q, want %q", data, wantSource)
	}
}

func TestFixRejectsUnverifiedLatestRelease(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("ARG RUNNER_VERSION=2.336.9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	api := fixAPI(func(path string) (string, error) {
		switch path {
		case "repos/actions/runner/releases/latest":
			return `{"tag_name":"v2.336.10"}`, nil
		case "orgs/example/actions/runners/deprecations/2.336.9":
			return `{"runtime_deprecates_at":"2026-12-01T00:00:00Z"}`, nil
		case "orgs/example/actions/runners/deprecations/2.336.10":
			return "", gh.ErrNotFound
		default:
			return "", fmt.Errorf("unexpected API path %q", path)
		}
	})
	output, err := runFix(t, dir, api)
	if err == nil || !strings.Contains(err.Error(), "not verified as supported") || output != "" {
		t.Fatalf("got output %q and error %v", output, err)
	}
}

func TestFixApplyRefusesStalePinBeforeAnyWrites(t *testing.T) {
	dir := t.TempDir()
	const initial = "RUNNER_VERSION=2.336.9\n"
	const concurrent = "RUNNER_VERSION=2.336.15\n"
	first := filepath.Join(dir, "a.sh")
	second := filepath.Join(dir, "z.sh")
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	api := fixAPI(func(path string) (string, error) {
		switch path {
		case "repos/actions/runner/releases/latest":
			if err := os.WriteFile(second, []byte(concurrent), 0o600); err != nil {
				return "", err
			}
			return `{"tag_name":"v2.336.10"}`, nil
		case "orgs/example/actions/runners/deprecations/2.336.9":
			return `{"runtime_deprecates_at":"2026-12-01T00:00:00Z"}`, nil
		case "orgs/example/actions/runners/deprecations/2.336.10":
			return `{}`, nil
		default:
			return "", fmt.Errorf("unexpected API path %q", path)
		}
	})
	_, err := runFix(t, dir, api, "--apply")
	if err == nil || !strings.Contains(err.Error(), "runner pin changed since scan at z.sh:1") {
		t.Fatalf("got error %v", err)
	}
	for path, want := range map[string]string{first: initial, second: concurrent} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v; want %q", path, data, err, want)
		}
	}
}

func runFix(t *testing.T, dir string, api gh.Doer, flags ...string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	g := &globals{
		stdout:    &output,
		stderr:    &output,
		now:       func() time.Time { return time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC) },
		newClient: func() (*gh.Client, error) { return gh.NewClient(api), nil },
	}
	root := newRoot(g)
	root.SetArgs(append([]string{"fix", dir, "--org", "example"}, flags...))
	err := root.Execute()
	return output.String(), err
}
