package profile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"claude-sandbox/internal/seal"
)

// Config is a profile's network settings, from $CONFIG_DIR/profiles/<name>.conf. It is shared by
// every app's profile of that name, and lives on the host only, so the sandbox cannot loosen its
// own seal. A nil field was not set in the file.
type Config struct {
	Path              string // the file it came from; "" when there is none
	Bridge            *string
	BridgeSubnet      *string
	BridgeIPRange     *string
	BridgeGatewayMode *string // "" means docker's default
	Allowed           []seal.Allowed
}

func ConfigPath(configDir, name string) string {
	return filepath.Join(configDir, "profiles", name+".conf")
}

// LoadConfig reads profile name's config. A missing file is an empty Config. Everything else that
// is wrong with it — an unknown key, a bad allow entry, a file others can write — is an error: it
// is an input to the seal.
func LoadConfig(configDir, name string) (Config, error) {
	path := ConfigPath(configDir, name)
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, err
	}
	if fi.Mode().Perm()&0o022 != 0 {
		return Config{}, fmt.Errorf("profile config %s is writable by group or others (mode %o) — refusing. chmod go-w it.", path, fi.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	cfg := Config{Path: path}
	for i, line := range strings.Split(string(data), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if strings.TrimSpace(line) == "" {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !found || k == "" {
			return Config{}, fmt.Errorf("%s:%d: not in key = value form", path, i+1)
		}
		var field **string
		switch k {
		case "bridge":
			field = &cfg.Bridge
		case "bridge-subnet":
			field = &cfg.BridgeSubnet
		case "bridge-ip-range":
			field = &cfg.BridgeIPRange
		case "bridge-gateway-mode":
			field = &cfg.BridgeGatewayMode
		case "allow":
			a, err := seal.ParseAllowed(v)
			if err != nil {
				return Config{}, fmt.Errorf("%s:%d: %v", path, i+1, err)
			}
			cfg.Allowed = append(cfg.Allowed, a)
			continue
		default:
			return Config{}, fmt.Errorf("%s:%d: unknown key '%s' (bridge, bridge-subnet, bridge-ip-range, bridge-gateway-mode, allow)", path, i+1, k)
		}
		if k == "bridge" && v == "" {
			return Config{}, fmt.Errorf("%s:%d: empty bridge", path, i+1)
		}
		if *field != nil {
			return Config{}, fmt.Errorf("%s:%d: '%s' given twice", path, i+1, k)
		}
		*field = &v
	}
	return cfg, nil
}

// WriteConfig writes a new config for profile name, in the form LoadConfig reads. It never
// replaces an existing one.
func WriteConfig(configDir, name string, cfg Config) (path string, err error) {
	var b strings.Builder
	for _, f := range []struct {
		key string
		v   *string
	}{
		{"bridge", cfg.Bridge},
		{"bridge-subnet", cfg.BridgeSubnet},
		{"bridge-ip-range", cfg.BridgeIPRange},
		{"bridge-gateway-mode", cfg.BridgeGatewayMode},
	} {
		if f.v != nil {
			fmt.Fprintf(&b, "%s = %s\n", f.key, *f.v)
		}
	}
	for _, a := range cfg.Allowed {
		fmt.Fprintf(&b, "allow = %s\n", a)
	}
	path = ConfigPath(configDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(b.String()); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	return path, f.Close()
}
