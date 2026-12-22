package launcher

import (
	"os"
	"testing"

	"claude-sandbox/internal/profile"
	"claude-sandbox/internal/seal"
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
		for _, k := range []string{"CLAUDE_SANDBOX_BRIDGE", "CLAUDE_SANDBOX_BRIDGE_SUBNET", "CLAUDE_SANDBOX_BRIDGE_IP_RANGE",
			"CLAUDE_SANDBOX_BRIDGE_GATEWAY_MODE", "CLAUDE_SANDBOX_ALLOWED_IPS", "CLAUDE_SANDBOX_ALLOWED_IPS_FILE", "CLAUDE_SANDBOX_PROFILE"} {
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
		t.Setenv("CLAUDE_SANDBOX_BRIDGE", "br-env")
		t.Setenv("CLAUDE_SANDBOX_BRIDGE_GATEWAY_MODE", "nat")
		c := NewCore("app", "")
		c.resolveNetwork(cfg)
		if c.Bridge != "br-env" || c.BridgeGatewayMode != "nat" || c.BridgeSubnet != "10.1.0.0/24" {
			t.Errorf("%q %q %q", c.Bridge, c.BridgeGatewayMode, c.BridgeSubnet)
		}
	})
	t.Run("flag over env", func(t *testing.T) {
		clear(t)
		t.Setenv("CLAUDE_SANDBOX_BRIDGE", "br-env")
		c := NewCore("app", "")
		if _, _, err := c.parseValue([]string{"--bridge=br-flag"}); err != nil {
			t.Fatal(err)
		}
		c.resolveNetwork(cfg)
		if c.Bridge != "br-flag" {
			t.Errorf("%q", c.Bridge)
		}
	})
}

func TestAllowedSource(t *testing.T) {
	prof := profile.Config{Allowed: []seal.Allowed{{Match: "1.2.3.4", City: "Paris"}}}
	for _, k := range []string{"CLAUDE_SANDBOX_ALLOWED_IPS", "CLAUDE_SANDBOX_ALLOWED_IPS_FILE"} {
		unsetenv(t, k)
	}
	c := NewCore("app", "")
	c.resolveNetwork(prof)
	if a, err := c.allowed(); err != nil || len(a) != 1 || a[0].City != "Paris" {
		t.Errorf("profile: %v %v", a, err)
	}
	t.Setenv("CLAUDE_SANDBOX_ALLOWED_IPS", "5.6.7.8=Rome")
	c = NewCore("app", "")
	c.resolveNetwork(prof)
	if a, err := c.allowed(); err != nil || len(a) != 1 || a[0].City != "Rome" {
		t.Errorf("env: %v %v", a, err)
	}
}

func TestProfileTwice(t *testing.T) {
	unsetenv(t, "CLAUDE_SANDBOX_PROFILE")
	c := NewCore("app", "")
	c.SetProfile("work")
	if _, _, err := c.parseValue([]string{"--profile", "work"}); err != nil {
		t.Errorf("repeat: %v", err)
	}
	if _, _, err := c.parseValue([]string{"--profile", "home"}); err == nil {
		t.Error("conflict accepted")
	}
	c = NewCore("app", "")
	if _, _, err := c.parseValue([]string{"--profile=home"}); err != nil || c.ProfileName != "home" {
		t.Errorf("app-level only: %v %q", err, c.ProfileName)
	}
}

func TestProfileGiven(t *testing.T) {
	unsetenv(t, "CLAUDE_SANDBOX_PROFILE")
	if c := NewCore("app", ""); c.profileGiven {
		t.Error("given without anything")
	}
	c := NewCore("app", "")
	c.SetProfile("work")
	if !c.profileGiven {
		t.Error("top-level --profile")
	}
	c = NewCore("app", "")
	if c.parseValue([]string{"--profile=home"}); !c.profileGiven {
		t.Error("app-level --profile")
	}
	t.Setenv("CLAUDE_SANDBOX_PROFILE", "env")
	if c := NewCore("app", ""); !c.profileGiven {
		t.Error("environment")
	}
}
