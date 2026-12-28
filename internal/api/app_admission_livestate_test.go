package api

import (
	stderr "errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/events"
	"github.com/ColonelBlimp/station-manager/internal/livestate"
)

// App admission reports to the station's live state (W-0033 slice 2, step 3, group 1;
// criteria 3 to 5). An admission moves the generation once, with the app held; nothing
// else the admission or an exit does moves it. Every case but the failures of the session
// record goes through the app listener's real routes, and each is judged on the tracker,
// the admission and the file together.

// liveBed is an exit bed whose server reports to a tracker.
type liveBed struct {
	*exitBed
	live *livestate.Tracker
}

func newLiveBed(t *testing.T) *liveBed {
	t.Helper()
	b := &liveBed{exitBed: newExitBed(t, true), live: livestate.New()}
	b.srv.SetLiveState(b.live)
	return b
}

// resolved is the tracker's reading, which must be resolved.
func (b *liveBed) resolved(what string) (uint64, livestate.State) {
	b.t.Helper()
	r := b.live.Read()
	g, ok := r.Generation()
	if !ok {
		b.t.Fatalf("%s: the live state is unresolved; want a resolved reading", what)
	}
	return g, r.State
}

// at fails the test unless the tracker reads, resolved, this generation and app held.
func (b *liveBed) at(what string, gen uint64, held bool) {
	b.t.Helper()
	if g, st := b.resolved(what); g != gen || st.AppHeld != held {
		b.t.Fatalf("%s: generation %d, app held %v; want %d and %v", what, g, st.AppHeld, gen, held)
	}
}

// heldOpenQuery counts the open sessions whose open sitting a lifetime holds.
const heldOpenQuery = `SELECT COUNT(*) FROM operating_session s JOIN operating_session_interval i ON i.session_id = s.id
	WHERE s.closed_at IS NULL AND i.end_state = 'open' AND i.app_lifetime = ?`

// withScope adds a scope to the admission, last, under its order.
func (b *liveBed) withScope(sc operatingScope) {
	a := &b.srv.admission
	a.mu.Lock()
	defer a.mu.Unlock()
	a.scopes = append(a.scopes, sc)
}

// withSessions replaces the admission's view of the session record, under its order.
func (b *liveBed) withSessions(wrap func(admissionSessions) admissionSessions) {
	a := &b.srv.admission
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessions = wrap(a.sessions)
}

// admitAsync sends an admit for what was read and answers its status, 0 when the request
// itself failed. The request is built here, on the test's goroutine.
func (b *liveBed) admitAsync(lifetime string, read admissionState) <-chan int {
	b.t.Helper()
	r := b.acceptable(b.t, true, http.MethodPost, "/v1/app/lifetime", b.cred)
	r.Header.Set(appLifetimeHeader, lifetime)
	r.Header.Set(defaultLogbookHeader, ensureDefaultLogbook(b.t, b.srv))
	body := fmt.Sprintf(`{"daemon_instance":%q,"generation":%d}`, read.Instance, read.Generation)
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Type", "application/json")
	out := make(chan int, 1)
	go func() {
		resp, err := b.c.Do(r)
		if err != nil {
			out <- 0
			return
		}
		_ = resp.Body.Close()
		out <- resp.StatusCode
	}()
	return out
}

// sessionsHook is the admission's view of the session record with the test's own steps.
// afterStart runs once the start step has committed, before the admission goes on;
// announce, when set, stands in for the announcement of what the step changed.
type sessionsHook struct {
	admissionSessions
	afterStart func(lifetime string)
	announce   func()
}

func (h sessionsHook) start(lifetime string) (func(), error) {
	announce, err := h.admissionSessions.start(lifetime)
	if err != nil {
		return announce, err
	}
	if h.afterStart != nil {
		h.afterStart(lifetime)
	}
	if h.announce != nil {
		return h.announce, nil
	}
	return announce, nil
}

func within(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not happen", what)
	}
}

// An admission moves the generation once, with the app held. A replacement moves it again,
// though an app was already held.
func TestLiveState_AnAdmissionMovesOnceWithTheAppHeld(t *testing.T) {
	b := newLiveBed(t)
	g0, st := b.resolved("before any admission")
	if st.AppHeld {
		t.Fatalf("before any admission: %+v; want no app held", st)
	}
	b.mustBeAdmitted(lifeA)
	b.at("after A's admission", g0+1, true)
	b.mustBeAdmitted(lifeB)
	b.at("after B replaced A", g0+2, true)
}

// A repeat moves nothing. A failed replacement moves nothing and leaves the holder held,
// and the app's own repair of it, through complete, moves nothing.
func TestLiveState_ARepeatAFailedReplacementAndARepairMoveNothing(t *testing.T) {
	b := newLiveBed(t)
	g0, _ := b.resolved("before any admission")
	b.mustBeAdmitted(lifeA)
	b.at("after A's admission", g0+1, true)
	if status, code := b.admitted(lifeA); status != http.StatusOK {
		t.Fatalf("A admitted again: %d %s", status, code)
	}
	b.at("after a repeat", g0+1, true)
	restore := b.failSessionWrites()
	if status, _ := b.admitted(lifeB); status != http.StatusServiceUnavailable {
		t.Fatalf("the replacement: %d; want 503", status)
	}
	b.at("after the failed replacement", g0+1, true)
	restore()
	if status, code, posted := b.shellAdmits(lifeA); !posted || status != http.StatusOK {
		t.Fatalf("the repair: %d %s, admit sent %v; want an admit that succeeds", status, code, posted)
	}
	b.at("after the repair", g0+1, true)
}

// failingSessions is a session record whose exit-record read or start step fails.
type failingSessions struct{ readErr, startErr error }

func (f *failingSessions) exitRecorded(string) (bool, error) { return false, f.readErr }
func (f *failingSessions) start(string) (func(), error)      { return func() {}, f.startErr }

// An admission that fails gives up its place: a failed exit-record read, a failed start and
// a start that finds the lifetime retired, at a first admission and at a replacement
// (codex-409). Nothing moves, the reading is resolved again, and a holder is still held.
func TestLiveState_AFailedAdmissionMovesNothing(t *testing.T) {
	injected := stderr.New("injected failure")
	for _, tc := range []struct {
		name string
		fail failingSessions
	}{
		{"the exit-record read fails", failingSessions{readErr: injected}},
		{"the start step fails", failingSessions{startErr: injected}},
		{"the start step finds the lifetime retired", failingSessions{startErr: errLifetimeRetired}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, replacing := range []bool{false, true} {
				live := livestate.New()
				sessions := &failingSessions{}
				a := &appAdmission{live: live, sessions: sessions}
				var gen uint64
				if replacing {
					if _, err := a.admit(lifeA, processInstance, 0); err != nil {
						t.Fatal(err)
					}
					gen = 1
				}
				before := live.Read()
				if replacing && !before.State.AppHeld {
					t.Fatalf("after A's admission: %+v; want the app held", before.State)
				}
				*sessions = tc.fail
				if _, err := a.admit(lifeB, processInstance, gen); err == nil {
					t.Fatalf("replacing %v: the admission succeeded; want it refused", replacing)
				}
				after := live.Read()
				g0, _ := before.Generation()
				if g, ok := after.Generation(); !ok || g != g0 || after.State != before.State {
					t.Fatalf("replacing %v: generation %d (resolved %v), %+v; want %d and %+v", replacing, g, ok, after.State, g0, before.State)
				}
			}
		})
	}
}

// countingSessions is a session record whose start step succeeds, or fails while fail is set,
// and which counts the announcements made of its steps.
type countingSessions struct {
	fail      bool
	announced int
}

func (c *countingSessions) exitRecorded(string) (bool, error) { return false, nil }

func (c *countingSessions) start(string) (func(), error) {
	if c.fail {
		return func() {}, stderr.New("injected failure")
	}
	return func() { c.announced++ }, nil
}

// Every start step that succeeds is announced once: an admission's, and the repair's through
// complete after a failed replacement. The start step returns its announcement for the caller
// to make (codex-410), so a caller that forgot it would announce nothing; a step that failed,
// and a repeat that runs no step, announce nothing.
func TestAppAdmission_EveryStartStepIsAnnouncedOnce(t *testing.T) {
	sessions := &countingSessions{}
	a := &appAdmission{sessions: sessions}
	step := func(what, lifetime string, generation uint64, ok bool, want int) {
		t.Helper()
		if _, err := a.admit(lifetime, processInstance, generation); (err == nil) != ok {
			t.Fatalf("%s: %v; want success %v", what, err, ok)
		}
		if sessions.announced != want {
			t.Fatalf("%s: %d announcements in all; want %d", what, sessions.announced, want)
		}
	}
	step("A's admission", lifeA, 0, true, 1)
	sessions.fail = true
	step("B's failed replacement", lifeB, 1, false, 1)
	sessions.fail = false
	step("A's repair", lifeA, 1, true, 2)
	step("a repeat", lifeA, 1, true, 2)
}

// gateScope parks the next admission inside its stop of the scopes, once: after the
// admission has taken its place, before the session's start step.
type gateScope struct {
	armed   atomic.Bool
	arrived chan struct{}
	release chan struct{}
}

func (g *gateScope) RetireOperating() {
	if g.armed.CompareAndSwap(true, false) {
		close(g.arrived)
		<-g.release
	}
}

func (g *gateScope) PublishOperating(string) {}

// The positions of an admission (W-0033 slice 2, the tests of criterion 3):
//   - before its place is taken, the order being held elsewhere: resolved, with the
//     generation and state from before it;
//   - its place taken, the scopes stopping: unresolved, with no generation;
//   - its session committed and visible through another connection, the holder not yet
//     set: unresolved, with no generation (question 7);
//   - after it: the new generation and the app held, in one reading.
func TestLiveState_AnAdmissionsPositions(t *testing.T) {
	b := newLiveBed(t)
	b.mustBeAdmitted(lifeA)
	g1, _ := b.resolved("after A's admission")

	gate := &gateScope{arrived: make(chan struct{}), release: make(chan struct{})}
	b.withScope(gate)
	var gap struct {
		mu      sync.Mutex
		ran     bool
		held    int
		err     error
		reading livestate.Reading
	}
	b.withSessions(func(s admissionSessions) admissionSessions {
		return sessionsHook{admissionSessions: s, afterStart: func(lifetime string) {
			gap.mu.Lock()
			defer gap.mu.Unlock()
			gap.ran = true
			gap.err = b.raw.QueryRow(heldOpenQuery, lifetime).Scan(&gap.held)
			gap.reading = b.live.Read()
		}}
	})

	read := b.readAdmission(t, b.c, lifeB)
	release := b.srv.HoldSessionOrder()
	gate.armed.Store(true)
	answer := b.admitAsync(lifeB, read)
	// Whatever point the admission has reached, it has not taken its place: that needs
	// the order, which is held here.
	b.at("before the admission's place is taken", g1, true)
	release()

	within(t, "the admission reaching the scopes' stop", gate.arrived)
	if g, ok := b.live.Read().Generation(); ok {
		t.Fatalf("with the admission's place taken: resolved at generation %d; want unresolved", g)
	}
	close(gate.release)
	if status := <-answer; status != http.StatusOK {
		t.Fatalf("B's admission: %d; want 200", status)
	}

	gap.mu.Lock()
	defer gap.mu.Unlock()
	switch {
	case !gap.ran:
		t.Fatal("the start step's commit was never reached")
	case gap.err != nil || gap.held != 1:
		t.Fatalf("after the start step's commit another connection sees %d open sessions held by B (%v); want 1", gap.held, gap.err)
	case gap.reading.Resolved():
		g, _ := gap.reading.Generation()
		t.Fatalf("with B's session committed and the holder not yet set: resolved at generation %d; want unresolved", g)
	}
	b.at("after B's admission", g1+1, true)
}

// probeScope, published last, looks at what a subscriber of the hub has been sent, and
// at the live state, at the moment the scopes are published to a lifetime.
type probeScope struct {
	ch   <-chan events.Event
	live *livestate.Tracker
	mu   sync.Mutex
	at   []probed
}

type probed struct {
	sessionEvents int
	reading       livestate.Reading
}

func drainSessionEvents(ch <-chan events.Event) int {
	n := 0
	for {
		select {
		case ev := <-ch:
			if ev.Name == events.NameOperatingSessionChanged {
				n++
			}
		default:
			return n
		}
	}
}

func (p *probeScope) RetireOperating() {}

func (p *probeScope) PublishOperating(string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.at = append(p.at, probed{sessionEvents: drainSessionEvents(p.ch), reading: p.live.Read()})
}

// The session's event is sent after the admission's move and after the scopes are
// published to the new lifetime, exactly once (codex-410, codex-411).
func TestLiveState_TheSessionEventFollowsTheAdmission(t *testing.T) {
	b := newLiveBed(t)
	g0, _ := b.resolved("before any admission")
	ch, cancel := b.srv.hub.Subscribe()
	defer cancel()
	probe := &probeScope{ch: ch, live: b.live}
	b.withScope(probe)

	b.mustBeAdmitted(lifeA)
	probe.mu.Lock()
	at := append([]probed(nil), probe.at...)
	probe.mu.Unlock()
	if len(at) != 1 {
		t.Fatalf("the scopes were published %d times; want once", len(at))
	}
	if at[0].sessionEvents != 0 {
		t.Fatalf("%d session events had been sent when the scopes were published; want none yet", at[0].sessionEvents)
	}
	if g, ok := at[0].reading.Generation(); !ok || g != g0+1 || !at[0].reading.State.AppHeld {
		t.Fatalf("when the scopes were published the live state read generation %d (resolved %v), %+v; want the move recorded", g, ok, at[0].reading.State)
	}
	if n := drainSessionEvents(ch); n != 1 {
		t.Fatalf("after the admission %d session events had been sent; want 1", n)
	}
}

// A failure in the session's event comes after the move: the new lifetime stays held, with
// one move and its scopes published once. The app's own flow then sends no admit, and a
// duplicate admit moves nothing, publishes nothing and sends no event (codex-410, codex-411).
func TestLiveState_AFailedSessionEventLeavesTheAdmissionCounted(t *testing.T) {
	b := newLiveBed(t)
	b.mustBeAdmitted(lifeA)
	g1, _ := b.resolved("after A's admission")
	b.withSessions(func(s admissionSessions) admissionSessions {
		return sessionsHook{admissionSessions: s, announce: func() { panic("injected: the session's event") }}
	})
	scopes := len(b.scopeEvents())

	if status := <-b.admitAsync(lifeB, b.readAdmission(t, b.c, lifeB)); status == http.StatusOK {
		t.Fatal("B's admission answered 200; want the injected failure")
	}
	b.at("after the failed event", g1+1, true)
	published := b.scopeEvents()[scopes:]
	if !sameStrings(published, []string{"retire", "publish " + lifeB}) {
		t.Fatalf("the scopes saw %v; want them stopped and published to B once", published)
	}

	b.withSessions(func(s admissionSessions) admissionSessions { return s.(sessionsHook).admissionSessions })
	sent := b.sessionEvents()
	if status, code, posted := b.shellAdmits(lifeB); posted || status != http.StatusOK {
		t.Fatalf("the app's own flow: %d %s, admit sent %v; want no admit sent", status, code, posted)
	}
	if status, code := b.admitted(lifeB); status != http.StatusOK {
		t.Fatalf("a duplicate admit: %d %s; want 200", status, code)
	}
	b.at("after the retries", g1+1, true)
	if after := b.scopeEvents()[scopes:]; !sameStrings(after, published) {
		t.Fatalf("the retries reached the scopes: %v became %v", published, after)
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("the retries sent session events %v; want none", got)
	}
}

// Only the held lifetime's exit clears "app held", and it moves nothing. An exit that is
// stale, or whose commit fails, clears nothing.
func TestLiveState_TheHoldersExitClearsTheAppHeld(t *testing.T) {
	b := newLiveBed(t)
	b.mustBeAdmitted(lifeA)
	g1, _ := b.resolved("after A's admission")
	gen := b.file(lifeA).Generation

	if a := b.exitAs(lifeA, gen+1, testServedArchive); a.status != http.StatusConflict {
		t.Fatalf("a stale exit: %d %s; want 409", a.status, a.code)
	}
	b.at("after a stale exit", g1, true)
	restore := b.failSessionWrites()
	if a := b.exitAs(lifeA, gen, testServedArchive); a.status != http.StatusServiceUnavailable {
		t.Fatalf("an exit whose commit fails: %d %s; want 503", a.status, a.code)
	}
	restore()
	b.at("after a failed exit", g1, true)
	if a := b.exitAs(lifeA, gen, testServedArchive); a.status != http.StatusOK {
		t.Fatalf("A's exit: %d %s; want 200", a.status, a.code)
	}
	b.at("after A's exit", g1, false)
}

// A late exit of a replaced app leaves the new holder held and moves nothing (codex-410).
// With its session empty, B's admission replaced it and A's exit is recorded (200); with a
// contact in it, B is admitted awaiting recovery and A's exit is refused (409). Each
// baseline is taken before B's admission, so B's own move is proved too, and not inherited
// from A's "app held" (codex-412).
func TestLiveState_ALateExitOfAReplacedAppClearsNothing(t *testing.T) {
	// B reads itself current as the desktop does: held, and its scopes not stopped
	// (appAdmission.read); whom the admission holds alone would miss stopped scopes
	// (codex-413).
	stillCurrent := func(t *testing.T, b *liveBed) {
		t.Helper()
		if st := b.readAdmission(t, b.c, lifeB); !st.Current {
			t.Fatalf("after A's late exit B does not read itself current (%+v); want current", st)
		}
	}
	t.Run("its session empty", func(t *testing.T) {
		b := newLiveBed(t)
		b.mustBeAdmitted(lifeA)
		g1, _ := b.resolved("after A's admission")
		b.mustBeAdmitted(lifeB)
		b.at("after B replaced A", g1+1, true)
		if a := b.exitAs(lifeA, b.file(lifeA).Generation, testServedArchive); a.status != http.StatusOK || !b.exitRecorded(lifeA) {
			t.Fatalf("A's late exit: %d %s, recorded %v; want 200 and recorded", a.status, a.code, b.exitRecorded(lifeA))
		}
		b.at("after A's late exit", g1+1, true)
		stillCurrent(t, b)
	})
	t.Run("a contact in its session", func(t *testing.T) {
		b := newLiveBed(t)
		b.mustBeAdmitted(lifeA)
		b.contact(b.view(lifeA).Session.ID)
		g1, _ := b.resolved("before B's admission")
		sent := b.sessionEvents()
		b.mustBeAdmitted(lifeB)
		if v := b.view(lifeB); v.State != sessionStateRecoveryPending {
			t.Fatalf("B reads the session as %q; want %q", v.State, sessionStateRecoveryPending)
		}
		b.at("after B's admission", g1+1, true)
		if got := sent(); len(got) != 0 {
			t.Fatalf("B's admission, awaiting recovery, sent session events %v; want none", got)
		}
		a := b.exitAs(lifeA, b.file(lifeA).Generation, testServedArchive)
		if a.status != http.StatusConflict || a.code != operatingSessionExitNotCurrent || b.exitRecorded(lifeA) {
			t.Fatalf("A's late exit: %d %s, recorded %v; want 409 %s, not recorded", a.status, a.code, b.exitRecorded(lifeA), operatingSessionExitNotCurrent)
		}
		b.at("after A's refused late exit", g1+1, true)
		stillCurrent(t, b)
	})
}

// An archive switch that fails after its close reopens the session for the holder, with
// its event as before, and moves nothing (codex-411).
func TestLiveState_AFailedSwitchReopensWithItsEventAndMovesNothing(t *testing.T) {
	b := newLiveBed(t)
	b.mustBeAdmitted(lifeA)
	g1, _ := b.resolved("after A's admission")
	sent := b.sessionEvents()
	if err := b.switchClose(); err != nil {
		t.Fatal(err)
	}
	b.switchFailed()
	if n := b.count(heldOpenQuery, lifeA); n != 1 {
		t.Fatalf("after the failed switch %d open sessions are held by A; want 1", n)
	}
	if got := sent(); len(got) != 2 {
		t.Fatalf("the close and the reopen sent session events %v; want two", got)
	}
	b.at("after the failed switch", g1, true)
}
