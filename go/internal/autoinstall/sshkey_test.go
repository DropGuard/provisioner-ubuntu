package autoinstall

import (
	"strings"
	"testing"
)

// TestSSHKeyImpliesServer guards the rule that openssh-server is only installed
// when the user asked for it. The install pipeline runs entirely through
// first-boot.service on the target machine, so a desktop that nobody will SSH
// into must not end up listening on port 22. A configured public key is the
// signal that SSH is wanted.
func TestSSHKeyImpliesServer(t *testing.T) {
	t.Run("no key, no server", func(t *testing.T) {
		out, err := RenderUserData(Default())
		if err != nil {
			t.Fatalf("RenderUserData: %v", err)
		}
		if strings.Contains(out, "install-server: true") {
			t.Error("default config must not install openssh-server")
		}
	})

	t.Run("key implies server", func(t *testing.T) {
		const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKey user@host"
		c := Default()
		c.Identity.SSHKey = key
		out, err := RenderUserData(c)
		if err != nil {
			t.Fatalf("RenderUserData: %v", err)
		}
		if !strings.Contains(out, "install-server: true") {
			t.Error("a configured SSH key must install openssh-server")
		}
		if !strings.Contains(out, key) {
			t.Error("the SSH key must reach authorized-keys")
		}
	})
}
