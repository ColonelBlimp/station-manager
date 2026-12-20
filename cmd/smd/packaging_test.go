package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// The packaged systemd unit declares an absolute TimeoutStopSec backstop (20s per the LC-2 ruling)
// above the default 10s application shutdown budget, so a wedged teardown is always reaped by systemd
// even if the orchestrated drain overruns its own budget. (Moved from shutdown_test.go in ADR 0070
// phase 3c — this invariant is unrelated to the deleted gracefulShutdown.)
func TestSmdService_DeclaresTimeoutStopSecBackstop(t *testing.T) {
	b, err := os.ReadFile("../../packaging/smd.service")
	if err != nil {
		t.Fatalf("read smd.service: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, "TimeoutStopSec=20") {
		t.Errorf("smd.service must declare TimeoutStopSec=20 (absolute systemd cap); got:\n%s", s)
	}
}

// A lock refusal is not retried (W-0033 criterion 8): the unit names both refusal codes, "in
// use" (ExitInUse) and an unsafe lock file (ExitUnsafeLock), in RestartPreventExitStatus.
func TestSmdService_DoesNotRetryALockRefusal(t *testing.T) {
	b, err := os.ReadFile("../../packaging/smd.service")
	if err != nil {
		t.Fatalf("read smd.service: %v", err)
	}
	want := fmt.Sprintf("\nRestartPreventExitStatus=%d %d\n", ExitInUse, ExitUnsafeLock)
	if !strings.Contains(string(b), want) {
		t.Errorf("smd.service must declare %q; got:\n%s", strings.TrimSpace(want), b)
	}
}
