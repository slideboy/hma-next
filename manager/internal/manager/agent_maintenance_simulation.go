package manager

import (
	"regexp"
	"sort"
	"time"

	"hma-next/internal/storage"
)

var aptSimulationVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+:~_-]*$`)

func validAPTSimulationVersion(value string) bool {
	return len(value) > 0 && len(value) <= 192 && aptSimulationVersionPattern.MatchString(value)
}

func validAPTSimulationReport(report storage.AgentAPTSimulationReport, now time.Time) bool {
	switch report.Status {
	case "error":
		return report.Plan == nil && report.CheckedAt == nil &&
			(report.ErrorCode == "simulation_failed" || report.ErrorCode == "invalid_result")
	case "ok":
		if report.Plan == nil || report.ErrorCode != "" || report.CheckedAt == nil ||
			report.CheckedAt.IsZero() || report.CheckedAt.After(now.Add(5*time.Minute)) {
			return false
		}
	default:
		return false
	}
	p := report.Plan
	if p.NotUpgraded < 0 || p.NotUpgraded > 5000 || p.Upgrades == nil ||
		p.Installs == nil || p.Removals == nil || p.Operations == nil ||
		len(p.Operations) > 5000 || len(p.Upgrades)+len(p.Installs)+len(p.Removals) != len(p.Operations) ||
		!sort.StringsAreSorted(p.Upgrades) || !sort.StringsAreSorted(p.Installs) || !sort.StringsAreSorted(p.Removals) {
		return false
	}
	type classified struct{ action string }
	lists := make(map[string]classified, len(p.Operations))
	for _, list := range []struct {
		action string
		names  []string
	}{{"upgrade", p.Upgrades}, {"install", p.Installs}, {"remove", p.Removals}} {
		for _, name := range list.names {
			if len(name) > 128 || !aptMaintenanceNamePattern.MatchString(name) {
				return false
			}
			if _, exists := lists[name]; exists {
				return false
			}
			lists[name] = classified{action: list.action}
		}
	}
	prev := ""
	for _, op := range p.Operations {
		if op.Name <= prev || len(op.Name) > 128 || !aptMaintenanceNamePattern.MatchString(op.Name) {
			return false
		}
		prev = op.Name
		category, ok := lists[op.Name]
		if !ok {
			return false
		}
		switch op.Action {
		case "upgrade":
			if category.action != "upgrade" || !validAPTSimulationVersion(op.CurrentVersion) ||
				!validAPTSimulationVersion(op.TargetVersion) || op.CurrentVersion == op.TargetVersion {
				return false
			}
		case "install":
			if category.action != "install" || op.CurrentVersion != "" || !validAPTSimulationVersion(op.TargetVersion) {
				return false
			}
		case "remove", "purge":
			if category.action != "remove" || !validAPTSimulationVersion(op.CurrentVersion) || op.TargetVersion != "" {
				return false
			}
		default:
			return false
		}
		delete(lists, op.Name)
	}
	return len(lists) == 0
}
