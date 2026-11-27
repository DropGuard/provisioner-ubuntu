package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"provisioner-ubuntu/internal/provconfig"

	"gopkg.in/yaml.v3"
)

func writeCommandFixture(test *testing.T, root, name, content string) {
	test.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		test.Fatal(err)
	}
}

func TestUSBPayloadUsesSelectedConfig(test *testing.T) {
	for _, prebuilt := range []bool{false, true} {
		test.Run(fmt.Sprintf("prebuilt=%t", prebuilt), func(test *testing.T) {
			repo := test.TempDir()
			for name, content := range map[string]string{
				"scripts/bootstrap.sh":                "#!/bin/sh\n",
				"scripts/first-boot.service":          "[Unit]\n",
				"config/provisioner.yaml":             "identity:\n  username: olduser\n",
				"config/proxy-subscription-cache.txt": "private-fixture",
				"dotfiles/.config/example":            "dotfile",
				"ansible/main.yml":                    "---\n",
			} {
				writeCommandFixture(test, repo, name, content)
			}
			selectedPath := filepath.Join(test.TempDir(), "selected.yaml")
			writeCommandFixture(test, filepath.Dir(selectedPath), filepath.Base(selectedPath), "identity:\n  username: selecteduser\nserial: selected-disk\n")
			config, err := provconfig.Load(selectedPath)
			if err != nil {
				test.Fatal(err)
			}
			payloadDir := ""
			if prebuilt {
				payloadDir = test.TempDir()
				writeCommandFixture(test, payloadDir, "config/provisioner.yaml", "identity:\n  username: prebuiltuser\n")
				writeCommandFixture(test, payloadDir, "config/proxy-subscription-cache.txt", "private-fixture")
			}
			payloadMap, err := buildUSBPayload(repo, payloadDir, config)
			if err != nil {
				test.Fatal(err)
			}
			var rendered provconfig.Config
			if err := yaml.Unmarshal(payloadMap["config/provisioner.yaml"], &rendered); err != nil {
				test.Fatal(err)
			}
			if rendered != config || string(payloadMap["config/proxy-subscription-cache.txt"]) != "private-fixture" {
				test.Fatalf("payload config drift or private input removed: %+v", rendered)
			}
			original, err := os.ReadFile(filepath.Join(repo, "config/provisioner.yaml"))
			if err != nil || !strings.Contains(string(original), "olduser") {
				test.Fatalf("source config was modified: %v", err)
			}
		})
	}
}

func TestPayloadFingerprintIncludesEffectiveConfig(test *testing.T) {
	repo := test.TempDir()
	config := provconfig.Config{}
	before, err := payloadFingerprint(repo, config)
	if err != nil {
		test.Fatal(err)
	}
	config.Identity.Username = "differentuser"
	after, err := payloadFingerprint(repo, config)
	if err != nil {
		test.Fatal(err)
	}
	if before == after {
		test.Fatal("external config changes must invalidate the provisioned snapshot cache")
	}
}

func TestDesktopAssertionRequiresLocalGraphicalSession(test *testing.T) {
	for _, scenario := range []struct {
		name, user, sessionType, active, remote string
		sddmDown, wantSuccess                   bool
	}{
		{name: "SDDM inactive", user: "customuser", sessionType: "wayland", active: "yes", remote: "no", sddmDown: true},
		{name: "SSH only", user: "customuser", sessionType: "tty", active: "yes", remote: "yes"},
		{name: "other user", user: "customuser2", sessionType: "wayland", active: "yes", remote: "no"},
		{name: "inactive desktop", user: "customuser", sessionType: "wayland", active: "no", remote: "no"},
		{name: "remote desktop", user: "customuser", sessionType: "x11", active: "yes", remote: "yes"},
		{name: "local Wayland", user: "customuser", sessionType: "wayland", active: "yes", remote: "no", wantSuccess: true},
		{name: "local X11", user: "customuser", sessionType: "x11", active: "yes", remote: "no", wantSuccess: true},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			binDir := test.TempDir()
			for name, content := range map[string]string{
				"systemctl": "#!/bin/sh\nexit \"$SDDM_STATUS\"\n",
				"loginctl":  "#!/bin/sh\ncase \"$1\" in\nlist-sessions) printf 'session-1 1000 fixture seat0 tty2\\n';;\nshow-session) printf '%s\\n' \"$SESSION_INFO\";;\n*) exit 2;;\nesac\n",
			} {
				if err := os.WriteFile(filepath.Join(binDir, name), []byte(content), 0o755); err != nil {
					test.Fatal(err)
				}
			}
			test.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			test.Setenv("SDDM_STATUS", "0")
			if scenario.sddmDown {
				test.Setenv("SDDM_STATUS", "3")
			}
			test.Setenv("SESSION_INFO", fmt.Sprintf("Name=%s\nType=%s\nActive=%s\nRemote=%s", scenario.user, scenario.sessionType, scenario.active, scenario.remote))
			output, err := exec.Command("/bin/sh", "-c", desktopCheckCommand("customuser", 1)).CombinedOutput()
			if (err == nil) != scenario.wantSuccess {
				test.Fatalf("desktop assertion success=%t, want %t: %v\n%s", err == nil, scenario.wantSuccess, err, output)
			}
		})
	}
}

func TestProvisionStateFinished(test *testing.T) {
	for _, state := range []string{"active", "failed"} {
		finished, err := provisionStateFinished(state)
		if !finished || err != nil {
			test.Errorf("terminal state %q: %v, %v", state, finished, err)
		}
	}
	for _, state := range []string{"", "inactive", "activating", "deactivating", "reloading", "Failed to retrieve unit state", "disconnected from message bus"} {
		finished, err := provisionStateFinished(state)
		if finished || err != nil {
			test.Errorf("transient state %q: %v, %v", state, finished, err)
		}
	}
	if finished, err := provisionStateFinished("unknown"); finished || err == nil {
		test.Fatal("an unknown service state must not be accepted as success")
	}
}

func TestConfigGenUsesConfiguredSerialAndRetargetsUser(test *testing.T) {
	root := test.TempDir()
	writeCommandFixture(test, root, "selected.yaml", "serial: configured-disk\nidentity:\n  username: configureduser\n  hostname: test-host\nnetwork:\n  apt_mirror: mirrors.example.test\n")
	output, err := os.Create(filepath.Join(root, "output.txt"))
	if err != nil {
		test.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = output
	test.Cleanup(func() {
		os.Stdout = stdout
		output.Close()
	})
	command := configgenCmd()
	command.SetArgs([]string{"--config", filepath.Join(root, "selected.yaml"), "--user", "flaguser", "--pass-hash", "$6$fixture$hash"})
	if err := command.Execute(); err != nil {
		test.Fatal(err)
	}
	os.Stdout = stdout
	data, err := os.ReadFile(output.Name())
	if err != nil {
		test.Fatal(err)
	}
	for _, want := range []string{"serial: configured-disk", "username: flaguser", "User=flaguser"} {
		if !strings.Contains(string(data), want) {
			test.Errorf("rendered config is missing %q", want)
		}
	}
}

func TestAnsibleAPTPolicyIsScoped(test *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "ansible", "main.yml"))
	if err != nil {
		test.Fatal(err)
	}
	var plays []struct {
		ModuleDefaults map[string]map[string]int `yaml:"module_defaults"`
	}
	if err := yaml.Unmarshal(data, &plays); err != nil {
		test.Fatal(err)
	}
	if len(plays) != 1 || plays[0].ModuleDefaults["ansible.builtin.apt"]["policy_rc_d"] != 101 {
		test.Fatal("APT must own policy-rc.d backup and cleanup for each package operation")
	}
	if strings.Contains(string(data), "/usr/sbin/policy-rc.d") {
		test.Fatal("playbook must not leave a separately managed global policy-rc.d")
	}
}
