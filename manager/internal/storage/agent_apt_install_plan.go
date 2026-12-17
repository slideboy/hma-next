package storage

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strings"
)

var installPlanName = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*(:[a-z0-9][a-z0-9-]*)?$`)
var installPlanVersion = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+:~_-]*$`)

func installPlanDigest(plan *AgentAPTSimulationPlan) string {
	if plan == nil || len(plan.Removals) != 0 || len(plan.Operations) == 0 || len(plan.Operations) > 5000 || len(plan.Upgrades)+len(plan.Installs) != len(plan.Operations) {
		return ""
	}
	expected := map[string]string{}
	for _, group := range []struct {
		action string
		names  []string
	}{{"upgrade", plan.Upgrades}, {"install", plan.Installs}} {
		for _, name := range group.names {
			if !installPlanName.MatchString(name) || len(name) > 128 || expected[name] != "" {
				return ""
			}
			expected[name] = group.action
		}
	}
	seen := map[string]bool{}
	entries := make([]string, 0, len(plan.Operations))
	for _, op := range plan.Operations {
		if expected[op.Name] != op.Action || expected[op.Name] == "" || len(op.TargetVersion) > 192 || !installPlanVersion.MatchString(op.TargetVersion) || op.CurrentVersion == op.TargetVersion {
			return ""
		}
		delete(expected, op.Name)
		if op.Action == "upgrade" {
			if len(op.CurrentVersion) > 192 || !installPlanVersion.MatchString(op.CurrentVersion) {
				return ""
			}
		} else if op.Action != "install" || op.CurrentVersion != "" {
			return ""
		}
		name := strings.TrimSuffix(strings.TrimSuffix(op.Name, ":amd64"), ":all")
		// The supported native simulation has a single row per package name.
		base, _, _ := strings.Cut(name, ":")
		if seen[base] {
			return ""
		}
		seen[base] = true
		entries = append(entries, op.Action+"\t"+name+"\t"+op.CurrentVersion+"\t"+op.TargetVersion)
	}
	if len(expected) != 0 {
		return ""
	}
	sort.Strings(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n") + "\n"))
	return hex.EncodeToString(sum[:])
}
