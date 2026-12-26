//go:build windows

package winconsole

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

const firewallAuditScript = `$ErrorActionPreference = 'Stop'
$rules = @(Get-NetFirewallRule -Direction Inbound -Enabled True)
$progMap = @{}
foreach ($f in @(Get-NetFirewallApplicationFilter)) {
  if ($f.Program -and $f.Program -ne 'Any') {
    $progMap[$f.InstanceID] = [System.Environment]::ExpandEnvironmentVariables([string]$f.Program)
  }
}
$exe = [string]$env:SSH_TUNNEL_EXE
$exeLower = $exe.ToLowerInvariant()
$expected = @([string]$env:SSH_TUNNEL_EXPECTED -split '\|' | Where-Object { $_ })
$out = New-Object System.Collections.ArrayList
foreach ($r in $rules) {
  $action = [string]$r.Action
  if ($action -ne 'Allow' -and $action -ne 'Block') { continue }
  $prog = [string]$progMap[$r.InstanceID]
  $isProg = ($exeLower -ne '') -and ($prog -ne '') -and ($prog.ToLowerInvariant() -eq $exeLower)
  $isExp = ($action -eq 'Allow') -and ($expected -contains [string]$r.DisplayName)
  if ($isProg -or $isExp) {
    $lp = ''
    $ra = ''
    if ($action -eq 'Allow') {
      $lp = (Get-NetFirewallPortFilter -AssociatedNetFirewallRule $r | Select-Object -First 1 -ExpandProperty LocalPort)
      $ra = (Get-NetFirewallAddressFilter -AssociatedNetFirewallRule $r | Select-Object -First 1 -ExpandProperty RemoteAddress)
      if ($lp -is [System.Array]) { $lp = ($lp -join ',') }
      if ($ra -is [System.Array]) { $ra = ($ra -join ',') }
    }
    [void]$out.Add([PSCustomObject]@{
      Name = [string]$r.Name
      DisplayName = [string]$r.DisplayName
      Action = $action
      Program = $prog
      LocalPort = [string]$lp
      RemoteAddress = [string]$ra
    })
  }
}
@($out) | ConvertTo-Json -Compress
`

// AuditWindowsFirewall queries Windows Firewall (read-only) for program Block rules
// and broad Allow rules matching exePath, and checks whether expectedDisplayNames are enabled.
func AuditWindowsFirewall(exePath string, expectedDisplayNames []string) FirewallAuditResult {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", firewallAuditScript)
	cmd.Env = append(os.Environ(),
		"SSH_TUNNEL_EXE="+exePath,
		"SSH_TUNNEL_EXPECTED="+strings.Join(expectedDisplayNames, "|"),
	)
	out, err := cmd.Output()
	if err != nil {
		return FirewallAuditResult{QueryError: err.Error()}
	}
	rules, err := parseFirewallRulesJSON(out)
	if err != nil {
		return FirewallAuditResult{QueryError: err.Error()}
	}
	return EvaluateFirewallAudit(exePath, rules, expectedDisplayNames)
}
