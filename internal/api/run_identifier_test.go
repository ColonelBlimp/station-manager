package api

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The run identifier (W-0033 slice 2, criterion 2; ADR 0105, fourth amendment): one value
// for one run of the daemon, published by /v1/version, /v1/app/lifetime and the
// X-Sm-Daemon-Instance header, and generated independently at every start, even when two
// starts read the same clock.

// Two starts that read the same clock still get different identifiers. The clock is
// pinned for both, so an identifier made from the clock alone gives the same value twice.
func TestRunIdentifier_TwoStartsAtTheSameClockReadingDiffer(t *testing.T) {
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	first, second := mintProcessInstance(at), mintProcessInstance(at)
	if first == "" || second == "" {
		t.Fatalf("an empty identifier: %q, %q", first, second)
	}
	if first == second {
		t.Fatalf("two starts at the same clock reading got the same identifier %q; want one generated independently at each start", first)
	}
}

// runIdentifierHelperAt names the variable that turns TestRunIdentifierHelper on: the
// instant, RFC 3339, at which the helper mints.
const runIdentifierHelperAt = "SM_RUN_IDENTIFIER_HELPER_AT"

// TestRunIdentifierHelper is the subprocess body; it runs only when asked. A fresh process,
// as a start is, it prints what the production minting gives for the pinned instant, then
// the identifier this process was initialized with.
func TestRunIdentifierHelper(t *testing.T) {
	raw := os.Getenv(runIdentifierHelperAt)
	if raw == "" {
		t.Skip("the run-identifier helper runs only as a subprocess")
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, "helper instant:", err)
		os.Exit(99)
	}
	fmt.Printf("pinned=%s\ninitialized=%s\n", mintProcessInstance(at), processInstance)
	os.Exit(0)
}

// Two processes, each a fresh start, mint at the same pinned instant and get different
// identifiers; the random parts they were initialized with differ too. Calls within one
// process cannot show this: a source that starts again with each process (a counter, a
// seed taken from the clock) gives different values within a process and the same value
// at every start (codex-401).
func TestRunIdentifier_TwoProcessesAtTheSameClockReadingDiffer(t *testing.T) {
	at := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	type start struct{ pinned, initialized string }
	run := func(which string) start {
		t.Helper()
		cmd := exec.Command(os.Args[0], "-test.run=^TestRunIdentifierHelper$", "-test.count=1")
		cmd.Env = append(os.Environ(), runIdentifierHelperAt+"="+at.Format(time.RFC3339Nano))
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("the %s process: %v; stderr %q", which, err, stderr.String())
		}
		var s start
		for _, line := range strings.Split(stdout.String(), "\n") {
			if v, ok := strings.CutPrefix(line, "pinned="); ok {
				s.pinned = v
			}
			if v, ok := strings.CutPrefix(line, "initialized="); ok {
				s.initialized = v
			}
		}
		if s.pinned == "" || s.initialized == "" {
			t.Fatalf("the %s process printed %q", which, stdout.String())
		}
		return s
	}
	first, second := run("first"), run("second")
	if first.pinned == second.pinned {
		t.Fatalf("two processes minting at the same clock reading got the same identifier %q; want one generated independently at each start", first.pinned)
	}
	_, firstRandom, _ := strings.Cut(first.initialized, ".")
	_, secondRandom, _ := strings.Cut(second.initialized, ".")
	if firstRandom == "" || secondRandom == "" {
		t.Fatalf("a process was initialized without a random part: %q, %q", first.initialized, second.initialized)
	}
	if firstRandom == secondRandom {
		t.Fatalf("two processes were initialized with the same random part %q (%q, %q)", firstRandom, first.initialized, second.initialized)
	}
}

// This run's identifier was minted so: the start time, then sixteen random bytes as
// base64url. Without the random part, two starts at the same clock reading could share it.
func TestRunIdentifier_ThisRunsHasItsRandomPart(t *testing.T) {
	clock, random, found := strings.Cut(processInstance, ".")
	if !found || clock == "" {
		t.Fatalf("this run's identifier %q has no random part after the start time", processInstance)
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(random)
	if err != nil || len(b) != processInstanceRandomBytes {
		t.Fatalf("this run's identifier %q: its random part decodes to %d bytes (%v); want %d", processInstance, len(b), err, processInstanceRandomBytes)
	}
}

// One run shows one identifier on all three surfaces, and an admission, which moves the
// admission generation, leaves it as it was.
func TestRunIdentifier_OneValueOnEverySurfaceAcrossAnAdmission(t *testing.T) {
	l := startChecked(t)
	_, c := l.clients(t)

	seen := func(when string) (string, uint64) {
		t.Helper()
		status, body, h := l.appDo(t, c, lifeA, http.MethodGet, "/v1/version", "")
		if status != http.StatusOK {
			t.Fatalf("%s: /v1/version: %d %s", when, status, body)
		}
		var v struct {
			Instance string `json:"instance"`
		}
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("%s: /v1/version: %v in %s", when, err, body)
		}
		st := l.readAdmission(t, c, lifeA)
		header := h.Get(daemonInstanceHeader)
		if v.Instance == "" || v.Instance != st.Instance || v.Instance != header {
			t.Fatalf("%s: /v1/version says %q, /v1/app/lifetime %q, the header %q; want one nonempty value", when, v.Instance, st.Instance, header)
		}
		return v.Instance, st.Generation
	}

	before, gen := seen("before the admission")
	l.mustAdmit(t, c, lifeA)
	after, genAfter := seen("after the admission")
	if genAfter != gen+1 {
		t.Fatalf("the admission moved the generation from %d to %d; want %d", gen, genAfter, gen+1)
	}
	if after != before {
		t.Fatalf("the admission changed the run identifier from %q to %q", before, after)
	}
}
