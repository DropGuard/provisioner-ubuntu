package vmtest

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestNetdevArgsUsesLoopback(test *testing.T) {
	args := strings.Join(NetdevArgs(), " ")
	if !strings.Contains(args, "hostfwd=tcp:127.0.0.1:2222-:22") || strings.Contains(args, "hostfwd=tcp::") {
		test.Fatalf("SSH forwarding must bind only loopback: %s", args)
	}
}

func TestWaitForQEMU(test *testing.T) {
	for _, scenario := range []struct {
		name     string
		exitErr  error
		timesOut bool
	}{
		{name: "clean exit"},
		{name: "failed exit", exitErr: errors.New("qemu exit status 1")},
		{name: "timeout", timesOut: true},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			done := make(chan error, 1)
			if !scenario.timesOut {
				done <- scenario.exitErr
			}
			timeout := time.Minute
			if scenario.timesOut {
				timeout = time.Millisecond
			}
			killed := false
			timedOut, err := waitForQEMU(done, timeout, func() {
				killed = true
				done <- errors.New("process killed")
			})
			if timedOut != scenario.timesOut || killed != scenario.timesOut {
				test.Fatalf("unexpected timeout/kill: %v/%v", timedOut, killed)
			}
			if scenario.timesOut {
				if err == nil || !strings.Contains(err.Error(), "timed out") {
					test.Fatalf("timeout must fail, got %v", err)
				}
			} else if !errors.Is(err, scenario.exitErr) {
				test.Fatalf("expected original exit error %v, got %v", scenario.exitErr, err)
			}
		})
	}
}
