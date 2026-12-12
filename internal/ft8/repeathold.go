package ft8

import (
	"context"
	stderrors "errors"
	"fmt"
	"slices"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/logging"
	"github.com/ColonelBlimp/station-manager/internal/utils"
)

// Same-band/profile repeat hold (operator ruling 2026-09-13, W-0019).
//
// The Africa FT4 DX Contest (2026-09-12) had the Call-CQ run work ZS6BOS twice
// on 20 m and twice on 40 m an hour apart: the run had no view of the logbook
// (internal/ft8 must not import storage), and ADR 0059's "no completed-call
// suppression" covered only the same session's memory. Ruling: surface a
// same-band/profile repeat in the ladder; never auto-skip and never auto-answer
// it. The run HOLDS before TX to that station, marks it as already worked, and
// the operator chooses Answer anyway (the pick intent) or Next. A failed or
// unknown lookup must not block operation — it is answered as usual.
//
// Shape, so nobody re-derives it: the hold blocks answering THAT station only.
// The run otherwise carries on — a CQ run keeps calling, an auto-work run keeps
// listening, and other callers are worked as usual (pickAnswererLocked skips
// the held station and looks at the next candidate). One hold at a time: a
// second repeat heard while one is held is skipped this slot and gets its own
// hold once the first resolves. A hold ends on Answer anyway, on Ignore, when a
// contact commits (the operator's attention has moved on), when the station stops
// calling past cqAnswererStaleAfter, or when the run ends.
//
// Ignore (W-0029 part 9; ADR 0100 §7). Until part 9 Ignore was Next, and named
// nothing: the held station was declined for the rest of the run, whatever the
// session held (inbox item 2: JE1TRF, last worked months before, skipped six times
// as declined). Now an Ignore names the run and the hold it was pressed on, and the
// daemon decides from the session the Session panel shows. A station the session
// holds a qualifying contact with is declined, as before. Any other is let back: it
// is not held on its next call in this run (a bypass). The first hold is
// unchanged: it still asks the whole logbook.

// WorkedBeforeFunc answers "worked this call on this band and ADIF mode/submode
// in this logbook?" — the contest-dupe question the SPA already asks. Injected
// by cmd/smd (the storage read lives on the other side of the package boundary);
// nil = no view of the logbook, nothing is ever held.
type WorkedBeforeFunc func(ctx context.Context, logbookID int64, call, band, mode, submode string) (bool, error)

// repeatLookupBudget bounds the lookup, which runs under s.mu inside a slot
// evaluation: a local SQLite read answers in milliseconds, and past this the
// answer is treated as unknown (answer as usual) rather than delaying the slot.
// An implementation bound, not an operator threshold.
const repeatLookupBudget = 500 * time.Millisecond

// HeldReasonWorkedBefore is the one hold reason today; a stable code the SPA renders.
const HeldReasonWorkedBefore = "worked_before"

// HeldRepeat rides the ft8-qso frame while a station is held: who, what they
// sent, and the axis the repeat was found on, so the operator can decide.
type HeldRepeat struct {
	Call    string `json:"call"`
	Grid    string `json:"grid,omitempty"`
	Snr     int    `json:"snr"`
	Band    string `json:"band"`
	Mode    string `json:"mode"`
	Submode string `json:"submode,omitempty"`
	Reason  string `json:"reason"`
	// HoldID names this hold (W-0029 part 9): an Ignore must name it. Never
	// reused in the daemon's life, so the same station held twice is two holds.
	HoldID int64 `json:"hold_id"`
}

// SessionQsoFunc (W-0029 part 9) answers whether the operating session that
// lifetime holds is open and holds a qualifying QSO with call on band, ADIF mode
// and submode. lifetime is the app lifetime that operates FT8 ("" for none): the
// session its Session panel shows (codex-334).
type SessionQsoFunc func(ctx context.Context, lifetime, call, band, mode, submode string) (bool, error)

// sessionRead is the sequencer's view of the session read: the service supplies the
// operating lifetime (SetSessionQso).
type sessionRead func(ctx context.Context, call, band, mode, submode string) (bool, error)

// HoldIgnore is an Ignore: the run and the hold it was pressed on.
type HoldIgnore struct {
	RunID   string
	HoldID  int64
	Call    string
	Band    string
	Mode    string
	Submode string
}

// IgnoreOutcome is what an Ignore did.
type IgnoreOutcome string

const (
	IgnoreBypassed IgnoreOutcome = "bypassed"
	IgnoreDeclined IgnoreOutcome = "declined"
)

// ErrHoldStale refuses an Ignore that does not name the hold standing.
var ErrHoldStale = stderrors.New("ft8: the hold named is not the one standing")

// The basis of a verdict, as logged.
const (
	basisInSession    = "in_session"
	basisNotInSession = "not_in_session"
	basisLookupFailed = "lookup_failed"
)

// IgnoreHold is the operator's Ignore on the hold named. It is applied only while
// that run is live and that hold still stands for that station, on that band and
// ADIF mode and submode; anything else is ErrHoldStale and decides nothing, and
// changes nothing. The hold named is matched first. Only then is the moment read
// from clock, with the lock held, so an Ignore that waited behind a slot is judged
// when it is decided (codex-335). If the hold named is past its bound then, it no
// longer stands, though no slot has run its expiry yet (codex-334): it goes here,
// as the next slot would let it go, and the Ignore is refused. A stale Ignore never
// lets another, overdue hold go: that is its slot's (codex-335). The verdict is the
// session's: a qualifying contact declines the station for the rest of the run, as
// before; none lets it back (a bypass), and so does a lookup that fails (ruled
// 2026-12-09: a lookup never blocks operation). Either way the hold ends, published
// under the lock (invariant 3). Ignore never touches a contact.
func (s *Sequencer) IgnoreHold(req HoldIgnore, clock func() time.Time) (IgnoreOutcome, error) {
	s.mu.Lock() // first statement — the publishes below stay under the lock (invariant 3)
	h := s.repeatHold
	named := s.runID != "" && req.RunID == s.runID && h != nil && req.HoldID == h.HoldID &&
		req.Call == h.Call && req.Band == h.Band && req.Mode == h.Mode && req.Submode == h.Submode
	if named {
		s.expireRepeatHoldLocked(clock())
		named = s.repeatHold == h
	}
	if !named {
		s.mu.Unlock()
		s.log.InfoWith().Str("call", req.Call).Str("run_id", req.RunID).Int64("hold_id", req.HoldID).
			Msg("ft8 seq: Ignore refused — it names a hold that is not the one standing")
		return "", ErrHoldStale
	}
	inSession, basis, err := s.sessionHoldsLocked(h.Call, h.Band, h.Mode, h.Submode)
	outcome := IgnoreBypassed
	if inSession {
		outcome = IgnoreDeclined
		s.declineRepeatLocked()
	} else {
		s.repeatHold = nil
		b := repeatBypass{hold: h.HeldRepeat, runID: s.runID}
		if i := s.bypassIndexLocked(h.Call); i >= 0 {
			s.repeatBypass[i] = b
		} else {
			s.repeatBypass = append(s.repeatBypass, b)
		}
	}
	evt := s.log.InfoWith()
	if err != nil {
		evt = s.log.WarnWith().Err(err)
	}
	evt.Str("call", h.Call).Str("band", h.Band).Str("mode", h.Mode).Str("submode", h.Submode).
		Str("run_id", s.runID).Int64("hold_id", h.HoldID).
		Str("outcome", string(outcome)).Str("basis", basis).
		Msg("ft8 seq: Ignore decided")
	s.publish(s.statusLocked())
	s.mu.Unlock()
	return outcome, nil
}

// sessionHoldsLocked asks the injected session read whether the open session holds
// a qualifying contact. An unknown answer (no seam, error, timeout) is false with
// basisLookupFailed: a lookup never blocks operation. Runs under s.mu inside the
// same budget as the worked-before read. Caller holds s.mu.
func (s *Sequencer) sessionHoldsLocked(call, band, mode, submode string) (bool, string, error) {
	if s.sessionQso == nil {
		return false, basisLookupFailed, stderrors.New("no session read")
	}
	ctx, cancel := context.WithTimeout(context.Background(), repeatLookupBudget)
	defer cancel()
	in, err := s.sessionQso(ctx, call, band, mode, submode)
	switch {
	case err != nil:
		return false, basisLookupFailed, err
	case in:
		return true, basisInSession, nil
	default:
		return false, basisNotInSession, nil
	}
}

// bypassStandsLocked is the recheck of a bypass when its station would win the
// run's pick (B2). It is made when that station is the run's winner: under
// auto_strongest after every candidate of the slot has been read, under auto_first
// at the first caller that can be answered, and never for a station another caller
// beats, so a scan another caller wins decides nothing (codex-334). True: answer
// the station as any caller, without a hold. False: the session now holds a
// qualifying contact with it on band (logged since by any path, or brought back
// into scope by Continue), which voids the bypass: the station is a repeat on band.
// A station whose bypass is already gone is reported as void too, though within one
// scan winsLocked meets a call voided earlier in it as a repeat first (codex-338).
// Caller holds s.mu.
func (s *Sequencer) bypassStandsLocked(call, band string) bool {
	i := s.bypassIndexLocked(call)
	if i < 0 {
		return false
	}
	in, basis, err := s.sessionHoldsLocked(call, band, s.profile.AdifMode, s.profile.AdifSubmode)
	if !in {
		s.repeatBypass[i].recheck = basis
		if err != nil {
			s.repeatBypass[i].logTo(s.log.WarnWith().Err(err)).
				Msg("ft8 seq: bypass recheck failed; the bypass stands")
		}
		return true
	}
	b := s.repeatBypass[i]
	s.repeatBypass = slices.Delete(s.repeatBypass, i, i+1)
	b.logTo(s.log.InfoWith()).Str("basis", basis).
		Msg("ft8 seq: bypass voided — the session now holds a contact with the station")
	return false
}

// spendBypassLocked is the commit of a run's pick: if the station had a bypass, it
// is spent now, whether or not the contact completes (B4), and the contact is an
// explicit repeat (P5). Reports whether it had one. Caller holds s.mu.
func (s *Sequencer) spendBypassLocked(call string) bool {
	i := s.bypassIndexLocked(call)
	if i < 0 {
		return false
	}
	b := s.repeatBypass[i]
	s.repeatBypass = slices.Delete(s.repeatBypass, i, i+1)
	b.logTo(s.log.InfoWith()).Str("basis", b.recheck).
		Msg("ft8 seq: bypass used — answering the station Ignore let back, as an explicit repeat")
	return true
}

// repeatBypass is a station Ignore let back in this run (run state, cleared with
// the declined list): the hold the Ignore was pressed on and the run it stood in,
// so each line about the bypass names them (D; codex-334). recheck is the basis of
// its latest recheck, for the log.
type repeatBypass struct {
	hold    HeldRepeat
	runID   string
	recheck string
}

// logTo names the bypass on a log line: the call, the hold's axis, its run and the
// hold the Ignore was pressed on.
func (b repeatBypass) logTo(evt logging.LogEvent) logging.LogEvent {
	return evt.Str("call", b.hold.Call).Str("band", b.hold.Band).Str("mode", b.hold.Mode).
		Str("submode", b.hold.Submode).Str("run_id", b.runID).Int64("hold_id", b.hold.HoldID)
}

// bypassIndexLocked is call's place among the bypasses, -1 when it has none.
// Caller holds s.mu.
func (s *Sequencer) bypassIndexLocked(call string) int {
	return slices.IndexFunc(s.repeatBypass, func(b repeatBypass) bool { return b.hold.Call == call })
}

// repeatHold is the sequencer's live hold (mu-guarded).
type repeatHold struct {
	HeldRepeat
	period    string // the slot parity the station was heard in — the commit needs it
	lastHeard time.Time
}

// dialBand is the band a contact on the dial would be logged on: the axis of the
// repeat lookups.
func dialBand(dialMHz float64) string {
	return utils.FrequencyToBand(fmt.Sprintf("%.6f", dialMHz))
}

// isWorkedRepeatLocked asks the seam whether c is a same-band/profile repeat on
// the logbook the next contact would log to. Unknown (no seam, no band, error,
// timeout) is false: never block operation on a lookup. Caller holds s.mu.
func (s *Sequencer) isWorkedRepeatLocked(call, band string) bool {
	if s.workedBefore == nil || band == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), repeatLookupBudget)
	defer cancel()
	worked, err := s.workedBefore(ctx, s.pendingLogbookID, call, band, s.profile.AdifMode, s.profile.AdifSubmode)
	if err != nil {
		s.log.WarnWith().Err(err).Str("call", call).
			Msg("ft8 seq: worked-before lookup failed; answering as usual")
		return false
	}
	return worked
}

// holdRepeatLocked opens the hold on c (no transmission to them) and publishes
// the frame that announces it, under the lock (invariant 3). Caller holds s.mu.
func (s *Sequencer) holdRepeatLocked(c *CallerExchange, band, period string, now time.Time) {
	s.holdSeq++
	s.repeatHold = &repeatHold{
		HeldRepeat: HeldRepeat{
			Call: c.TheirCall, Grid: c.TheirGrid, Snr: c.SendSnr,
			Band: band, Mode: s.profile.AdifMode, Submode: s.profile.AdifSubmode,
			Reason: HeldReasonWorkedBefore,
			HoldID: s.holdSeq,
		},
		period:    period,
		lastHeard: now,
	}
	s.log.InfoWith().Str("call", c.TheirCall).Str("band", band).
		Str("mode", s.profile.AdifMode).Str("submode", s.profile.AdifSubmode).
		Str("run_id", s.runID).Int64("hold_id", s.holdSeq).
		Msg("ft8 seq: holding a repeat — already worked on this band and mode; awaiting Answer anyway or Ignore")
	s.publish(s.statusLocked())
}

// expireRepeatHoldLocked drops a hold whose station has not been heard past the
// answerer staleness bound — the same bound the pick list uses, so the two
// cannot drift. Publishes when it changes anything. Caller holds s.mu.
func (s *Sequencer) expireRepeatHoldLocked(now time.Time) {
	h := s.repeatHold
	if h == nil || now.Sub(h.lastHeard) <= cqAnswererStaleAfter {
		return
	}
	s.repeatHold = nil
	s.log.InfoWith().Str("call", h.Call).
		Msg("ft8 seq: releasing the repeat hold — station unheard past the staleness bound")
	s.publish(s.statusLocked())
}

// declineRepeatLocked is an Ignore of a station the session holds a contact with:
// it is excluded from selection for the rest of the run. Caller holds s.mu; the
// caller logs the verdict and publishes.
func (s *Sequencer) declineRepeatLocked() {
	h := s.repeatHold
	s.repeatHold = nil
	if h != nil && !slices.Contains(s.declinedRepeats, h.Call) {
		s.declinedRepeats = append(s.declinedRepeats, h.Call)
	}
}

// resetRepeatStateLocked forgets the hold, the declined list and the bypasses — a
// run ended or a fresh one started (B5). The hold counter is not reset: a hold's
// identity is never reused. Caller holds s.mu.
func (s *Sequencer) resetRepeatStateLocked() {
	for _, b := range s.repeatBypass {
		b.logTo(s.log.InfoWith()).Msg("ft8 seq: bypass ended with its run")
	}
	s.repeatHold = nil
	s.declinedRepeats = nil
	s.repeatBypass = nil
}

// heldStatusLocked is the frame's view of the hold. Caller holds s.mu.
func (s *Sequencer) heldStatusLocked() *HeldRepeat {
	if s.repeatHold == nil {
		return nil
	}
	h := s.repeatHold.HeldRepeat
	return &h
}
