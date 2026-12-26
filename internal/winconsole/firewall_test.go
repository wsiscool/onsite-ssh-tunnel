package winconsole

import (
	"strings"
	"testing"
)

func TestEvaluateFirewallAuditDetectsBroadProgramRuleAndMissingExpected(t *testing.T) {
	exe := `D:\tools\relay-server.exe`
	rules := []FirewallRuleInfo{
		{
			Name:          "{GUID-1111}",
			DisplayName:   "relay-server.exe",
			Program:       `d:\tools\relay-server.exe`,
			LocalPort:     "Any",
			RemoteAddress: "Any",
		},
		{
			Name:          "{GUID-2222}",
			DisplayName:   "SSH-Tunnel-Control-7443",
			Program:       "Any",
			LocalPort:     "7443",
			RemoteAddress: "Any",
		},
	}
	expected := []string{"SSH-Tunnel-Control-7443", "SSH-Tunnel-Entry-2200"}

	res := EvaluateFirewallAudit(exe, rules, expected)
	if len(res.BroadProgramRules) != 1 || res.BroadProgramRules[0].Name != "{GUID-1111}" {
		t.Fatalf("expected 1 broad program rule, got %+v", res.BroadProgramRules)
	}
	if len(res.MissingExpectedRules) != 1 || res.MissingExpectedRules[0] != "SSH-Tunnel-Entry-2200" {
		t.Fatalf("expected missing SSH-Tunnel-Entry-2200, got %+v", res.MissingExpectedRules)
	}

	warn := FormatFirewallAuditWarning(res)
	if !strings.Contains(warn, "Disable-NetFirewallRule -Name '{GUID-1111}'") {
		t.Fatalf("warning missing Disable-NetFirewallRule command:\n%s", warn)
	}
	if !strings.Contains(warn, "SSH-Tunnel-Entry-2200") {
		t.Fatalf("warning missing expected rule name:\n%s", warn)
	}
	// Check that Block rules (e.g. from clicking "Cancel" in Windows Firewall popup) are detected and warned.
	blockRules := []FirewallRuleInfo{
		{
			Name:        "TCP Query User{AAA}d:\\tools\\relay-server.exe",
			DisplayName: "relay-server.exe",
			Action:      "Block",
			Program:     `D:\tools\relay-server.exe`,
		},
		{
			Name:        "UDP Query User{BBB}d:\\tools\\relay-server.exe",
			DisplayName: "relay-server.exe",
			Action:      "Block",
			Program:     `D:\tools\relay-server.exe`,
		},
		{
			Name:        "rule-ctrl",
			DisplayName: "SSH-Tunnel-Control-7443",
			Action:      "Allow",
			LocalPort:   "7443",
		},
		{
			Name:          "rule-entry",
			DisplayName:   "SSH-Tunnel-Entry-2200",
			Action:        "Allow",
			LocalPort:     "2200",
			RemoteAddress: "192.168.32.144",
		},
	}
	blockRes := EvaluateFirewallAudit(exe, blockRules, expected)
	if len(blockRes.BlockProgramRules) != 2 {
		t.Fatalf("expected 2 block program rules, got %+v", blockRes.BlockProgramRules)
	}
	if len(blockRes.MissingExpectedRules) != 0 {
		t.Fatalf("expected no missing rules, got %+v", blockRes.MissingExpectedRules)
	}
	blockWarn := FormatFirewallAuditWarning(blockRes)
	if !strings.Contains(blockWarn, "这会挡住隧道") {
		t.Fatalf("expected block warning message, got:\n%s", blockWarn)
	}
	if !strings.Contains(blockWarn, "Disable-NetFirewallRule -Name 'TCP Query User{AAA}d:\\tools\\relay-server.exe','UDP Query User{BBB}d:\\tools\\relay-server.exe'") {
		t.Fatalf("expected Disable-NetFirewallRule command for both block rules, got:\n%s", blockWarn)
	}
}

func TestEvaluateFirewallAuditCleanWhenOnlyScopedRulesExist(t *testing.T) {
	exe := `D:\tools\relay-server.exe`
	rules := []FirewallRuleInfo{
		{
			Name:          "rule-ctrl",
			DisplayName:   "SSH-Tunnel-Control-7443",
			Program:       "Any",
			LocalPort:     "7443",
			RemoteAddress: "Any",
		},
		{
			Name:          "rule-entry",
			DisplayName:   "SSH-Tunnel-Entry-2200",
			Program:       exe,
			LocalPort:     "2200",
			RemoteAddress: "192.168.32.144",
		},
	}
	expected := []string{"SSH-Tunnel-Control-7443", "SSH-Tunnel-Entry-2200"}

	res := EvaluateFirewallAudit(exe, rules, expected)
	if res.HasWarnings() {
		t.Fatalf("expected clean audit, got %+v", res)
	}
	if FormatFirewallAuditWarning(res) != "" {
		t.Fatalf("expected empty warning for clean audit")
	}
}

func TestParseFirewallRulesJSONFormats(t *testing.T) {
	// Empty & null
	if list, err := parseFirewallRulesJSON([]byte("")); err != nil || len(list) != 0 {
		t.Fatalf("empty json: %v, %v", list, err)
	}
	if list, err := parseFirewallRulesJSON([]byte("null")); err != nil || len(list) != 0 {
		t.Fatalf("null json: %v, %v", list, err)
	}
	// Single object (PowerShell 5.1 ConvertTo-Json quirk)
	single := `{"Name":"n1","DisplayName":"d1","Program":"C:\\a.exe","LocalPort":"Any","RemoteAddress":"Any"}`
	list, err := parseFirewallRulesJSON([]byte(single))
	if err != nil || len(list) != 1 || list[0].Name != "n1" {
		t.Fatalf("single object parse failed: %v, %v", list, err)
	}
	// Array
	arr := `[{"Name":"n1","DisplayName":"d1"},{"Name":"n2","DisplayName":"d2"}]`
	list, err = parseFirewallRulesJSON([]byte(arr))
	if err != nil || len(list) != 2 {
		t.Fatalf("array parse failed: %v, %v", list, err)
	}
}

func TestAuditWindowsFirewallLiveQuery(t *testing.T) {
	res := AuditWindowsFirewall(`C:\nonexistent\relay-server-test-probe.exe`, []string{"SSH-Tunnel-NonExistent-Test-Rule"})
	if res.QueryError != "" {
		t.Fatalf("AuditWindowsFirewall query failed: %s", res.QueryError)
	}
	if len(res.MissingExpectedRules) != 1 || res.MissingExpectedRules[0] != "SSH-Tunnel-NonExistent-Test-Rule" {
		t.Fatalf("expected missing test rule, got %+v", res.MissingExpectedRules)
	}
}
