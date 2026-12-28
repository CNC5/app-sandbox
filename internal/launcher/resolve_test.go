package launcher

import (
	"github.com/spf13/pflag"
	"os"
	"testing"

	"app-sandbox/internal/profile"
	"app-sandbox/internal/seal"
)

func ptr(s string) *string { return &s }

// unsetenv unsets k for the rest of the test; t.Setenv restores it afterwards.
func unsetenv(t *testing.T, k string) {
	t.Setenv(k, "")
	os.Unsetenv(k)
}

func TestResolveNetwork(t *testing.T) {
	cfg := profile.Config{Bridge: ptr("br-prof"), BridgeGatewayMode: ptr(""), BridgeSubnet: ptr("10.1.0.0/24")}
	clear := func(t *testing.T) {
		for _, k := range []string{"APP_SANDBOX_BRIDGE", "APP_SANDBOX_BRIDGE_SUBNET", "APP_SANDBOX_BRIDGE_IP_RANGE",
			"APP_SANDBOX_BRIDGE_GATEWAY_MODE", "APP_SANDBOX_ALLOWED_IPS", "APP_SANDBOX_ALLOWED_IPS_FILE", "APP_SANDBOX_PROFILE"} {
			unsetenv(t, k)
		}
	}

	t.Run("profile over default", func(t *testing.T) {
		clear(t)
		c := NewCore("app", "")
		c.resolveNetwork(cfg)
		if c.Bridge != "br-prof" || c.BridgeGatewayMode != "" || c.BridgeSubnet != "10.1.0.0/24" || c.BridgeIPRange != "" {
			t.Errorf("%q %q %q %q", c.Bridge, c.BridgeGatewayMode, c.BridgeSubnet, c.BridgeIPRange)
		}
	})
	t.Run("default without profile", func(t *testing.T) {
		clear(t)
		c := NewCore("app", "")
		c.resolveNetwork(profile.Config{})
		if c.Bridge != "br-sandbox" || c.BridgeGatewayMode != "routed" {
			t.Errorf("%q %q", c.Bridge, c.BridgeGatewayMode)
		}
	})
	t.Run("env over profile", func(t *testing.T) {
		clear(t)
		t.Setenv("APP_SANDBOX_BRIDGE", "br-env")
		t.Setenv("APP_SANDBOX_BRIDGE_GATEWAY_MODE", "nat")
		c := NewCore("app", "")
		c.resolveNetwork(cfg)
		if c.Bridge != "br-env" || c.BridgeGatewayMode != "nat" || c.BridgeSubnet != "10.1.0.0/24" {
			t.Errorf("%q %q %q", c.Bridge, c.BridgeGatewayMode, c.BridgeSubnet)
		}
	})
	t.Run("flag over env", func(t *testing.T) {
		clear(t)
		t.Setenv("APP_SANDBOX_BRIDGE", "br-env")
		c := NewCore("app", "")
		c.parseShared(t, "--bridge=br-flag")
		c.resolveNetwork(cfg)
		if c.Bridge != "br-flag" {
			t.Errorf("%q", c.Bridge)
		}
	})
}

func TestAllowedSource(t *testing.T) {
	prof := profile.Config{Allowed: []seal.Allowed{{Match: "1.2.3.4", City: "Paris"}}}
	for _, k := range []string{"APP_SANDBOX_ALLOWED_IPS", "APP_SANDBOX_ALLOWED_IPS_FILE"} {
		unsetenv(t, k)
	}
	c := NewCore("app", "")
	c.resolveNetwork(prof)
	if a, err := c.allowed(); err != nil || len(a) != 1 || a[0].City != "Paris" {
		t.Errorf("profile: %v %v", a, err)
	}
	t.Setenv("APP_SANDBOX_ALLOWED_IPS", "5.6.7.8=Rome")
	c = NewCore("app", "")
	c.resolveNetwork(prof)
	if a, err := c.allowed(); err != nil || len(a) != 1 || a[0].City != "Rome" {
		t.Errorf("env: %v %v", a, err)
	}
}

func TestProfileGiven(t *testing.T) {
	unsetenv(t, "APP_SANDBOX_PROFILE")
	if c := NewCore("app", ""); c.profileGiven {
		t.Error("given without anything")
	}
	c := NewCore("app", "")
	if c.parseShared(t, "--profile=home"); !c.profileGiven || c.ProfileName != "home" {
		t.Error("--profile")
	}
	t.Setenv("APP_SANDBOX_PROFILE", "env")
	if c := NewCore("app", ""); !c.profileGiven {
		t.Error("environment")
	}
}

// noApp is an app with no flags of its own, which forwards every other argument.
type noApp struct{ App }

func (noApp) DefaultImage() string { return "none" }
func (noApp) Flags(*pflag.FlagSet) {}
func (noApp) Arg(c *Core, a []string) (int, error) {
	c.AppArgs = append(c.AppArgs, a[0])
	return 1, nil
}

// parseShared parses args as the shared flags of an app that has none of its own.
func (c *Core) parseShared(t *testing.T, args ...string) {
	t.Helper()
	o := &Options{}
	if err := c.Parse(noApp{}, o, NewFlagSet(noApp{}, o), args); err != nil {
		t.Fatal(err)
	}
}
