package payload

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"provisioner-ubuntu/internal/provconfig"

	"gopkg.in/yaml.v3"
)

// writeTree creates files under dir for a fake repo.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readAll(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

// TestBuildFullRepo verifies a complete payload: binary + the shipped scripts
// (with the payload filenames the late-commands reference) + config/ + dotfiles/.
func TestBuildFullRepo(t *testing.T) {
	repo := t.TempDir()
	bin := filepath.Join(repo, "provisioner")
	os.WriteFile(bin, []byte("ELF"), 0o755)
	writeTree(t, filepath.Join(repo, "scripts"), map[string]string{
		"first-boot.service": "[Unit]\n",
		"bootstrap.sh":       "#!/bin/sh\n",
		"copy-to-usb.py":     "should not be copied\n", // not in the manifest
	})
	writeTree(t, filepath.Join(repo, "config"), map[string]string{
		"apt-packages.list": "curl\n",
		"mise.toml":         "[tools]\nnode = \"lts\"\n",
	})
	writeTree(t, filepath.Join(repo, "dotfiles"), map[string]string{
		".bashrc": "export FOO=1\n",
	})

	out := filepath.Join(t.TempDir(), "payload")
	if err := Build(Options{
		Out: out, Binary: bin,
		Scripts:  filepath.Join(repo, "scripts"),
		Config:   filepath.Join(repo, "config"),
		Dotfiles: filepath.Join(repo, "dotfiles"),
	}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	for _, name := range []string{"provision", "first-boot.service", "bootstrap-provision.sh"} {
		if _, err := os.Stat(filepath.Join(out, name)); err != nil {
			t.Errorf("missing payload file %s: %v", name, err)
		}
	}
	if readAll(t, filepath.Join(out, "provision")) != "ELF" {
		t.Error("provision content mismatch")
	}
	// The non-manifest script must not leak into the payload.
	if _, err := os.Stat(filepath.Join(out, "copy-to-usb.py")); err == nil {
		t.Error("copy-to-usb.py should not be in the payload")
	}
	if readAll(t, filepath.Join(out, "config", "apt-packages.list")) != "curl\n" {
		t.Error("config not copied")
	}
	if readAll(t, filepath.Join(out, "dotfiles", ".bashrc")) != "export FOO=1\n" {
		t.Error("dotfiles not copied")
	}
	// Scripts and binary must be executable.
	for _, name := range []string{"provision", "first-boot.service"} {
		fi, err := os.Stat(filepath.Join(out, name))
		if err != nil {
			continue
		}
		if fi.Mode()&0o111 == 0 {
			t.Errorf("%s not executable: %v", name, fi.Mode())
		}
	}
}

// TestBuildBinaryOnly verifies a minimal payload (binary only) works and that
// the repo root can be "." (no scripts/config/dotfiles present).
func TestBuildBinaryOnly(t *testing.T) {
	out := filepath.Join(t.TempDir(), "payload")
	if err := Build(Options{Out: out, Binary: "/bin/true"}); err != nil {
		t.Fatalf("Build: %v", err)
	}
	b, err := os.ReadFile(filepath.Join(out, "provision"))
	if err != nil {
		t.Fatalf("provision: %v", err)
	}
	if !strings.HasPrefix(string(b), "\x7fELF") {
		t.Errorf("provision should be the copied binary, got %q", string(b[:4]))
	}
}

func TestBuildUsesEffectiveConfigAndKeepsPrivateFiles(test *testing.T) {
	repo := test.TempDir()
	writeTree(test, filepath.Join(repo, "config"), map[string]string{
		"provisioner.yaml":             "identity:\n  username: olduser\n",
		"proxy-subscription.txt":       "synthetic-private-url",
		"proxy-subscription-cache.txt": "synthetic-private-cache",
	})
	config := provconfig.Config{}
	config.Identity.Username = "selecteduser"
	out := test.TempDir()
	if err := Build(Options{Out: out, Config: filepath.Join(repo, "config"), ProvisionConfig: &config}); err != nil {
		test.Fatal(err)
	}
	var rendered provconfig.Config
	if err := yaml.Unmarshal([]byte(readAll(test, filepath.Join(out, "config/provisioner.yaml"))), &rendered); err != nil {
		test.Fatal(err)
	}
	if rendered != config {
		test.Fatalf("payload did not use the effective config: %+v", rendered)
	}
	for name, want := range map[string]string{
		"proxy-subscription.txt":       "synthetic-private-url",
		"proxy-subscription-cache.txt": "synthetic-private-cache",
	} {
		if got := readAll(test, filepath.Join(out, "config", name)); got != want {
			test.Fatalf("private input %s changed: got %q, want %q", name, got, want)
		}
	}
	if !strings.Contains(readAll(test, filepath.Join(repo, "config/provisioner.yaml")), "olduser") {
		test.Fatal("source config must not be modified")
	}
}
