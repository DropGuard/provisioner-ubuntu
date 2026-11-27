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
// These are explicit factory/test values, not substitutes for missing input.
const (
	DefaultUsername   = "dailyuser"
	DefaultPassword   = "1"
	DefaultDiskSerial = "50026B727200FDDC"
	DefaultHostname   = "ubuntu"
	DefaultAptMirror  = "mirrors.ustc.edu.cn"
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

// Load reads an explicit config file, or searches CandidatePaths when none is
// specified. Only absent implicit candidates are skipped. Required values are
// checked by each command after applying its flag overrides.
func Load(configFile string) (Config, error) {
	var cfg Config
	candidates := CandidatePaths
	if configFile != "" {
		candidates = []string{configFile}
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			if configFile == "" && os.IsNotExist(err) {
				continue
			}
			return Config{}, fmt.Errorf("read config %s: %w", p, err)
		}
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse %s: %w", p, err)
		}
		return cfg, nil
	}
	return Config{}, fmt.Errorf("no provisioner config found (searched %v); copy config/provisioner.example.yaml or specify --config", candidates)
}

func (config Config) YAML() ([]byte, error) {
	return yaml.Marshal(config)
}
