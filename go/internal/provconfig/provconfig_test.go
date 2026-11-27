package provconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLoadExplicitConfigDoesNotFallBack(test *testing.T) {
	test.Chdir(test.TempDir())
	if err := os.Mkdir("config", 0o755); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile("config/provisioner.yaml", []byte("serial: unexpected-fallback\n"), 0o644); err != nil {
		test.Fatal(err)
	}
	_, err := Load("missing-config.yaml")
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "missing-config.yaml") {
		test.Fatalf("expected explicit missing-path error, got %v", err)
	}
	_, err = Load("config")
	if err == nil {
		test.Fatal("an explicit unreadable config must not fall back")
	}
}

func TestLoadMissingImplicitConfigErrors(test *testing.T) {
	test.Chdir(test.TempDir())
	if _, err := Load(""); err == nil || !strings.Contains(err.Error(), "no provisioner config found") {
		test.Fatalf("expected missing implicit config error, got %v", err)
	}
	if err := os.MkdirAll("config/provisioner.yaml", 0o755); err != nil {
		test.Fatal(err)
	}
	if _, err := Load(""); err == nil {
		test.Fatal("existing but unreadable implicit config must fail")
	}
}

func TestLoadAndRenderPartialConfig(test *testing.T) {
	path := filepath.Join(test.TempDir(), "selected.yaml")
	if err := os.WriteFile(path, []byte("identity:\n  username: customuser\nserial: custom-disk\nnetwork:\n  apt_mirror: mirrors.example.test\n"), 0o600); err != nil {
		test.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		test.Fatal(err)
	}
	if config.Identity.Username != "customuser" || config.Serial != "custom-disk" || config.Network.AptMirror != "mirrors.example.test" {
		test.Fatalf("unexpected effective config: %+v", config)
	}
	data, err := config.YAML()
	if err != nil {
		test.Fatal(err)
	}
	var rendered Config
	if err := yaml.Unmarshal(data, &rendered); err != nil || !reflect.DeepEqual(config, rendered) {
		test.Fatalf("effective config did not round-trip: %v", err)
	}
}

func TestLoadMalformedConfig(test *testing.T) {
	path := filepath.Join(test.TempDir(), "broken.yaml")
	if err := os.WriteFile(path, []byte("identity: [\n"), 0o600); err != nil {
		test.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "parse "+path) {
		test.Fatalf("expected a config parse error, got %v", err)
	}
}
