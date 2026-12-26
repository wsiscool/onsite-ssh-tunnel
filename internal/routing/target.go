package routing

import (
	"sync"

	"ssh-tunneling/internal/config"
	"ssh-tunneling/internal/winconsole"
)

// TargetController manages Server A's authoritative target_ip and clean cutover.
type TargetController struct {
	mu               sync.RWMutex
	targetIP         string
	allLocalIPs      []string
	ifaces           []winconsole.NetInterface
	controlBindIface winconsole.NetInterface
	resolveRoute     config.RouteResolver
}

// NewTargetController creates a TargetController initialized with a validated initial targetIP.
func NewTargetController(initialTargetIP string, allLocalIPs []string, ifaces []winconsole.NetInterface, controlBindIface winconsole.NetInterface, resolveRoute config.RouteResolver) *TargetController {
	return &TargetController{
		targetIP:         initialTargetIP,
		allLocalIPs:      allLocalIPs,
		ifaces:           ifaces,
		controlBindIface: controlBindIface,
		resolveRoute:     resolveRoute,
	}
}

// Current returns the currently active target_ip.
func (c *TargetController) Current() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.targetIP
}

// Switch validates newIP (including NIC separation from control_bind). On validation failure,
// the previous target_ip is preserved untouched. On success, pauseAndDrain is invoked while
// switching, then broadcast is invoked with the new target_ip.
func (c *TargetController) Switch(newIP string, pauseAndDrain func(), broadcast func(string)) error {
	return c.SwitchWithHook(newIP, func() error {
		if pauseAndDrain != nil {
			pauseAndDrain()
		}
		return nil
	}, broadcast)
}

// SwitchWithHook validates newIP, invokes beforeActivate (e.g. pause/drain + entry listener rebind),
// and only activates newIP if beforeActivate succeeds.
func (c *TargetController) SwitchWithHook(newIP string, beforeActivate func() error, broadcast func(string)) error {
	if err := config.ValidateTargetIP(newIP, c.allLocalIPs, c.ifaces, c.controlBindIface, c.resolveRoute); err != nil {
		return err
	}
	if beforeActivate != nil {
		if err := beforeActivate(); err != nil {
			return err
		}
	}
	c.mu.Lock()
	c.targetIP = newIP
	c.mu.Unlock()
	if broadcast != nil {
		broadcast(newIP)
	}
	return nil
}
