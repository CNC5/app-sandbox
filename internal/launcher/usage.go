package launcher

import (
	"fmt"
	"path/filepath"

	"app-sandbox/internal/profile"
)

// CoreEnv is the --help block for the profile config and the environment every app reads.
func CoreEnv() string {
	return fmt.Sprintf(`A profile is bound to the exit city of its first run and refused from any other until --rebind.
Its name is shared by every app: its bridge and allowed exits come from
%s (keys bridge, bridge-subnet,
bridge-ip-range, bridge-gateway-mode, allow = ip=city), below flags and the environment.

The exit-IP check asks ip-api.com, from inside the sandbox network, for the exit IP, and refuses to
start unless it is on the allowlist of ip=city entries (IPs and IPv4 CIDRs) and geolocates to that
city. TZ is set from the city.

Environment:
  APP_SANDBOX_PROFILE (default: default)
  APP_SANDBOX_NET,
  APP_SANDBOX_BRIDGE (default: br-sandbox)
  APP_SANDBOX_BRIDGE_SUBNET (optional; default: the bridge's own IPv4 subnet)
  APP_SANDBOX_BRIDGE_GATEWAY_MODE (default routed; empty = docker's default, which drops routed-in replies)
  APP_SANDBOX_BRIDGE_IP_RANGE (optional; sub-range docker assigns from, to stay clear of a DHCP pool)
  APP_SANDBOX_ALLOWED_IPS (comma separated ip=city; overrides the file)
  APP_SANDBOX_ALLOWED_IPS_FILE (default: %s)
`, profile.ConfigPath(ConfigDir(), "NAME"), envOr("APP_SANDBOX_ALLOWED_IPS_FILE", filepath.Join(ConfigDir(), "allowed-ips")))
}
