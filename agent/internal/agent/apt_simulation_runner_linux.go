//go:build linux

package agent

// The first step only computes an APT full-upgrade plan. It never installs,
// refreshes indexes, modifies dpkg state, or requests privileged operations.
import (
	"context"
	"errors"
	"os"
	"os/exec"
	"time"
)

const aptSimulationTimeout = 45 * time.Second
const aptSimulationLimit = 1 << 20

// runDebianAPTFullUpgradeSimulation observes the native APT plan without
// authorizing any privileged maintenance operation.
func runDebianAPTFullUpgradeSimulation(ctx context.Context) (APTSimulationPlan, error) {
	return runDebianAPTFullUpgradeSimulationWith(ctx, os.ReadFile, runAPTFullUpgradeSimulation)
}

func runDebianAPTFullUpgradeSimulationWith(
	ctx context.Context,
	readFile func(string) ([]byte, error),
	simulate func(context.Context) (APTSimulationPlan, error),
) (APTSimulationPlan, error) {
	return runDebianAPTSimulationWith(ctx, readFile, simulate, isDebianAPTOS)
}

func runDebianAPTSimulationWith(
	ctx context.Context,
	readFile func(string) ([]byte, error),
	simulate func(context.Context) (APTSimulationPlan, error),
	eligible func([]byte) bool,
) (APTSimulationPlan, error) {
	if ctx == nil || readFile == nil || simulate == nil || eligible == nil {
		return APTSimulationPlan{}, errors.New("APT simulation not configured")
	}
	if err := ctx.Err(); err != nil {
		return APTSimulationPlan{}, err
	}
	release, err := readAPTOSRelease(readFile)
	if err != nil || !eligible(release) {
		return APTSimulationPlan{}, errAPTUnsupportedOS
	}
	return simulate(ctx)
}

// Only this fixed, non-privileged simulation command is supported in D1.
// A later real upgrade must separately enforce an explicitly approved plan.
func newAPTFullUpgradeSimulationCommand(ctx context.Context) *exec.Cmd {
	return newAPTSimulationCommand(ctx, "full-upgrade")
}

func newAPTSimulationCommand(ctx context.Context, action string) *exec.Cmd {
	if action != "full-upgrade" && action != "autoremove" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/apt-get", "-s", action)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}
	cmd.Dir = "/"
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func runAPTFullUpgradeSimulation(ctx context.Context) (APTSimulationPlan, error) {
	return runAPTSimulation(ctx, "full-upgrade")
}

func runDebianAPTAutoremoveSimulation(ctx context.Context) (APTSimulationPlan, error) {
	return runDebianAPTSimulationWith(ctx, os.ReadFile,
		func(ctx context.Context) (APTSimulationPlan, error) {
			return runAPTSimulation(ctx, "autoremove")
		}, isDebianMaintenanceOS)
}

func runAPTSimulation(ctx context.Context, action string) (APTSimulationPlan, error) {
	return runAPTSimulationWith(ctx, action, func(ctx context.Context, args []string) ([]byte, error) {
		cmd := newAPTSimulationCommand(ctx, action)
		// Keep the command fixed: args are verified by the injected runner tests.
		if cmd == nil || len(args) != 2 || args[0] != "-s" || args[1] != action {
			return nil, errors.New("unsupported APT simulation")
		}
		stdout := &aptInventoryBoundedWriter{limit: aptSimulationLimit}
		stderr := &aptInventoryBoundedWriter{limit: 64 << 10}
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if err := cmd.Run(); err != nil {
			return nil, err
		}
		if stderr.buffer.Len() != 0 {
			return nil, errors.New("APT simulation emitted diagnostics")
		}
		return stdout.buffer.Bytes(), nil
	})
}

// The injected subprocess runner permits command/timeout/failure tests without
// ever running apt-get. Parsing is accepted only after a successful exit.
func runAPTFullUpgradeSimulationWith(
	ctx context.Context,
	run func(context.Context, []string) ([]byte, error),
) (APTSimulationPlan, error) {
	return runAPTSimulationWith(ctx, "full-upgrade", run)
}

func runAPTSimulationWith(
	ctx context.Context,
	action string,
	run func(context.Context, []string) ([]byte, error),
) (APTSimulationPlan, error) {
	if action != "full-upgrade" && action != "autoremove" {
		return APTSimulationPlan{}, errors.New("unsupported APT simulation")
	}
	if ctx == nil || run == nil {
		return APTSimulationPlan{}, errors.New("APT simulation not configured")
	}
	if err := ctx.Err(); err != nil {
		return APTSimulationPlan{}, err
	}
	runCtx, cancel := context.WithTimeout(ctx, aptSimulationTimeout)
	defer cancel()
	raw, err := run(runCtx, []string{"-s", action})
	if err := runCtx.Err(); err != nil {
		return APTSimulationPlan{}, err
	}
	if err != nil {
		return APTSimulationPlan{}, errors.New("APT simulation failed")
	}
	plan, err := ParseAPTSimulation(string(raw))
	if err != nil {
		return APTSimulationPlan{}, err
	}
	if action == "autoremove" {
		for _, op := range plan.Operations {
			if op.Action != "remove" {
				return APTSimulationPlan{}, errors.New("unexpected autoremove action")
			}
		}
	}
	return plan, nil
}
