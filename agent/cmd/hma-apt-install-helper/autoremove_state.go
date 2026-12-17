//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

const autoremoveSystemState = "/var/lib/apt/extended_states"
const autoremoveStateLimit = 64 << 20

// Fail closed for nonstandard APT state locations instead of copying a file
// other than the one the real plan was derived from. No shell evaluation.
func checkAutoremoveStateConfig(env []string) error {
	cmd := exec.Command("/usr/bin/apt-config", "shell", "HMA_STATE", "Dir::State::extended_states/f")
	cmd.Env = env
	cmd.Dir = "/"
	raw, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(raw)) != "HMA_STATE='"+autoremoveSystemState+"'" {
		return errors.New("APT automatic state location unsupported")
	}
	return nil
}

func readAutoremoveState(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, errors.New("APT automatic state unreadable")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > autoremoveStateLimit {
		return nil, errors.New("APT automatic state not a bounded regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, autoremoveStateLimit+1))
	if err != nil || len(raw) > autoremoveStateLimit {
		return nil, errors.New("APT automatic state read failed")
	}
	return raw, nil
}

// APT writes post-transaction marks before invoking dpkg. Never write those
// changes back to the system file (on either success or failure). The only
// approved actions are removals: stale marks for absent packages are ignored
// by APT. Do not overwrite concurrent apt-mark changes, even on failure.
func snapshotAutoremoveState(dir, original string) (string, error) {
	raw, err := readAutoremoveState(original)
	if err != nil {
		return "", err
	}
	before := filepath.Join(dir, "extended_states.before")
	private := filepath.Join(dir, "extended_states.private")
	for _, path := range []string{before, private} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			return "", errors.New("APT private automatic state write failed")
		}
	}
	if err := checkAutoremoveState(dir, original); err != nil {
		return "", err
	}
	return private, nil
}

// Detect stale copies before allowing mutation. This is a check, not a lock
// against apt-mark; the original is never overwritten by the helper.
func checkAutoremoveState(dir, original string) error {
	before, err := readAutoremoveState(filepath.Join(dir, "extended_states.before"))
	if err != nil {
		return err
	}
	current, err := readAutoremoveState(original)
	if err != nil {
		return err
	}
	if !bytes.Equal(before, current) {
		return errors.New("APT automatic state changed")
	}
	return nil
}

// Retain a bounded tail of stderr in memory. Journal only fixed diagnostic
// categories, never raw APT stderr (which may contain private configuration).
const autoremoveDiagnosticLimit = 64 << 10

type autoremoveDiagnostic struct{ tail []byte }

func (d *autoremoveDiagnostic) Write(p []byte) (int, error) {
	n := len(p)
	if n >= autoremoveDiagnosticLimit {
		d.tail = append(d.tail[:0], p[n-autoremoveDiagnosticLimit:]...)
		return n, nil
	}
	if overflow := len(d.tail) + n - autoremoveDiagnosticLimit; overflow > 0 {
		copy(d.tail, d.tail[overflow:])
		d.tail = d.tail[:len(d.tail)-overflow]
	}
	d.tail = append(d.tail, p...)
	return n, nil
}
func (d *autoremoveDiagnostic) concurrentChange() bool {
	return bytes.Contains(d.tail, []byte("HMA A04: guard concurrent state change after start"))
}

func (d *autoremoveDiagnostic) summary() string {
	var found []string
	for _, entry := range [][2]string{
		{"HMA A04: live audit refused", "live audit refused"},
		{"HMA A04: live kernel owner refused", "live kernel owner refused"},
		{"HMA A04: live automatic state changed", "live automatic state changed"},
		{"HMA A04: live plan refused", "live plan refused"},
		{"HMA A04: live marker write failed", "live marker write failed"},
		{"HMA A04: live initial selections refused", "live initial selections refused"},
		{"HMA A04: installed dpkg guard dispatch failed", "installed dpkg guard dispatch failed"},
		{"HMA A04: guard refused: mixed selection actions", "guard mixed selection actions"},
		{"HMA A04: guard refused: selection restoration not approved", "guard selection restoration not approved"},
		{"HMA A04: guard refused: selection restoration state invalid", "guard selection restoration state invalid"},
		{"HMA A04: guard refused: selection ledger write failed", "guard selection ledger write failed"},
		{"HMA A04: guard refused: restoration marker write failed", "guard restoration marker write failed"},
		{"HMA A04: guard refused: mutation after restoration", "guard mutation after restoration"},
		{"HMA A04: restoring approved installed selections", "restoring approved installed selections"},
		{"HMA A04: guard refused: automatic state changed", "guard automatic state changed"},
		{"HMA A04: guard refused: transaction marker write failed", "guard transaction marker write failed"},
		{"HMA A04: guard refused: invalid admin directory", "guard invalid admin directory"},
		{"HMA A04: guard refused: invalid status fd", "guard invalid status fd"},
		{"HMA A04: guard refused: invalid probe arguments", "guard invalid probe arguments"},
		{"HMA A04: guard refused: missing action", "guard missing action"},
		{"HMA A04: guard refused: approval missing or invalid", "guard approval missing or invalid"},
		{"HMA A04: guard refused: missing removal targets", "guard missing removal targets"},
		{"HMA A04: guard refused: removal target not approved", "guard removal target not approved"},
		{"HMA A04: guard refused: removal marker write failed", "guard removal marker write failed"},
		{"HMA A04: guard refused: configuration not approved", "guard configuration not approved"},
		{"HMA A04: guard refused: invalid selection arguments", "guard invalid selection arguments"},
		{"HMA A04: guard refused: selection input failed", "guard selection input failed"},
		{"HMA A04: guard refused: selection input empty", "guard selection input empty"},
		{"HMA A04: guard refused: selection action not approved", "guard selection action not approved"},
		{"HMA A04: guard refused: selection target not approved", "guard selection target not approved"},
		{"HMA A04: guard refused: action or option not approved", "guard action or option not approved"},
		{"HMA A04: guard concurrent state change after start", "concurrent automatic state change after transaction start"},
		{"Sub-process dpkg --set-selections", "dpkg selection failed"},
		{"Failure running script", "APT hook failed"},
		{"Could not get lock", "APT lock unavailable"},
		{"Sub-process /usr/bin/dpkg", "dpkg failed"},
		{"/hma-apt-install-helper returned an error", "dpkg execution failed"},
		{"returned an error code", "APT subprocess failed"},
		{"dpkg was interrupted", "dpkg interrupted"},
	} {
		if bytes.Contains(d.tail, []byte(entry[0])) {
			found = append(found, entry[1])
		}
	}
	if len(found) == 0 {
		return "unclassified APT failure"
	}
	return strings.Join(found, "; ")
}
