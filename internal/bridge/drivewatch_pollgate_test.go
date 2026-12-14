package bridge

import "testing"

// W-0032 — THE ARM GATE COUNTS A METER-POLL ANSWER (operator ruling 2026-12-14,
// way A). The rig pushes RM0 on change, so a receive slot whose reading holds
// steady can push nothing at all; the station's log holds three transmissions
// left unwatched that way (2026-08-08, 2026-09-15, 2026-12-12), each with normal
// output, while the ADR 0064 poll went on answering. An answer to a meter read
// since the previous transmission ended is evidence that the meter answers, and
// it counts for the arming decision ONLY: the silence and gap measurement stays
// pushed-stream only (P4, meterpoll_test.go).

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

// PG4 — a reconnect discards the poll evidence, as it discards the pushed-stream
// evidence (resetMeterObservation): answers from before it may have come from a
// different rig, and say nothing about the instrument the new pipeline talks to.
func TestDriveWatch_ReconnectDiscardsPollEvidence(t *testing.T) {
	s, fake, buf := newDriveWatchService(t)
	shortDriveSilence(s)
	t.Cleanup(answerTxStatusQueries(s, fake))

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
