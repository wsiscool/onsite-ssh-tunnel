//go:build !windows

package winconsole

// AuditWindowsFirewall is a no-op on non-Windows platforms.
func AuditWindowsFirewall(exePath string, expectedDisplayNames []string) FirewallAuditResult {
	return FirewallAuditResult{}
}
