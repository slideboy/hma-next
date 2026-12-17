//go:build linux

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

const autoremoveHelperPath = "/usr/local/libexec/hma-next/hma-apt-install-helper"

var autoremoveDigestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
var autoremoveNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*$`)
var autoremoveArchPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
var autoremoveVersionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+:~_-]*$`)
var errAutoremovePlan = errors.New("APT cleanup plan not confirmed")

// Validate the complete APT protocol 3 action list before dpkg.
func checkAutoremovePlan(input io.Reader, expected, native string) error {
	_, err := validatedAutoremovePlan(input, expected, native, "")
	return err
}

func validatedAutoremovePlan(input io.Reader, expected, native, protected string) ([]string, error) {
	if !autoremoveDigestPattern.MatchString(expected) ||
		!autoremoveArchPattern.MatchString(native) {
		return nil, errAutoremovePlan
	}

	raw, err := io.ReadAll(io.LimitReader(input, (4<<20)+1))
	if err != nil || len(raw) > 4<<20 {
		return nil, errAutoremovePlan
	}

	scan := bufio.NewScanner(strings.NewReader(string(raw)))
	scan.Buffer(make([]byte, 4096), 1<<20)

	if !scan.Scan() || scan.Text() != "VERSION 3" {
		return nil, errAutoremovePlan
	}

	separator := false
	for scan.Scan() {
		if scan.Text() == "" {
			separator = true
			break
		}
	}
	if !separator || scan.Err() != nil {
		return nil, errAutoremovePlan
	}

	seen := map[string]bool{}
	var entries, approved []string

	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) != 9 || f[8] != "**REMOVE**" ||
			f[4] != ">" || f[5] != "-" || f[6] != "-" ||
			(f[7] != "none" && f[7] != "no") ||
			!autoremoveNamePattern.MatchString(f[0]) ||
			!autoremoveVersionPattern.MatchString(f[1]) ||
			!autoremoveArchPattern.MatchString(f[2]) {
			return nil, errAutoremovePlan
		}

		name := f[0]
		if f[2] != native && f[2] != "all" {
			name += ":" + f[2]
		}
		if (protected != "" && f[0] == protected) || seen[name] || len(entries) >= 5000 {
			return nil, errAutoremovePlan
		}
		seen[name] = true
		entries = append(entries, name+"\t"+f[1])
		approved = append(approved, f[0]+":"+f[2])
	}

	if scan.Err() != nil || len(entries) == 0 {
		return nil, errAutoremovePlan
	}

	sort.Strings(entries)
	sum := sha256.Sum256([]byte(strings.Join(entries, "\n") + "\n"))
	if hex.EncodeToString(sum[:]) != expected {
		return nil, errAutoremovePlan
	}
	return approved, nil
}

func autoremoveAPT(expected string) (result error) {
	defer func() {
		if result != nil {
			fmt.Fprintln(os.Stderr, "HMA A04: cleanup failed:", result)
		}
	}()
	if !autoremoveDigestPattern.MatchString(expected) {
		return errAutoremovePlan
	}

	env := []string{
		"PATH=/usr/bin:/bin",
		"LANG=C",
		"LC_ALL=C",
		"DEBIAN_FRONTEND=noninteractive",
	}

	arch := exec.Command("/usr/bin/dpkg", "--print-architecture")
	arch.Env = env
	raw, err := arch.Output()
	if err != nil {
		return err
	}

	native := strings.TrimSpace(string(raw))
	if !autoremoveArchPattern.MatchString(native) {
		return errAutoremovePlan
	}

	dir, err := os.MkdirTemp("/run", "hma-next-autoremove-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	marker := dir + "/checked"
	if err := checkAutoremoveStateConfig(env); err != nil {
		return err
	}
	privateState, err := snapshotAutoremoveState(dir, autoremoveSystemState)
	if err != nil {
		return err
	}
	// /run may be mounted noexec. Only transaction data lives there.
	// The installed root helper is the executable used by APT for dpkg.
	wrapper := autoremoveHelperPath
	if err := cleanDPKG(); err != nil {
		return err
	}
	hook := autoremoveHelperPath + " --check-autoremove-live " +
		expected + " " + native + " " + marker

	cmd := exec.Command("/usr/bin/apt-get", "-y",
		"-o", "APT::Get::Purge=false",
		"-o", "Dir::State::extended_states="+privateState,
		"-o", "Dir::Bin::dpkg="+wrapper,
		"-o", "DPkg::Use-Pty=0",
		"-o", "DPkg::Pre-Install-Pkgs::="+hook,
		"-o", "DPkg::Tools::options::"+autoremoveHelperPath+"::Version=3",
		"-o", "DPkg::Tools::options::"+autoremoveHelperPath+"::InfoFD=0",
		"autoremove")

	cmd.Env = append(env, autoremoveGuardDirEnv+"="+dir, autoremoveGuardDigestEnv+"="+expected)
	cmd.Dir = "/"
	cmd.Stdout = io.Discard
	var diagnostic autoremoveDiagnostic
	cmd.Stderr = &diagnostic

	if err := cmd.Run(); err != nil {
		return fmt.Errorf("APT execution: %s: %w", diagnostic.summary(), err)
	}

	if diagnostic.concurrentChange() {
		fmt.Fprintln(os.Stderr, "HMA A04: concurrent automatic state change after transaction start (not overwritten)")
	}
	checked, err := os.ReadFile(marker)
	if err != nil || string(checked) != expected {
		return fmt.Errorf("%w: live hook marker missing or invalid", errAutoremovePlan)
	}
	return cleanDPKG()
}

// The live hook runs before dpkg, while APT owns the frontend lock.
// Refuse incomplete transactions and a missing/ambiguous running kernel owner.
func cleanupCommand(path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", "LC_ALL=C"}
	return cmd.CombinedOutput()
}
func cleanDPKG() error {
	out, err := cleanupCommand("/usr/bin/dpkg", "--audit")
	if err != nil || len(strings.TrimSpace(string(out))) != 0 {
		return errors.New("dpkg state not clean")
	}
	return nil
}
func runningKernelOwner() (string, error) {
	out, err := cleanupCommand("/usr/bin/uname", "-r")
	release := strings.TrimSpace(string(out))
	if err != nil || !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_~-]*$`).MatchString(release) {
		return "", errAutoremovePlan
	}
	path := "/boot/vmlinuz-" + release
	out, err = cleanupCommand("/usr/bin/dpkg-query", "-S", path)
	owner, found, ok := strings.Cut(strings.TrimSpace(string(out)), ": ")
	name, _, _ := strings.Cut(owner, ":")
	if err != nil || !ok || found != path || !autoremoveNamePattern.MatchString(name) {
		return "", errAutoremovePlan
	}
	return name, nil
}
func checkAutoremoveLive(input io.Reader, expected, native, marker string) error {
	if err := cleanDPKG(); err != nil {
		return errors.New("live audit refused")
	}
	owner, err := runningKernelOwner()
	if err != nil {
		return errors.New("live kernel owner refused")
	}
	if err := checkAutoremoveState(filepath.Dir(marker), autoremoveSystemState); err != nil {
		return errors.New("live automatic state changed")
	}
	approved, err := validatedAutoremovePlan(input, expected, native, owner)
	if err != nil {
		return errors.New("live plan refused")
	}
	// APT may restore selections after a failed remove. Record only the
	// approved packages whose initial selection is install and which are installed.
	if err := snapshotAutoremoveSelections(filepath.Dir(marker), "/var/lib/dpkg", approved); err != nil {
		return errors.New("live initial selections refused")
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(marker), "approved"), []byte(strings.Join(approved, "\n")+"\n"), 0600); err != nil {
		return errors.New("live marker write failed")
	}
	if err := os.WriteFile(marker, []byte(expected), 0600); err != nil {
		return errors.New("live marker write failed")
	}
	return nil
}

// APT's complete protocol is checked by the live hook. The private dpkg
// wrapper independently denies every mutating invocation until that hook
// has succeeded. It also checks the actual removal/selection targets.
// The script is compiled into the installed helper; no executable is written
// to the transaction directory. exec preserves APT's inherited status fd.
func autoremoveDPKGGuardScript(dir, expected, dpkg, adminDir string, state ...string) (string, error) {
	if !autoremoveDigestPattern.MatchString(expected) {
		return "", errAutoremovePlan
	}
	original := ""
	if len(state) > 1 {
		return "", errAutoremovePlan
	}
	if len(state) == 1 {
		original = state[0]
		if !filepath.IsAbs(original) {
			return "", errAutoremovePlan
		}
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	script := fmt.Sprintf(`#!/bin/sh
set -eu
base=%s
expected=%s
dpkg=%s
admin=%s
original=%s
`, quote(dir), quote(expected), quote(dpkg), quote(adminDir), quote(original)) + `refuse() {
    printf 'HMA A04: guard refused: %s\n' "$1" >&2
    return 1
}
# Once the first dpkg mutation is attempted, do not introduce a new refusal
# solely because apt-mark changed: dpkg selections may already be committed.
# The plan marker, allowlist and target checks still apply to every invocation.
start_transaction() {
    if [ -f "$base/transaction-started" ]; then
        if [ -n "$original" ] && ! cmp -s -- "$original" "$base/extended_states.before"; then
            printf '%s\n' 'HMA A04: guard concurrent state change after start' >&2
        fi
        return 0
    fi
    if [ -n "$original" ] && ! cmp -s -- "$original" "$base/extended_states.before"; then
        refuse 'automatic state changed'; return 1
    fi
    : > "$base/transaction-started" || { refuse 'transaction marker write failed'; return 1; }
}
restore_selection_allowed() {
    pkg_to_restore=$1
    [ -f "$base/transaction-started" ] &&
    grep -Fxq -- "$pkg_to_restore" "$base/initial-install" &&
    grep -Fxq -- "$pkg_to_restore" "$base/selected" || { refuse 'selection restoration not approved'; return 1; }
    actual=$(/usr/bin/dpkg-query --admindir="$admin" -W -f='${db:Status-Want} ${db:Status-Status}\n' "$pkg_to_restore") || { refuse 'selection restoration state invalid'; return 1; }
    case "$actual" in 'deinstall installed'|'install installed') return 0 ;; *) refuse 'selection restoration state invalid'; return 1 ;; esac
}
guard() {
    # The internal dispatch variables must not reach dpkg or maintainer scripts.
    unset HMA_A04_GUARD_DIR HMA_A04_GUARD_DIGEST
    while [ "$#" -gt 0 ]; do
        case "$1" in
            --admindir) [ "$#" -ge 2 ] || { refuse 'invalid admin directory'; return 1; }
                [ "${2%%/}" = "$admin" ] || { refuse 'invalid admin directory'; return 1; }; shift 2 ;;
            --status-fd) [ "$#" -ge 2 ] || { refuse 'invalid status fd'; return 1; }
                case "$2" in ''|*[!0-9]*) refuse 'invalid status fd'; return 1;; esac; shift 2 ;;
            --no-triggers|--force-depends|--abort-after=1) shift ;;
            --print-architecture|--print-foreign-architectures|--assert-multi-arch|--assert-protected-field)
                [ "$#" -eq 1 ] || { refuse 'invalid probe arguments'; return 1; }; return 0 ;;
            *) break ;;
        esac
    done
    [ "$#" -gt 0 ] || { refuse 'missing action'; return 1; }
    [ -f "$base/checked" ] && [ "$(cat "$base/checked")" = "$expected" ] && [ -s "$base/approved" ] || { refuse 'approval missing or invalid'; return 1; }
    case "$1" in
        --remove) [ ! -f "$base/restoration-started" ] || { refuse 'mutation after restoration'; return 1; }
            shift; [ "$#" -gt 0 ] || { refuse 'missing removal targets'; return 1; }
            for pkg do grep -Fxq -- "$pkg" "$base/approved" || { refuse 'removal target not approved'; return 1; }; done
            start_transaction || return 1
            : > "$base/removal-started" || { refuse 'removal marker write failed'; return 1; } ;;
        --configure) [ ! -f "$base/restoration-started" ] || { refuse 'mutation after restoration'; return 1; }
            [ "$#" -eq 2 ] && [ "$2" = --pending ] && [ -f "$base/removal-started" ] || { refuse 'configuration not approved'; return 1; } ;;
        --set-selections) [ "$#" -eq 1 ] || { refuse 'invalid selection arguments'; return 1; }
            cat > "$base/selections" || { refuse 'selection input failed'; return 1; }
            [ -s "$base/selections" ] || { refuse 'selection input empty'; return 1; }
            selection_mode=
            while read -r pkg action extra || [ -n "${pkg:-}${action:-}${extra:-}" ]; do
                [ -z "$extra" ] || { refuse 'selection action not approved'; return 1; }
                case "$action" in deinstall|install) : ;; *) refuse 'selection action not approved'; return 1 ;; esac
                grep -Fxq -- "$pkg" "$base/approved" || { refuse 'selection target not approved'; return 1; }
                [ -z "$selection_mode" ] || [ "$selection_mode" = "$action" ] || { refuse 'mixed selection actions'; return 1; }
                selection_mode=$action
                if [ "$action" = install ]; then
                    # Restore only a previously attempted selection of an approved
                    # package that was originally installed and remains installed.
                    restore_selection_allowed "$pkg" || return 1
                fi
            done < "$base/selections"
            case "$selection_mode" in
                deinstall)
                    [ ! -f "$base/restoration-started" ] || { refuse 'mutation after restoration'; return 1; }
                    start_transaction || return 1
                    # Record the attempted targets before invoking dpkg: it may fail
                    # after a partial selection write. No restoration for other targets.
                    while read -r pkg action extra || [ -n "${pkg:-}${action:-}${extra:-}" ]; do
                        printf '%s\n' "$pkg" >> "$base/selected" || { refuse 'selection ledger write failed'; return 1; }
                    done < "$base/selections"
                    # No status fd is used by --set-selections. Keep its failure
                    # result, but undo an attempted partial selection write if
                    # every target is still installed and was initially install.
                    rc=0
                    "$dpkg" --admindir "$admin" --set-selections < "$base/selections" || rc=$?
                    if [ "$rc" -ne 0 ]; then
                        rollback_ok=1
                        : > "$base/restore-selections" || rollback_ok=0
                        while read -r pkg action extra || [ -n "${pkg:-}${action:-}${extra:-}" ]; do
                            if ! restore_selection_allowed "$pkg" || ! printf '%s install\n' "$pkg" >> "$base/restore-selections"; then rollback_ok=0; break; fi
                        done < "$base/selections"
                        if [ "$rollback_ok" -eq 1 ] && [ -s "$base/restore-selections" ] && : > "$base/restoration-started"; then
                            printf '%s\n' 'HMA A04: restoring approved installed selections' >&2
                            "$dpkg" --admindir "$admin" --set-selections < "$base/restore-selections" || printf '%s\n' 'HMA A04: selection restoration failed' >&2
                        else
                            printf '%s\n' 'HMA A04: selection restoration failed' >&2
                        fi
                    fi
                    exit "$rc" ;;
                install)
                    : > "$base/restoration-started" || { refuse 'restoration marker write failed'; return 1; }
                    printf '%s\n' 'HMA A04: restoring approved installed selections' >&2 ;;
                *) refuse 'selection input empty'; return 1 ;;
            esac
            exec "$dpkg" --admindir "$admin" --set-selections < "$base/selections" ;;
        *) refuse 'action or option not approved'; return 1 ;;
    esac
}
guard "$@" || exit 100
exec "$dpkg" "$@"
`
	return script, nil
}

const autoremoveGuardDirEnv = "HMA_A04_GUARD_DIR"
const autoremoveGuardDigestEnv = "HMA_A04_GUARD_DIGEST"

var autoremoveGuardDirPattern = regexp.MustCompile(`^/run/hma-next-autoremove-[0-9]+$`)

// Snapshot the actual initial dpkg selections under the existing APT locks.
// A nonstandard initial selection is refused instead of being overwritten.
func snapshotAutoremoveSelections(dir, admin string, approved []string) error {
	if len(approved) == 0 {
		return errAutoremovePlan
	}
	args := []string{"--admindir=" + admin, "-W", "-f=${db:Status-Want} ${db:Status-Status}\\n"}
	args = append(args, approved...)
	raw, err := cleanupCommand("/usr/bin/dpkg-query", args...)
	if err != nil || string(raw) != strings.Repeat("install installed\n", len(approved)) {
		return errAutoremovePlan
	}
	return os.WriteFile(filepath.Join(dir, "initial-install"), []byte(strings.Join(approved, "\n")+"\n"), 0600)
}

func execAutoremoveDPKGGuard(dir, expected, dpkg, admin, original string, args []string) error {
	script, err := autoremoveDPKGGuardScript(dir, expected, dpkg, admin, original)
	if err != nil {
		return err
	}
	// The script is trusted program text, never read from /run. The original
	// argv and inherited descriptors are passed unchanged to the fixed shell.
	return syscall.Exec("/bin/sh", append([]string{"sh", "-c", script, "hma-dpkg-guard"}, args...), os.Environ())
}

func runInstalledAutoremoveGuard(args []string) error {
	dir, expected := os.Getenv(autoremoveGuardDirEnv), os.Getenv(autoremoveGuardDigestEnv)
	if os.Geteuid() != 0 || !autoremoveGuardDirPattern.MatchString(dir) || !autoremoveDigestPattern.MatchString(expected) || len(args) == 0 {
		return errAutoremovePlan
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return errAutoremovePlan
	}
	owner, ok := st.Sys().(*syscall.Stat_t)
	if !ok || owner.Uid != 0 {
		return errAutoremovePlan
	}
	return execAutoremoveDPKGGuard(dir, expected, "/usr/bin/dpkg", "/var/lib/dpkg", autoremoveSystemState, args)
}
