package main

import (
	"context"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/ft8"
)

/*
   W-0029 part 9: an FT8 Ignore's verdict is read from the open session's
   contacts (OperatingSessionHoldsQsoWithContext, wired into the FT8 service as
   its session read). The run asks on its own axis: the band of its dial and the
   profile's ADIF mode and submode. So a contact the real FT8 completion sink
   logs must be found on exactly that axis, FT8 and FT4 alike, or every Ignore
   would let a station back that the session already holds.
*/

func TestFt8Ignore_TheSessionReadFindsWhatTheFt8LoggerStored(t *testing.T) {
	b, _ := newExitFt8Bed(t)
	ctx := context.Background()
	for _, c := range []struct {
		call, mode string
		dial       float64
	}{
		{"JE1TRF", "FT8", 28.074},
		{"K1ABC", "FT4", 28.180},
	} {
		b.d.ft8QsoLogger()(ctx, ft8.CompletedQso{Mode: c.mode, LogbookID: 1, TheirCall: c.call,
			HasOurReport: true, OurReport: -10, HasTheirReport: true, TheirReport: -12,
			StartedAt: time.Now().UTC().Add(-time.Minute), DialFreqMHz: c.dial})
	}
	b.d.drainFt8Completions()

	for _, c := range []struct {
		call string
		p    ft8.Profile
		want bool
	}{
		{"JE1TRF", ft8.ProfileFT8, true},
		{"K1ABC", ft8.ProfileFT4, true},
		{"JE1TRF", ft8.ProfileFT4, false},
		{"K1ABC", ft8.ProfileFT8, false},
	} {
		got, err := b.d.db.OperatingSessionHoldsQsoWithContext(ctx, orderLifeA, c.call, "10m", c.p.AdifMode, c.p.AdifSubmode)
		if err != nil {
			t.Fatalf("read %s on %s: %v", c.call, c.p.Name, err)
		}
		if got != c.want {
			t.Errorf("the session holds %s on 10m %s/%s = %v; want %v", c.call, c.p.AdifMode, c.p.AdifSubmode, got, c.want)
		}
	}
}
