package launcher

import (
	"fmt"

	"claude-sandbox/internal/profile"
)

// CoreOptions is the --help block for the options every app has.
func (c *Core) CoreOptions() string {
	return fmt.Sprintf(`      --profile NAME      Use profile NAME (default: %s; on a terminal,
                          without it or $CLAUDE_SANDBOX_PROFILE, you are
                          asked, and can create one, its exits checked
                          on request), kept in
                          $STATE_ROOT/profiles/%s/NAME and mounted
                          read-write. It holds %s.
                          Also accepted before the app's name. The name is
                          shared by every app: its bridge and allowed exits
                          come from %s
                          (keys bridge, bridge-subnet, bridge-ip-range,
                          bridge-gateway-mode, allow = ip=city), below flags
                          and the environment.
      --rebind            A profile is bound to the exit city of its first run
                          and refused from any other. Re-bind it to this one.
      --list-profiles     List this app's profiles and their cities, and exit.
  -e, --env VAR[=VALUE]   Pass an environment variable through. Repeatable.
      --net MODE         Docker network mode (e.g. none). Replaces the bridge.
      --bridge NAME       Host bridge interface to attach to (default: %s).
                          The bridge is expected to route to an egress
                          interface itself; the sandbox is attached to it with
                          a docker network and masquerading left to the bridge.
      --no-bridge         Use docker's own default bridge network instead.
      --no-ip-check       Skip the exit-IP check. By default the sandbox asks
                          ip-api.com, from inside the sandbox network, what its
                          exit IP is and refuses to start unless it is in the
                          allowlist of ip=city entries
                          ($CLAUDE_SANDBOX_ALLOWED_IPS, comma separated, or
                          the file below; IPs and IPv4 CIDRs) and that the
                          geolocated city matches. TZ is set from that city.
      --image TAG         Image to use (default: %s).
      --build             (Re)build the image before running. Use this to
                          update the app — the image is the update unit.
      --no-run            With --build: build only, do not run.
      --docker-arg ARG    Extra raw argument for 'docker run'. Repeatable.
  -h, --help              This help.
`, c.ProfileName, c.App, c.Profiles.Describe(), profile.ConfigPath(ConfigDir(), "NAME"), c.Bridge, c.Image)
}

// CoreEnv is the --help block for the environment every app reads.
func (c *Core) CoreEnv() string {
	return fmt.Sprintf(`  CLAUDE_SANDBOX_PROFILE (default: default)
  CLAUDE_SANDBOX_NET,
  CLAUDE_SANDBOX_BRIDGE (default: %s)
  CLAUDE_SANDBOX_BRIDGE_SUBNET (optional; default: the bridge's own IPv4 subnet)
  CLAUDE_SANDBOX_BRIDGE_GATEWAY_MODE (default routed; empty = docker's default, which drops routed-in replies)
  CLAUDE_SANDBOX_BRIDGE_IP_RANGE (optional; sub-range docker assigns from, to stay clear of a DHCP pool)
  CLAUDE_SANDBOX_ALLOWED_IPS (comma separated ip=city; overrides the file)
  CLAUDE_SANDBOX_ALLOWED_IPS_FILE (default: %s)
`, c.Bridge, c.AllowedIPsFile)
}
