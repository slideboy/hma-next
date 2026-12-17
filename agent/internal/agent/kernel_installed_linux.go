//go:build linux

package agent

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Recognize Debian's ABI-style and +debN kernel names only to identify
// the flavour. Version ordering belongs to linux-version, not this pattern.
var debianKernelPattern = regexp.MustCompile(
	`^[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9]+(?:\.[a-z0-9]+)*|\+deb[0-9]+(?:\.[0-9]+)?)-([a-z0-9]+(?:-[a-z0-9]+)*)$`,
)

func debianKernelFlavour(release string) string {
	if len(release) > 120 {
		return ""
	}
	match := debianKernelPattern.FindStringSubmatch(release)
	if match == nil {
		return ""
	}
	return match[1]
}

// Native comparator exit 1 means false, not a command failure. Any other
// failure or diagnostic makes the observation unknown.
func newerDebianKernel(ctx context.Context, a, b string) (bool, error) {
	if debianKernelFlavour(a) == "" || debianKernelFlavour(a) != debianKernelFlavour(b) {
		return false, errors.New("incompatible kernel releases")
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/linux-version", "compare", a, "gt", b)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "LANG=C"}
	stdout := &aptInventoryBoundedWriter{limit: 4096}
	stderr := &aptInventoryBoundedWriter{limit: 4096}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if stdout.buffer.Len() != 0 || stderr.buffer.Len() != 0 {
		return false, errors.New("unexpected linux-version output")
	}
	if err == nil {
		return true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return false, err
}

// Only installed packages of the running kernel's flavour qualify.
// An empty result means that the information is unavailable.
func latestInstalledDebianKernel(
	running string,
	output string,
	imageExists func(string) bool,
	newer func(string, string) (bool, error),
) string {
	flavour := debianKernelFlavour(running)
	if flavour == "" {
		return ""
	}

	latest := ""
	best := running

	for _, line := range strings.Split(output, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) != 2 {
			return ""
		}

		if fields[0] != "installed" ||
			!strings.HasPrefix(fields[1], "linux-image-") {
			continue
		}

		release := strings.TrimPrefix(fields[1], "linux-image-")
		release = strings.TrimSuffix(release, "-unsigned")

		if debianKernelFlavour(release) != flavour {
			continue
		}

		if release == running && latest == "" {
			latest = release
		} else if release != best {
			greater, err := newer(release, best)
			if err != nil {
				return ""
			}
			if greater {
				latest, best = release, release
			}
		}
	}

	if latest == "" || !imageExists(latest) {
		return ""
	}

	return latest
}

// Read the local dpkg database without running APT or changing packages.
func collectLatestInstalledDebianKernel(
	ctx context.Context,
	running string,
) string {
	if debianKernelFlavour(running) == "" {
		return ""
	}

	if _, err := exec.LookPath("/usr/bin/linux-version"); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "/usr/bin/dpkg-query",
		"-W",
		`-f=${db:Status-Status}\t${Package}\n`,
		"linux-image-*",
	)

	cmd.Env = append(os.Environ(), "LC_ALL=C", "LANG=C")

	stdout := &aptInventoryBoundedWriter{limit: 64 << 10}
	stderr := &aptInventoryBoundedWriter{limit: 16 << 10}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil || stderr.buffer.Len() != 0 {
		return ""
	}

	return latestInstalledDebianKernel(
		running,
		stdout.buffer.String(),
		func(release string) bool {
			info, err := os.Stat("/boot/vmlinuz-" + release)
			return err == nil && info.Mode().IsRegular()
		},
		func(a, b string) (bool, error) { return newerDebianKernel(ctx, a, b) },
	)
}
