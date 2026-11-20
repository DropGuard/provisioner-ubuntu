// Package passwd turns a plaintext password into the sha512-crypt hash that
// cloud-init's identity.password field expects.
//
// It shells out to openssl rather than pulling in a crypt(3) implementation:
// openssl ships on every Ubuntu install and its output is the exact format
// subiquity and shadow both accept. Both the USB builder and the VM harness
// need this, and they previously carried identical copies.
package passwd

import (
	"fmt"
	"os/exec"
	"strings"
)

// Hash returns a sha512-crypt hash of password, suitable for
// identity.password in user-data. Each call uses a fresh random salt.
func Hash(password string) (string, error) {
	out, err := exec.Command("openssl", "passwd", "-6", password).Output()
	if err != nil {
		return "", fmt.Errorf("openssl passwd -6: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
