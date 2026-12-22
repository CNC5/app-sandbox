package seal

import (
	"fmt"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"app-sandbox/internal/docker"
	"app-sandbox/internal/msg"
)

// Bridge is the host bridge the sandbox attaches to, through docker network Net.
type Bridge struct {
	Net         string
	Name        string
	Subnet      string // APP_SANDBOX_BRIDGE_SUBNET; default: the bridge's own
	IPRange     string // APP_SANDBOX_BRIDGE_IP_RANGE
	GatewayMode string // APP_SANDBOX_BRIDGE_GATEWAY_MODE; "" leaves docker's default
}

// bridgeAddr is one global IPv4 address on the bridge and the network it is in. The network is
// computed here because docker wants a proper CIDR, not an interface address with host bits set.
type bridgeAddr struct {
	Net  string // a.b.c.0/24
	Addr string // a.b.c.d
}

func (a bridgeAddr) String() string { return a.Net + " " + a.Addr }

func bridgeIPv4(name string) []bridgeAddr {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return nil
	}
	addrs, err := ifc.Addrs()
	if err != nil {
		return nil
	}
	var out []bridgeAddr
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipn.IP.To4()
		if ip == nil || !ipn.IP.IsGlobalUnicast() {
			continue
		}
		prefix, bits := ipn.Mask.Size()
		if bits != 32 || prefix < 1 || prefix > 30 {
			continue
		}
		n, _ := ip4ToInt(ip.String())
		out = append(out, bridgeAddr{Net: ip4ToString(n&mask(prefix)) + "/" + strconv.Itoa(prefix), Addr: ip.String()})
	}
	return out
}

// ip4In reports whether address addr lies inside cidr.
func ip4In(addr, cidr string) bool {
	netw, bitsStr, _ := strings.Cut(cidr, "/")
	bits, err := strconv.Atoi(bitsStr)
	a, ok1 := ip4ToInt(addr)
	n, ok2 := ip4ToInt(netw)
	if err != nil || !ok1 || !ok2 {
		return false
	}
	return a&mask(bits) == n&mask(bits)
}

// pickSubnet decides the subnet and gateway of the docker network from the bridge's addresses.
// Both may come back empty: then docker picks.
func (b Bridge) pickSubnet(addrs []bridgeAddr) (want, gw string, err error) {
	if b.Subnet != "" {
		for _, a := range addrs {
			if ip4In(a.Addr, b.Subnet) {
				gw = a.Addr
			}
		}
		return b.Subnet, gw, nil
	}
	var pick *bridgeAddr
	switch {
	case len(addrs) == 1:
		pick = &addrs[0]
	case len(addrs) > 1:
		// Several addresses: only the IP range, if given, says which one is meant.
		if b.IPRange != "" {
			base, _, _ := strings.Cut(b.IPRange, "/")
			for i := range addrs {
				if ip4In(base, addrs[i].Net) {
					pick = &addrs[i]
				}
			}
		}
		if pick == nil {
			list := make([]string, len(addrs))
			for i, a := range addrs {
				list[i] = a.String()
			}
			return "", "", fmt.Errorf("bridge '%s' has several IPv4 addresses (%s); say which subnet to use with APP_SANDBOX_BRIDGE_SUBNET, or remove a stale address (ip addr del ... dev %s).", b.Name, strings.Join(list, " "), b.Name)
		}
	}
	if pick != nil {
		return pick.Net, pick.Addr, nil
	}
	return "", "", nil
}

// sysClassNet is where the bridge check looks; a string var so a test build can move it with
// -ldflags -X.
var sysClassNet = "/sys/class/net"

var ifName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,14}$`)

// Ensure attaches to an existing host bridge through a docker network that does not masquerade:
// the bridge owns routing to its egress interface. The network adopts the bridge's own IPv4 subnet
// and address (as gateway), so whatever polices the bridge by source address (e.g. kudzu's seal)
// sees addresses it expects. An existing network that differs is refused, not changed.
func (b Bridge) Ensure(d *docker.Docker) error {
	if !ifName.MatchString(b.Name) {
		return fmt.Errorf("not a usable bridge interface name: %s", b.Name)
	}
	if fi, err := os.Stat(sysClassNet + "/" + b.Name + "/bridge"); err != nil || !fi.IsDir() {
		return fmt.Errorf("no bridge interface '%s' on this host. Create it (with an egress interface), pick another with --bridge, or use --no-bridge / --net.", b.Name)
	}
	want, gw, err := b.pickSubnet(bridgeIPv4(b.Name))
	if err != nil {
		return err
	}
	if n, ok := d.NetworkInspect(b.Net); ok {
		if have := n.Options["com.docker.network.bridge.name"]; have != b.Name {
			return fmt.Errorf("docker network '%s' exists but is bound to '%s', not '%s'", b.Net, orDefault(have, "a default docker bridge"), b.Name)
		}
		if b.GatewayMode != "" {
			if have := n.Options["com.docker.network.bridge.gateway_mode_ipv4"]; have != b.GatewayMode {
				return fmt.Errorf("docker network '%s' has gateway_mode_ipv4='%s', not '%s'. Docker would drop replies routed in from the bridge's egress. Recreate it with: docker network rm %s", b.Net, orDefault(have, "unset"), b.GatewayMode, b.Net)
			}
		}
		if want != "" {
			var have []string
			for _, c := range n.IPAM.Config {
				have = append(have, c.Subnet)
			}
			if !slices.Contains(have, want) {
				return fmt.Errorf("docker network '%s' uses subnet %s, but bridge '%s' is %s. Containers would get addresses the bridge does not expect (and a source-pinning firewall would drop them). Fix it with: docker network rm %s", b.Net, orDefault(strings.Join(have, " "), "?"), b.Name, want, b.Net)
			}
		}
		return nil
	}
	args := []string{"network", "create", "-d", "bridge",
		"-o", "com.docker.network.bridge.name=" + b.Name,
		"-o", "com.docker.network.bridge.enable_ip_masquerade=false"}
	if b.GatewayMode != "" {
		args = append(args, "-o", "com.docker.network.bridge.gateway_mode_ipv4="+b.GatewayMode)
	}
	note := ""
	if want != "" {
		args = append(args, "--subnet", want)
		note = " (subnet " + want
		if gw != "" {
			note += ", gateway " + gw
		}
		note += ")"
	}
	if gw != "" {
		args = append(args, "--gateway", gw)
	}
	if b.IPRange != "" {
		args = append(args, "--ip-range", b.IPRange)
	}
	msg.Info("creating docker network %s on bridge %s%s", b.Net, b.Name, note)
	c := d.Command(append(args, b.Net)...)
	c.Stdout = nil
	if c.Run() != nil {
		// Docker allows one network per bridge interface; the usual culprit is the network an
		// earlier version (claude-sandbox-<bridge>) left on it.
		return fmt.Errorf("could not create docker network %s on %s. If another docker network already owns the bridge (see docker network ls --filter driver=bridge; claude-sandbox-%s is the old name of this one), remove it with docker network rm", b.Net, b.Name, b.Name)
	}
	return nil
}

// HostBridge is a bridge interface on this host and its global IPv4 networks and addresses.
type HostBridge struct {
	Name    string
	Subnets []string // a.b.c.0/24
	Addrs   []string // a.b.c.d, one per subnet
}

// dockerBridge matches the bridges docker makes for its own networks, which are not routed host
// bridges the sandbox could attach to.
var dockerBridge = regexp.MustCompile(`^(docker0|br-[0-9a-f]{12})$`)

// HostBridges lists the host's bridges, by the same test Ensure applies, leaving out docker's own.
func HostBridges() []HostBridge {
	ents, _ := os.ReadDir(sysClassNet)
	var out []HostBridge
	for _, e := range ents {
		n := e.Name()
		if dockerBridge.MatchString(n) || !ifName.MatchString(n) {
			continue
		}
		if fi, err := os.Stat(sysClassNet + "/" + n + "/bridge"); err != nil || !fi.IsDir() {
			continue
		}
		b := HostBridge{Name: n}
		for _, a := range bridgeIPv4(n) {
			b.Subnets = append(b.Subnets, a.Net)
			b.Addrs = append(b.Addrs, a.Addr)
		}
		out = append(out, b)
	}
	return out
}

// ValidBridgeName reports whether s can name a bridge interface.
func ValidBridgeName(s string) bool { return ifName.MatchString(s) }
