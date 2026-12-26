package winconsole

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// FirewallRuleInfo describes a Windows Firewall inbound rule relevant to audit.
type FirewallRuleInfo struct {
	Name          string `json:"Name"`
	DisplayName   string `json:"DisplayName"`
	Action        string `json:"Action"`
	Program       string `json:"Program"`
	LocalPort     string `json:"LocalPort"`
	RemoteAddress string `json:"RemoteAddress"`
}

// FirewallAuditResult summarizes firewall posture on Server A.
type FirewallAuditResult struct {
	BlockProgramRules    []FirewallRuleInfo
	BroadProgramRules    []FirewallRuleInfo
	MissingExpectedRules []string
	QueryError           string
}

// HasWarnings returns true if any blocking rule, broad allow rule, missing expected rule, or query error was found.
func (r FirewallAuditResult) HasWarnings() bool {
	return len(r.BlockProgramRules) > 0 || len(r.BroadProgramRules) > 0 || len(r.MissingExpectedRules) > 0 || r.QueryError != ""
}

// EvaluateFirewallAudit inspects enabled inbound rules to detect:
//  1. Program-level Block rules matching exePath (created when clicking "Cancel" in the Windows Firewall popup),
//     which take precedence over Allow rules and block the tunnel even if SSH-Tunnel-* rules exist.
//  2. Overly broad program-level Allow rules matching exePath (created when clicking "Allow access"),
//     which allow Any port or Any remote address and bypass RemoteAddress restrictions.
//  3. Missing expected SSH-Tunnel-* Allow DisplayNames.
func EvaluateFirewallAudit(exePath string, inboundRules []FirewallRuleInfo, expectedDisplayNames []string) FirewallAuditResult {
	var res FirewallAuditResult
	normExe := normalizeWinPath(exePath)

	presentAllowDisplay := make(map[string]bool, len(inboundRules))
	for _, r := range inboundRules {
		action := strings.ToLower(strings.TrimSpace(r.Action))
		isBlock := action == "block"
		isAllow := action == "" || action == "allow"

		if isAllow {
			if dn := strings.TrimSpace(r.DisplayName); dn != "" {
				presentAllowDisplay[strings.ToLower(dn)] = true
			}
		}

		if normExe != "" && normalizeWinPath(r.Program) == normExe {
			if isBlock {
				res.BlockProgramRules = append(res.BlockProgramRules, r)
			} else if isAllow && (isAnyValue(r.LocalPort) || isAnyValue(r.RemoteAddress)) {
				res.BroadProgramRules = append(res.BroadProgramRules, r)
			}
		}
	}

	for _, exp := range expectedDisplayNames {
		trimmed := strings.TrimSpace(exp)
		if trimmed == "" {
			continue
		}
		if !presentAllowDisplay[strings.ToLower(trimmed)] {
			res.MissingExpectedRules = append(res.MissingExpectedRules, trimmed)
		}
	}
	return res
}

// parseFirewallRulesJSON handles PowerShell ConvertTo-Json output: empty, "null", single object, or array.
func parseFirewallRulesJSON(raw []byte) ([]FirewallRuleInfo, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []FirewallRuleInfo
		if err := json.Unmarshal([]byte(trimmed), &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var single FirewallRuleInfo
	if err := json.Unmarshal([]byte(trimmed), &single); err != nil {
		return nil, err
	}
	return []FirewallRuleInfo{single}, nil
}

// FormatFirewallAuditWarning formats a bilingual console warning for audit findings.
func FormatFirewallAuditWarning(res FirewallAuditResult) string {
	if !res.HasWarnings() {
		return ""
	}
	var b strings.Builder

	if len(res.BlockProgramRules) > 0 {
		b.WriteString("\n!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!\n")
		b.WriteString("[阻断警告 / BLOCK WARNING] 检测到针对本程序的 Block 规则——这会挡住隧道！\n")
		b.WriteString("Detected Windows Firewall Block rule(s) for this executable — THIS WILL BLOCK THE TUNNEL!\n")
		b.WriteString("Windows 防火墙弹窗点「取消」会自动生成程序级 Block 规则；Block 优先于 Allow，会让 SSH-Tunnel-* 规则失效。\n")
		b.WriteString("Clicking 'Cancel' on the Windows Firewall popup creates Block rule(s) that override SSH-Tunnel-* Allow rules.\n")
		var quotedNames []string
		for _, r := range res.BlockProgramRules {
			b.WriteString(fmt.Sprintf("  - DisplayName=%q | Name=%q | Action=Block\n", r.DisplayName, r.Name))
			quotedNames = append(quotedNames, psSingleQuote(r.Name))
		}
		b.WriteString("请在管理员 PowerShell 中禁用以上阻断规则 / Disable in an Administrator PowerShell:\n")
		b.WriteString(fmt.Sprintf("  Disable-NetFirewallRule -Name %s\n", strings.Join(quotedNames, ",")))
		b.WriteString("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!\n")
	}

	if len(res.BroadProgramRules) > 0 {
		b.WriteString("\n!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!\n")
		b.WriteString("[安全警告 / SECURITY WARNING] 检测到针对本程序的宽放行防火墙规则！\n")
		b.WriteString("Detected broad Windows Firewall Allow rule(s) for this executable.\n")
		b.WriteString("Windows 防火墙弹窗点「允许访问」会放行全部端口/任意来源，导致 2200 端口的 RemoteAddress 限制失效！\n")
		b.WriteString("Clicking 'Allow access' in the Windows Firewall prompt opens all ports/sources and bypasses RemoteAddress restrictions!\n")
		var quotedNames []string
		for _, r := range res.BroadProgramRules {
			lp := r.LocalPort
			if lp == "" {
				lp = "Any"
			}
			ra := r.RemoteAddress
			if ra == "" {
				ra = "Any"
			}
			b.WriteString(fmt.Sprintf("  - DisplayName=%q | Name=%q | LocalPort=%s | RemoteAddress=%s\n", r.DisplayName, r.Name, lp, ra))
			quotedNames = append(quotedNames, psSingleQuote(r.Name))
		}
		b.WriteString("请立即在管理员 PowerShell 中禁用以上规则 / Disable immediately in an Administrator PowerShell:\n")
		b.WriteString(fmt.Sprintf("  Disable-NetFirewallRule -Name %s\n", strings.Join(quotedNames, ",")))
		b.WriteString("!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!!\n")
	}

	if len(res.MissingExpectedRules) > 0 {
		b.WriteString("\n[! 防火墙提示 / FIREWALL WARNING !] 缺少以下预期入站规则 / Missing expected inbound rule(s):\n")
		b.WriteString("  " + strings.Join(res.MissingExpectedRules, ", ") + "\n")
		b.WriteString("请复制下方 New-NetFirewallRule 命令在管理员 PowerShell 中执行。\n")
		b.WriteString("Run the New-NetFirewallRule commands below in an Administrator PowerShell.\n")
	}

	if res.QueryError != "" {
		b.WriteString(fmt.Sprintf("\n[防火墙检测跳过 / Firewall audit skipped]: %s\n", res.QueryError))
	}
	return b.String()
}

func normalizeWinPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = strings.ReplaceAll(p, "/", "\\")
	return strings.ToLower(filepath.Clean(p))
}

func isAnyValue(v string) bool {
	s := strings.ToLower(strings.TrimSpace(v))
	return s == "" || s == "any" || s == "*" || s == "0-65535" || s == "0.0.0.0/0"
}

func psSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
