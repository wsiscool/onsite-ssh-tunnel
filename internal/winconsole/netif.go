package winconsole

import (
	"fmt"
	"net"
	"sort"
)

// NetInterface describes a local non-loopback IPv4 network interface.
type NetInterface struct {
	Index  int
	Name   string
	IP     string
	Subnet string
}

// ListIPv4Interfaces returns all active, non-loopback IPv4 interfaces sorted by name and IP.
func ListIPv4Interfaces() ([]NetInterface, error) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list network interfaces: %w", err)
	}
	var result []NetInterface
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			result = append(result, NetInterface{
				Index:  iface.Index,
				Name:   iface.Name,
				IP:     v4.String(),
				Subnet: ipNet.String(),
			})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Name != result[j].Name {
			return result[i].Name < result[j].Name
		}
		return result[i].IP < result[j].IP
	})
	return result, nil
}

// AllLocalIPv4s returns all IPv4 addresses assigned to any local interface (including link-local).
func AllLocalIPv4s() ([]string, error) {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil, fmt.Errorf("list interface addrs: %w", err)
	}
	seen := make(map[string]struct{})
	var ips []string
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		v4 := ipNet.IP.To4()
		if v4 == nil {
			continue
		}
		s := v4.String()
		if _, dup := seen[s]; !dup {
			seen[s] = struct{}{}
			ips = append(ips, s)
		}
	}
	sort.Strings(ips)
	return ips, nil
}

// RouteSourceIPv4 asks the OS routing table which local IPv4 source address
// would be used to reach targetIP (no packets are transmitted).
func RouteSourceIPv4(targetIP string) (string, error) {
	parsed := net.ParseIP(targetIP)
	if parsed == nil || parsed.To4() == nil {
		return "", fmt.Errorf("invalid IPv4 address: %q", targetIP)
	}
	conn, err := net.DialUDP("udp4", nil, &net.UDPAddr{IP: parsed.To4(), Port: 9})
	if err != nil {
		return "", fmt.Errorf("resolve route to %s: %w", targetIP, err)
	}
	defer conn.Close()
	localAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || localAddr.IP == nil || localAddr.IP.To4() == nil {
		return "", fmt.Errorf("failed to resolve local route IP for %s", targetIP)
	}
	return localAddr.IP.To4().String(), nil
}

// InterfaceForIP finds the NetInterface owning the given IPv4 address.
func InterfaceForIP(ifaces []NetInterface, ip string) (NetInterface, bool) {
	for _, iface := range ifaces {
		if iface.IP == ip {
			return iface, true
		}
	}
	return NetInterface{}, false
}
