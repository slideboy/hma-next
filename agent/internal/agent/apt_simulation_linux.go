//go:build linux

package agent

import (
	"bufio"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// APTSimulationOperation is an observed effect of a read-only simulation,
// NOT an authorization to perform it.
type APTSimulationOperation struct {
	Action         string `json:"action"` // upgrade, install, remove, purge
	Name           string `json:"name"`
	CurrentVersion string `json:"currentVersion,omitempty"`
	TargetVersion  string `json:"targetVersion,omitempty"`
}

type APTSimulationPlan struct {
	Upgrades    []string                 `json:"upgrades"`
	Installs    []string                 `json:"installs"`
	Removals    []string                 `json:"removals"`
	NotUpgraded int                      `json:"notUpgraded"`
	Operations  []APTSimulationOperation `json:"operations"`
}

var (
	aptSimulationSummary = regexp.MustCompile(`^(\d+) upgraded, (\d+) newly installed, (\d+) to remove and (\d+) not upgraded\.$`)
	aptSimulationInst    = regexp.MustCompile(`^Inst (\S+)(?: \[([^\] ]+)\])? \(([^ ()]+)(?: [^()\r\n]*)?\)(?: \[[A-Za-z0-9.+:_/ -]*\])?$`)
	aptSimulationRem     = regexp.MustCompile(`^(Remv|Purg) (\S+) \[([^\] ]+)\]$`)
	aptSimulationConf    = regexp.MustCompile(`^Conf (\S+) \(([^ ()]+)(?: [^()\r\n]*)?\)(?: \[[A-Za-z0-9.+:_/ -]*\])?$`)
	aptSimulationName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*(:[A-Za-z0-9_-]+)?$`)
	aptSimulationVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+:~_-]*$`)
)

// ParseAPTSimulation reads the standard output of a successful apt-get -s
// command under LC_ALL=C. Callers MUST also verify the process exit status.
// It deliberately fails closed on incomplete or ambiguous package actions.
func ParseAPTSimulation(output string) (APTSimulationPlan, error) {
	var plan APTSimulationPlan
	if len(output) == 0 || len(output) > 1<<20 || strings.IndexByte(output, 0) >= 0 {
		return plan, errors.New("invalid APT simulation output")
	}
	scan := bufio.NewScanner(strings.NewReader(output))
	scan.Buffer(make([]byte, 4096), 1<<20)
	seen := make(map[string]APTSimulationOperation)
	confirmed := make(map[string]bool)
	lists, state, foundSummary := false, false, false
	var counts [4]int
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		switch {
		case strings.HasPrefix(line, "E:"), strings.HasPrefix(line, "W:"), strings.HasPrefix(line, "Err:"), strings.HasPrefix(line, "WARNING:"):
			return APTSimulationPlan{}, errors.New("APT reported an error or warning")
		case line == "Reading package lists... Done" || line == "Reading package lists...":
			lists = true
		case line == "Reading state information... Done" || line == "Reading state information...":
			state = true
		case aptSimulationSummary.MatchString(line):
			if foundSummary || !lists || !state {
				return APTSimulationPlan{}, errors.New("incomplete or duplicate APT summary")
			}
			foundSummary = true
			matches := aptSimulationSummary.FindStringSubmatch(line)
			for i := range counts {
				n, err := strconv.Atoi(matches[i+1])
				if err != nil || n > 5000 {
					return APTSimulationPlan{}, errors.New("invalid APT count")
				}
				counts[i] = n
			}
		case strings.HasPrefix(line, "Inst "):
			m := aptSimulationInst.FindStringSubmatch(line)
			if !foundSummary || m == nil || !validAPTSimulationNameVersion(m[1], m[3]) ||
				(m[2] != "" && !aptSimulationVersion.MatchString(m[2])) {
				return APTSimulationPlan{}, errors.New("invalid APT install/upgrade action")
			}
			action := "install"
			if m[2] != "" {
				action = "upgrade"
			}
			op := APTSimulationOperation{Action: action, Name: m[1], CurrentVersion: m[2], TargetVersion: m[3]}
			if err := addAPTSimulationOperation(&plan, seen, op); err != nil {
				return APTSimulationPlan{}, err
			}
			if action == "upgrade" {
				plan.Upgrades = append(plan.Upgrades, m[1])
			} else {
				plan.Installs = append(plan.Installs, m[1])
			}
		case strings.HasPrefix(line, "Remv "), strings.HasPrefix(line, "Purg "):
			m := aptSimulationRem.FindStringSubmatch(line)
			if !foundSummary || m == nil || !validAPTSimulationNameVersion(m[2], m[3]) {
				return APTSimulationPlan{}, errors.New("invalid APT removal action")
			}
			action := "remove"
			if m[1] == "Purg" {
				action = "purge"
			}
			op := APTSimulationOperation{Action: action, Name: m[2], CurrentVersion: m[3]}
			if err := addAPTSimulationOperation(&plan, seen, op); err != nil {
				return APTSimulationPlan{}, err
			}
			plan.Removals = append(plan.Removals, m[2])
		case strings.HasPrefix(line, "Conf "):
			m := aptSimulationConf.FindStringSubmatch(line)
			if !foundSummary || m == nil || !validAPTSimulationNameVersion(m[1], m[2]) {
				return APTSimulationPlan{}, errors.New("invalid APT configuration action")
			}
			op, ok := seen[m[1]]
			if !ok || op.TargetVersion != m[2] || confirmed[m[1]] {
				return APTSimulationPlan{}, errors.New("unexpected APT configuration")
			}
			confirmed[m[1]] = true
		case strings.HasPrefix(line, "Inst"), strings.HasPrefix(line, "Remv"), strings.HasPrefix(line, "Purg"), strings.HasPrefix(line, "Conf"):
			return APTSimulationPlan{}, errors.New("unrecognized APT action")
		}
	}
	if err := scan.Err(); err != nil {
		return APTSimulationPlan{}, fmt.Errorf("read APT simulation: %w", err)
	}
	if !foundSummary || counts[0] != len(plan.Upgrades) || counts[1] != len(plan.Installs) || counts[2] != len(plan.Removals) {
		return APTSimulationPlan{}, errors.New("missing or inconsistent APT summary")
	}
	plan.NotUpgraded = counts[3]
	sort.Strings(plan.Upgrades)
	sort.Strings(plan.Installs)
	sort.Strings(plan.Removals)
	sort.Slice(plan.Operations, func(i, j int) bool { return plan.Operations[i].Name < plan.Operations[j].Name })
	// Always encode an empty set as [], not null, in a future API contract.
	if plan.Upgrades == nil {
		plan.Upgrades = []string{}
	}
	if plan.Installs == nil {
		plan.Installs = []string{}
	}
	if plan.Removals == nil {
		plan.Removals = []string{}
	}
	if plan.Operations == nil {
		plan.Operations = []APTSimulationOperation{}
	}
	return plan, nil
}

func validAPTSimulationNameVersion(name, version string) bool {
	return aptSimulationName.MatchString(name) && aptSimulationVersion.MatchString(version)
}

func addAPTSimulationOperation(plan *APTSimulationPlan, seen map[string]APTSimulationOperation, op APTSimulationOperation) error {
	if _, duplicate := seen[op.Name]; duplicate || len(seen) >= 5000 {
		return errors.New("duplicate or excessive APT package action")
	}
	seen[op.Name] = op
	plan.Operations = append(plan.Operations, op)
	return nil
}
