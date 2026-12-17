//go:build linux

package agent

// Compare native fields rather than PRETTY_NAME, which is for presentation.
func aptReleaseSignature(release []byte) string {
	id := aptOSField(release, "ID")
	if id == "" {
		return ""
	}
	return id + "\x00" + aptOSField(release, "VERSION_ID") + "\x00" + aptOSField(release, "VERSION_CODENAME")
}

func (c *Client) aptReleaseUnchanged(read func(string) ([]byte, error)) bool {
	// Clients without a configured APT host have no privileged workers.
	if c.aptHostSignature == "" {
		return true
	}
	release, err := readAPTOSRelease(read)
	return err == nil && aptReleaseSignature(release) == c.aptHostSignature
}
