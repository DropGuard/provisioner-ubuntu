// Package provconfig loads config/provisioner.yaml — the single source of
// truth for identity (SSH credentials) and install parameters. Every entry
// point (usb, test-vm, test-provision) reads the same file so credentials
// can't drift between the ISO build and the VM test harness.
package provconfig

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Default identity — the single definition of "factory settings". The vmtest
// harness defaults and the golden-cache default check both reference these.
// They exist so a missing config file still produces a working install; a
// config/provisioner.yaml that sets them takes precedence at every entry point.
const (
	DefaultUsername   = "dailyuser"
	DefaultPassword   = "1"
	DefaultDiskSerial = "50026B727200FDDC"
)

// Config mirrors the yaml structure of config/provisioner.yaml.
type Config struct {
	ISO      string `yaml:"iso"`
	Disk     string `yaml:"disk"`
	Serial   string `yaml:"serial"`
	Repo     string `yaml:"repo"`
	Identity struct {
		Username string `yaml:"username"`
		Password string `yaml:"password"`
		Hostname string `yaml:"hostname"`
		SSHKey   string `yaml:"ssh_pub_key"`
		GitName  string `yaml:"git_name"`
		GitEmail string `yaml:"git_email"`
	} `yaml:"identity"`
	Network struct {
		AptMirror string `yaml:"apt_mirror"`
	} `yaml:"network"`
}

// CandidatePaths lists the search locations for provisioner.yaml, relative to
// the working directory of the command invocation.
var CandidatePaths = []string{
	"config/provisioner.yaml",
	"../config/provisioner.yaml",
	"provisioner.yaml",
	"../provisioner.yaml",
}

// Load reads the config file: explicit path first, then CandidatePaths order.
// A missing file is not an error — callers keep their built-in defaults — so
// the returned Config may be zero-valued. A file that exists but fails to
// parse IS an error: silently falling back to defaults would resurrect the
// credential drift this loader exists to prevent.
func Load(configFile string) (Config, error) {
	var cfg Config
	candidates := append([]string{configFile}, CandidatePaths...)
	for _, p := range candidates {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", p, err)
		}
		return cfg, nil
	}
	return cfg, nil
}
