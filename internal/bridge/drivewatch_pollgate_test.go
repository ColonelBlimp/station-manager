package bridge

import (
	"testing"
	"time"
)

// W-0032 — THE ARM GATE COUNTS A METER-POLL ANSWER (operator ruling 2026-12-14,
// way A). The rig pushes RM0 on change, so a receive slot whose reading holds
// steady can push nothing at all. The station's log holds three transmissions
// left unwatched after a slot with no push (2026-08-08, 2026-09-15, 2026-12-12),
// each with output while keyed; that the poll answered in those slots is
// inferred, not logged (W-0032). An answer to a meter read since the previous
// transmission ended is evidence that the meter answers, and it counts for the
// arming decision ONLY: the silence and gap measurement stays pushed-stream only
// (P4, meterpoll_test.go).
//
// An answer counts only when observed while an FT8 capture is live (codex-348);
// which capture's poll it answers cannot be known. So every test here that
// models the poll answering marks the capture live first. The test services run no pipeline, so no poll
// is actually written.

// rxPollAnswers feeds the ADR 0064 poll's answers with FT8 TX inactive, as they
// arrive in receive. Both read zero, the reading of an idle transmitter, on
// purpose: the answer is the evidence, whatever value it carries.
func rxPollAnswers(t *testing.T, s *Service) {
	t.Helper()
	for i := 0; i < 4; i++ {
		s.observeMeter(meterFrame(t, "RM4000000"))
		s.observeMeter(meterFrame(t, "RM5000000"))
	}
}

// driveWatchOf returns the drive_watch field of the nth transmission's meters
// record (0-based), failing if that record is missing.
func driveWatchOf(t *testing.T, buf *syncBuf, nth int) string {
	t.Helper()
	meters := matching(t, buf, metersMsg)
	if len(meters) <= nth {
		t.Fatalf("meters records = %d, want at least %d", len(meters), nth+1)
	}
	dw, _ := meters[nth]["drive_watch"].(string)
	return dw
}

// PG1 (AC1, AC2) — the transmission after a receive slot with no push is watched
// when the poll answered in that slot, and not when nothing answered. The second
// row is the discriminator: an implementation that simply always arms would pass
// the first row alone.
func TestDriveWatch_PollAnswerSinceLastTxArmsTheWatch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		polls    bool
		want     string
		wantDark int
	}{
		{"poll answered, nothing pushed", true, driveWatchArmed, 0},
		{"nothing answered, nothing pushed", false, driveWatchNoMeter, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, fake, buf := newDriveWatchService(t)
			shortDriveSilence(s)
			t.Cleanup(answerTxStatusQueries(s, fake))
			s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live

			slot(t, s, "MS0", true) // watched: pushes flowed in receive
			if tc.polls {
				rxPollAnswers(t, s)
			}
			slot(t, s, "", false) // no receive-time push before this transmission

			if dw := driveWatchOf(t, buf, 1); dw != tc.want {
				t.Errorf("second transmission drive_watch = %q, want %q", dw, tc.want)
			}
			if n := len(matching(t, buf, wentDarkMsg)); n != tc.wantDark {
				t.Errorf("went-dark records = %d, want %d", n, tc.wantDark)
			}
		})
	}
}

// PG2 (AC4) — an answer that arrives while the previous transmission is still
// running does not arm the next one. Only evidence from after a transmission's
// end counts, the same scope the pushed-stream evidence has.
func TestDriveWatch_PollAnswerWhileKeyedDoesNotArmTheNext(t *testing.T) {
	s, fake, buf := newDriveWatchService(t)
	shortDriveSilence(s)
	t.Cleanup(answerTxStatusQueries(s, fake))
	s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live

	s.observeMeter(meterFrame(t, "MS0"))
	rxMeterFlowing(t, s)
	keyedTestSlot(t, s)
	s.observeMeter(meterFrame(t, "RM4010000")) // the poll answering mid-transmission
	s.observeMeter(meterFrame(t, "RM5106000"))
	s.finishFt8Tx()

	slot(t, s, "", false) // nothing answered or pushed since the end

	if dw := driveWatchOf(t, buf, 1); dw != driveWatchNoMeter {
		t.Errorf("second transmission drive_watch = %q, want %q — an answer from the "+
			"previous transmission must not count for this one", dw, driveWatchNoMeter)
	}
}

// PG3 (AC3) — THE FAULT THIS EXISTS FOR. A quiet receive slot (the poll answers,
// nothing is pushed), then a transmission whose drive is dead: nothing is pushed
// and the poll measures zero. Before W-0032 that transmission was not watched and
// no alarm could be raised; it must raise the drive alarm while keyed.
func TestDriveAlarm_CollapseAfterQuietReceiveSlotAlarms(t *testing.T) {
	s, fake := newCommandTestService(t)
	shortDriveSilence(s)
	t.Cleanup(answerTxStatusQueries(s, fake))
	s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live
	w := watchEvents(t, s)

	s.observeMeter(meterFrame(t, "MS0"))
	rxMeterFlowing(t, s)
	keyedTestSlot(t, s)
	s.finishFt8Tx() // a watched transmission

	rxPollAnswers(t, s) // the quiet receive slot
	keyedTestSlot(t, s)
	s.observeMeter(meterFrame(t, "RM5000000")) // dead drive: the poll reads zero
	s.observeMeter(meterFrame(t, "RM4000000"))

	waitFor(t, func() bool { return w.count(EventDriveAlarm) > 0 },
		"no drive alarm for a dead drive after a quiet receive slot — the poll "+
			"answered in that slot, so the meter was known to answer")
	if wroteUnkey(fake) {
		t.Fatal("tx_off written before the alarm — it must arrive while the rig is keyed")
	}
}

// PG6 (AC1's confusable outcome, codex-346) — PG3's healthy twin. After the same
// quiet receive slot the transmission's PO holds flat, so nothing is pushed
// while keyed, but the poll measures output. The watch armed at key-down must
// hand over to the second witness (`poll_output`, at debug) and raise no alarm:
// arming these transmissions must not turn a flat healthy envelope into a false
// alarm. The poll-witness record proves the silence timer fired and was withheld,
// so the test reaches the branch it names.
func TestDriveWatch_QuietSlotThenFlatHealthyOutputDoesNotAlarm(t *testing.T) {
	s, fake, buf := newDriveWatchService(t)
	silence := shortDriveSilence(s)
	t.Cleanup(answerTxStatusQueries(s, fake))
	s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live
	w := watchEvents(t, s)

	slot(t, s, "MS0", true) // a watched transmission
	rxPollAnswers(t, s)     // the quiet receive slot
	keyedTestSlot(t, s)
	feedMeterFor(t, s, "RM5105", 4*silence) // flat PO: the poll reads output, nothing pushed

	if n := w.count(EventDriveAlarm); n != 0 {
		t.Fatalf("drive alarms = %d, want 0 — the poll measured output throughout", n)
	}
	got := matching(t, buf, pollWitnessMsg)
	if len(got) != 1 {
		t.Fatalf("poll-witness records = %d, want 1 — the silence timer must have fired "+
			"and been withheld by the measured output", len(got))
	}
	if from, _ := got[0]["from"].(string); from != driveWatchArmed {
		t.Errorf("from = %q, want %q — the watch was armed at key-down", from, driveWatchArmed)
	}
	if n := len(matching(t, buf, wentDarkMsg)); n != 0 {
		t.Errorf("went-dark records = %d, want 0", n)
	}
}

// PG5 (codex dfef8211 P2) — an answer counts only while the answers are not
// known to be missing. After one answer in receive, the poll's own loss notice
// (meterAnswerStaleAfter written polls unanswered) withdraws it: arming on it
// would let a healthy transmission whose flat PO pushes nothing alarm as a dead
// transmitter. The other two rows are the boundaries: fewer unanswered polls
// than the notice's window still arm (an over-strict gate that any poll in
// flight closes would fail it), and a later answer restores the evidence.
func TestDriveWatch_PollAnswersMissingWithdrawPollEvidence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		unanswered int
		answerLast bool
		want       string
		wantNotice int
	}{
		{"answers missing since the answer", meterAnswerStaleAfter, false, driveWatchNoMeter, 1},
		{"fewer unanswered polls than the window", meterAnswerStaleAfter - 1, false, driveWatchArmed, 0},
		{"answers missing, then an answer", meterAnswerStaleAfter, true, driveWatchArmed, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, fake, buf := newDriveWatchService(t)
			shortDriveSilence(s)
			t.Cleanup(answerTxStatusQueries(s, fake))
			s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live

			slot(t, s, "MS0", true) // watched: pushes flowed in receive
			answerPoll(t, s, "RM4000000")
			answerPoll(t, s, "RM5000000")
			for i := 0; i < tc.unanswered; i++ {
				meterPollTick(s)
			}
			if n := len(matching(t, buf, "answers missing")); n != tc.wantNotice {
				t.Fatalf("fixture: loss notices = %d, want %d", n, tc.wantNotice)
			}
			if tc.answerLast {
				answerPoll(t, s, "RM5000000")
			}
			slot(t, s, "", false) // nothing pushed in receive

			if dw := driveWatchOf(t, buf, 1); dw != tc.want {
				t.Errorf("second transmission drive_watch = %q, want %q", dw, tc.want)
			}
		})
	}
}

// PG8 (codex-346/347; operator ruling 2026-12-14, "keep one rule") — a watch armed
// by poll answers alone follows the same alarm rule as any other: with nothing
// pushed and no PO reading above zero while keyed, it alarms, whether PO reads
// zero (PG3) or does not answer at all. ALC answers keep arriving here and must
// not stand in for a PO reading: they say nothing about RF output.
func TestDriveAlarm_MissingKeyedPoAfterQuietSlotAlarms(t *testing.T) {
	s, fake := newCommandTestService(t)
	silence := shortDriveSilence(s)
	t.Cleanup(answerTxStatusQueries(s, fake))
	s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live
	w := watchEvents(t, s)

	s.observeMeter(meterFrame(t, "MS0"))
	rxMeterFlowing(t, s)
	keyedTestSlot(t, s)
	s.finishFt8Tx() // a watched transmission

	rxPollAnswers(t, s) // the quiet receive slot
	keyedTestSlot(t, s)
	// ALC answers keep arriving UNTIL the alarm does, so it must be raised while
	// they flow. Waiting after a fixed feed would let an implementation that took
	// them as output pass, alarming only once they stopped.
	deadline := time.Now().Add(20 * silence)
	for w.count(EventDriveAlarm) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no drive alarm with PO unanswered while keyed — the operator ruled one " +
				"rule for every watched transmission, and ALC answers are not a reading of output")
		}
		s.observeMeter(meterFrame(t, "RM4010000")) // ALC answers; PO never answers
		time.Sleep(silence / 10)
	}
}

// PG7 (codex-347 P2) — the answer that ends a loss counts from the moment it is
// OBSERVED. The read loop observes a frame and publishes it under two separate
// acquisitions of the lock (pipeline.go), and the key can land between them.
// Row 1 keys in exactly that gap: the answer is observed, never published. The
// other rows are guards on what the move must keep: a later loss still
// withdraws the recovered evidence, and an SWR reading (which no poll asks for)
// does not end a loss.
func TestDriveWatch_RecoveringAnswerCountsFromItsObservation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		after      func(t *testing.T, s *Service)
		want       string
		wantNotice int
	}{
		{"recovering answer observed, key before it is published", func(t *testing.T, s *Service) {
			s.observeMeter(meterFrame(t, "RM5000000"))
		}, driveWatchArmed, 1},
		{"recovered, then answers missing again", func(t *testing.T, s *Service) {
			answerPoll(t, s, "RM5000000")
			for i := 0; i < meterAnswerStaleAfter; i++ {
				meterPollTick(s)
			}
		}, driveWatchNoMeter, 2},
		{"an SWR reading during the loss", func(t *testing.T, s *Service) {
			st := meterFrame(t, "RM6000000")
			if st["SWR"] == "" {
				t.Fatal("fixture: RM6 did not decode as an SWR reading")
			}
			s.observeMeter(st)
			s.publishMeterAnswers(st)
		}, driveWatchNoMeter, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, fake, buf := newDriveWatchService(t)
			shortDriveSilence(s)
			t.Cleanup(answerTxStatusQueries(s, fake))
			s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live

			slot(t, s, "MS0", true) // watched: pushes flowed in receive
			answerPoll(t, s, "RM4000000")
			for i := 0; i < meterAnswerStaleAfter; i++ {
				meterPollTick(s) // the loss notice fires
			}
			tc.after(t, s)
			if n := len(matching(t, buf, "answers missing")); n != tc.wantNotice {
				t.Fatalf("fixture: loss notices = %d, want %d", n, tc.wantNotice)
			}
			slot(t, s, "", false) // nothing pushed in receive

			if dw := driveWatchOf(t, buf, 1); dw != tc.want {
				t.Errorf("second transmission drive_watch = %q, want %q", dw, tc.want)
			}
		})
	}
}

// PG9 (commit review P2 on 64a5bef5) — a capture restart discards the poll
// evidence, as it discards the loss window (SetFt8CaptureLive). An answer counts
// only when observed in the live capture, so one observed before the restart does
// not count after it.
// Before, the restart cleared the loss but kept the answer, and an answer the
// bridge had already written off counted again. Row 1 is that finding; row 2 is
// the same scope without a loss; row 3 is the guard: a fresh answer after the
// restart still arms. Row 4 (codex-348): the answer to a poll in flight when
// capture stopped, decoded while it is stopped, counts for no session.
func TestDriveWatch_CaptureRestartDiscardsPollEvidence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		loss       bool
		gapAnswer  bool
		freshAfter bool
		want       string
	}{
		{"answers missing, then capture restarted", true, false, false, driveWatchNoMeter},
		{"capture restarted, no answer since", false, false, false, driveWatchNoMeter},
		{"capture restarted, then an answer", true, false, true, driveWatchArmed},
		{"an answer while capture is stopped", false, true, false, driveWatchNoMeter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, fake, buf := newDriveWatchService(t)
			shortDriveSilence(s)
			t.Cleanup(answerTxStatusQueries(s, fake))
			s.SetFt8CaptureLive(true)

			slot(t, s, "MS0", true) // watched: pushes flowed in receive
			answerPoll(t, s, "RM5000000")
			if tc.loss {
				for i := 0; i < meterAnswerStaleAfter; i++ {
					meterPollTick(s)
				}
				if n := len(matching(t, buf, "answers missing")); n != 1 {
					t.Fatalf("fixture: loss notices = %d, want 1", n)
				}
			}
			s.SetFt8CaptureLive(false) // capture released
			if tc.gapAnswer {
				answerPoll(t, s, "RM5105000") // a valid PO answer, decoded with capture stopped
			}
			s.SetFt8CaptureLive(true) // and acquired again
			if tc.freshAfter {
				answerPoll(t, s, "RM4000000")
			}
			slot(t, s, "", false) // nothing pushed in receive

			if dw := driveWatchOf(t, buf, 1); dw != tc.want {
				t.Errorf("second transmission drive_watch = %q, want %q", dw, tc.want)
			}
		})
	}
}

// PG4 — a reconnect discards the poll evidence, as it discards the pushed-stream
// evidence (resetMeterObservation): answers from before it may have come from a
// different rig, and say nothing about the instrument the new pipeline talks to.
func TestDriveWatch_ReconnectDiscardsPollEvidence(t *testing.T) {
	s, fake, buf := newDriveWatchService(t)
	shortDriveSilence(s)
	t.Cleanup(answerTxStatusQueries(s, fake))
	s.SetFt8CaptureLive(true) // the poll runs: an FT8 capture is live

	slot(t, s, "MS0", true)
	rxPollAnswers(t, s)
	s.resetMeterObservation()
	s.observeMeter(meterFrame(t, "MS0")) // the new pipeline's READ burst answers MS

	slot(t, s, "", false)

	if dw := driveWatchOf(t, buf, 1); dw != driveWatchNoMeter {
		t.Errorf("second transmission drive_watch = %q, want %q — poll answers from "+
			"before the reconnect must not count", dw, driveWatchNoMeter)
	}
}
