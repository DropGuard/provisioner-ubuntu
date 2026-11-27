package vmtest

import (
	"context"
	"fmt"
	"net"
	"time"

	"golang.org/x/crypto/ssh"

	"provisioner-ubuntu/internal/provconfig"
)

// Guest communication in the booted VM runs over SSH instead of the QEMU
// guest agent: QEMU 10.x removed the guest-* commands from QMP (the agent is
// now reachable only via its virtio-serial chardev), while the golden image
// already installs openssh-server with allow-pw: true. SSH gives structured
// stdout/stderr/exit-code assertions with no hand-rolled protocol.

// The golden image's autoinstall identity. Defaults are the single-source
// provconfig defaults; the test-vm/test-provision commands override them from
// config/provisioner.yaml via SetTestCredentials so the harness can't drift
// from the identity baked into the ISO.
var (
	testSSHUser     = provconfig.DefaultUsername
	testSSHPassword = provconfig.DefaultPassword
)

// SetTestCredentials sets the validated SSH identity used to reach test VMs.
func SetTestCredentials(user, password string) {
	testSSHUser = user
	testSSHPassword = password
}

// TestCredentials returns the identity in effect — for callers that must embed
// it in guest-side commands (e.g. sudo -S).
func TestCredentials() (user, password string) {
	return testSSHUser, testSSHPassword
}

// sshConfig returns the client config for the throwaway test VM: password auth
// with the golden's known password, host key verification skipped.
func sshConfig() *ssh.ClientConfig {
	return &ssh.ClientConfig{
		User:            testSSHUser,
		Auth:            []ssh.AuthMethod{ssh.Password(testSSHPassword)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         5 * time.Second,
	}
}

// waitForSSH waits until the guest's sshd accepts password auth on the
// forwarded port (127.0.0.1:port), then returns an authenticated client. The
// wait is event-driven: context bounds the total time, a ticker paces the
// retries, and select delivers whichever fires first.
func waitForSSH(port int, timeout time.Duration) (*ssh.Client, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	cfg := sshConfig()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	dialer := net.Dialer{Timeout: cfg.Timeout}
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var lastErr error
	for {
		// Bound each TCP connection and handshake by the attempt timeout and
		// the overall deadline, including a peer that accepts TCP but stalls.
		attemptDeadline := time.Now().Add(cfg.Timeout)
		if deadline.Before(attemptDeadline) {
			attemptDeadline = deadline
		}
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err == nil {
			if err = conn.SetDeadline(attemptDeadline); err == nil {
				sshConn, chans, reqs, handshakeErr := ssh.NewClientConn(conn, addr, cfg)
				err = handshakeErr
				if err == nil {
					client := ssh.NewClient(sshConn, chans, reqs)
					if err = ctx.Err(); err == nil {
						err = conn.SetDeadline(time.Time{})
					}
					if err == nil {
						return client, nil
					}
					client.Close()
				}
			}
			conn.Close()
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("ssh %s not ready within %v (last: %w)", addr, timeout, lastErr)
		case <-ticker.C:
		}
	}
}

// SshRun runs cmd inside the guest via SSH and returns combined stdout+stderr.
// The timeout includes session creation and command execution. On timeout the
// client is closed to unblock SSH requests, so it cannot be reused; callers
// should not run concurrent commands on the same client. Remote exit errors
// are returned unchanged when the deadline has not elapsed.
func SshRun(client *ssh.Client, cmd string, timeout time.Duration) (output string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		client.Close()
		close(closed)
	})
	defer func() {
		// Join an in-flight close before returning, rather than leaving a
		// blocked NewSession/CombinedOutput request in a detached goroutine.
		stopped := stop()
		if !stopped {
			<-closed
		}
		if ctx.Err() != nil {
			if stopped {
				client.Close()
			}
			err = fmt.Errorf("ssh command %q timed out after %v: %w", cmd, timeout, ctx.Err())
		}
	}()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	sess, err := client.NewSession()
	if err != nil {
		return "", fmt.Errorf("ssh session: %w", err)
	}
	defer sess.Close()
	out, err := sess.CombinedOutput(cmd)
	return string(out), err
}
