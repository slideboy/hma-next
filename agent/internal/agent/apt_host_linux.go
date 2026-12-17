//go:build linux

package agent

import "hma-next-agent/internal/hostpolicy"

// Keep the P7-A entry points and tests; helpers share the same OS identity.
func readAPTOSRelease(readFile func(string) ([]byte, error)) ([]byte, error) {
	return hostpolicy.ReadAPTOSRelease(readFile)
}
func aptOSField(content []byte, name string) string {
	return hostpolicy.APTOSField(content, name)
}
func isDebianAPTOS(content []byte) bool {
	return hostpolicy.IsDebianAPTOS(content)
}
func isDebianMaintenanceOS(content []byte) bool {
	return hostpolicy.IsDebianMaintenanceOS(content)
}
