package cli

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/canblmz1/gh-runner-eol/internal/eol"
	"github.com/canblmz1/gh-runner-eol/internal/scan"
)

var runnerReleaseVersion = regexp.MustCompile(`^2\.[0-9]{3}\.[0-9]+$`)

func newFixCmd(g *globals) *cobra.Command {
	var apply bool
	cmd := &cobra.Command{
		Use:     "fix [DIR]",
		Short:   "Preview or apply upgrades for overdue or expiring runner pins",
		Example: "  gh runner-eol fix ./infra --org acme",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if g.format != "table" || g.output != "" {
				return errors.New("fix writes a plain-text preview to stdout; omit --format and --output")
			}
			scope, err := g.scopeFrom("")
			if err != nil {
				return err
			}

			dir := "."
			if len(args) == 1 {
				dir = args[0]
			}
			info, err := os.Stat(dir)
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("fix expects a directory, got %q", dir)
			}
			pins, err := scan.Dir(dir)
			if err != nil {
				return err
			}
			pins = slices.DeleteFunc(pins, func(pin scan.Finding) bool {
				return pin.VersionColumn == 0
			})
			if len(pins) == 0 {
				return nil
			}

			client, err := g.newClient()
			if err != nil {
				return err
			}
			assessments, lookupErrors := g.assessVersions(cmd.Context(), client, scope, scan.Versions(pins))
			if len(lookupErrors) > 0 {
				return errors.New(strings.Join(lookupErrors, "\n"))
			}
			pins = slices.DeleteFunc(pins, func(pin scan.Finding) bool {
				status := assessments[pin.Version].Status
				return status != eol.StatusOverdue && status != eol.StatusWarning
			})
			if len(pins) == 0 {
				return nil
			}

			latest, err := client.LatestRunnerRelease(cmd.Context())
			if err != nil {
				return err
			}
			latest = strings.TrimPrefix(latest, "v")
			latestParts, err := runnerVersionParts(latest)
			if err != nil {
				return err
			}
			schedule, err := client.GetDeprecation(cmd.Context(), scope, latest)
			if err != nil {
				return err
			}
			target := eol.Assess(schedule, g.now(), g.warnDays)
			if target.Version != latest || target.RegistrationBlocked ||
				(target.Status != eol.StatusCurrent && target.Status != eol.StatusHealthy) {
				return fmt.Errorf("latest runner release %s is not verified as supported for %s", latest, scope)
			}

			pins = slices.DeleteFunc(pins, func(pin scan.Finding) bool {
				pinnedParts, err := runnerVersionParts(pin.Version)
				return err != nil || slices.Compare(pinnedParts[:], latestParts[:]) >= 0
			})
			if apply {
				if err := applyRunnerPins(dir, pins, latest); err != nil {
					return err
				}
			}
			for _, pin := range pins {
				if _, err := fmt.Fprintf(g.stdout, "%s:%d:%d %s -> %s\n",
					pin.Path, pin.Line, pin.VersionColumn, pin.Version, latest); err != nil {
					return err
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&apply, "apply", false, "rewrite the matching version pins in place")
	return cmd
}

func runnerVersionParts(version string) ([3]int, error) {
	var parts [3]int
	if !runnerReleaseVersion.MatchString(version) {
		return parts, fmt.Errorf("unsupported runner version %q", version)
	}
	_, err := fmt.Sscanf(version, "%d.%d.%d", &parts[0], &parts[1], &parts[2])
	return parts, err
}
