package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ColonelBlimp/station-manager/internal/types"
)

// Session exports and emails report exactly what they delivered (ADR 0095;
// W-0021 "alpha.4 hold: fix design", revision 3). In B2-10 a four-row Session
// downloaded a one-record file under a success toast: the daemon skipped the
// three it could not find with only a log line. Every response now says what
// was requested (distinct UUIDs), delivered and omitted; all-missing stays
// no_qsos with no file, backup or mail. Covered independently of any archive
// switch: a row can stop resolving for other reasons too.

func uuidsBody(uuids ...string) string {
	return `["` + strings.Join(uuids, `","`) + `"]`
}

func wantExportCounts(t *testing.T, w *httptest.ResponseRecorder, requested, exported, omitted string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	got := [3]string{
		w.Header().Get("X-SM-Requested-Count"),
		w.Header().Get("X-SM-Exported-Count"),
		w.Header().Get("X-SM-Omitted-Count"),
	}
	if got != [3]string{requested, exported, omitted} {
		t.Fatalf("requested/exported/omitted headers = %q, want [%s %s %s]", got, requested, exported, omitted)
	}
	if n := strings.Count(strings.ToUpper(w.Body.String()), "<EOR>"); strconv.Itoa(n) != exported {
		t.Fatalf("file holds %d records, but X-SM-Exported-Count says %s", n, exported)
	}
}

// On the Session's export a row that cannot be found is a member deleted since
// the page read it (deliveryFixture.missing).
func TestSessionExport_CountsWhatTheFileHolds(t *testing.T) {
	f := newExportFixture(t)
	_, a := f.contact(distinct("M0CMA"))
	_, b := f.contact(distinct("M0CMB"))
	missing := f.missing()

	t.Run("complete", func(t *testing.T) {
		wantExportCounts(t, f.post(`{"uuids":`+uuidsBody(a, b)+`}`), "2", "2", "0")
	})
	t.Run("partial: a row that cannot be found is counted, not hidden", func(t *testing.T) {
		wantExportCounts(t, f.post(`{"uuids":`+uuidsBody(a, missing, b)+`}`), "3", "2", "1")
	})
	t.Run("duplicates count once", func(t *testing.T) {
		wantExportCounts(t, f.post(`{"uuids":`+uuidsBody(a, a, b)+`}`), "2", "2", "0")
	})
	t.Run("a duplicated missing row is one omission", func(t *testing.T) {
		wantExportCounts(t, f.post(`{"uuids":`+uuidsBody(a, missing, missing)+`}`), "2", "1", "1")
	})
}

func TestSessionExport_AllMissingWritesNoBackup(t *testing.T) {
	f := newExportFixture(t)
	srv := f.srv
	w := f.post(`{"uuids":` + uuidsBody(f.missing(), f.missing()) + `}`)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "no_qsos") {
		t.Fatalf("status = %d %s, want 400 no_qsos", w.Code, w.Body.String())
	}
	if w.Header().Get("X-SM-Exported-Count") != "" {
		t.Fatalf("a refusal carries no export counts")
	}
	if entries := readArchiveDir(t, srv); len(entries) != 0 {
		t.Fatalf("exports/sent-adif holds %d files after a refused export, want 0", len(entries))
	}
}

func TestSessionEmail_ReportsSentAndOmitted(t *testing.T) {
	eachEmailRoute(t, testSessionEmailReportsSentAndOmitted)
}

func testSessionEmailReportsSentAndOmitted(t *testing.T, route deliveryRoute) {
	fake := newAPISmtpFake(t)
	defer fake.close()
	host, port := fake.hostPort()
	f := newDeliveryFixture(t, testServerWithMailer(t, types.SmtpConfig{
		Enabled: true, Host: host, Port: port, From: "f@x", TimeoutSec: 5,
	}), route)
	_, a := f.contact(distinct("M0CMA"))
	_, b := f.contact(distinct("M0CMB"))
	missing := f.missing()

	w := f.post(`{"to":"manager@example.com","uuids":` + uuidsBody(missing, a, missing, b) + `}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var resp SessionEmailResponse
	if err := unmarshalJSON(w.Body.String(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// sent: the attachment's records in request order; omitted: each distinct
	// missing UUID once; emailed (durably stamped) is a subset of sent.
	if strings.Join(resp.Sent, ",") != a+","+b {
		t.Errorf("sent = %v, want [%s %s]", resp.Sent, a, b)
	}
	if strings.Join(resp.Omitted, ",") != missing {
		t.Errorf("omitted = %v, want [%s] once", resp.Omitted, missing)
	}
	if strings.Join(resp.Emailed, ",") != a+","+b {
		t.Errorf("emailed = %v, want both sent rows stamped", resp.Emailed)
	}
	if n := strings.Count(strings.ToUpper(decodeAdifAttachment(t, fake.capturedBody())), "<EOR>"); n != len(resp.Sent) {
		t.Errorf("attachment holds %d records, sent lists %d", n, len(resp.Sent))
	}
}

// A complete send still reports empty (never null) lists, so a client's exact
// partition check has arrays to compare.
func TestSessionEmail_CompleteSendHasEmptyOmitted(t *testing.T) {
	eachEmailRoute(t, testSessionEmailCompleteSendHasEmptyOmitted)
}

func testSessionEmailCompleteSendHasEmptyOmitted(t *testing.T, route deliveryRoute) {
	fake := newAPISmtpFake(t)
	defer fake.close()
	host, port := fake.hostPort()
	f := newDeliveryFixture(t, testServerWithMailer(t, types.SmtpConfig{
		Enabled: true, Host: host, Port: port, From: "f@x", TimeoutSec: 5,
	}), route)
	_, a := f.contact(distinct("M0CMA"))
	w := f.post(`{"to":"manager@example.com","uuids":` + uuidsBody(a) + `}`)
	if !strings.Contains(w.Body.String(), `"omitted":[]`) || !strings.Contains(w.Body.String(), `"sent":["`+a+`"]`) {
		t.Fatalf("body = %s, want sent [%s] and an empty omitted array", w.Body.String(), a)
	}
}

// The mail leaves, then the durable stamp fails: still a 200 that accounts for
// the delivery exactly — sent and omitted as composed, emailed an EMPTY ARRAY
// (never null, which a client's partition check must reject) and date "". The
// database is closed while the fake SMTP server holds the send open, so the
// compose succeeded and only the stamp can fail.
func TestSessionEmail_StampFailureAfterSendStillAccountsExactly(t *testing.T) {
	eachEmailRoute(t, testSessionEmailStampFailureAfterSendStillAccountsExactly)
}

func testSessionEmailStampFailureAfterSendStillAccountsExactly(t *testing.T, route deliveryRoute) {
	fake := newAPISmtpFake(t)
	defer fake.close()
	fake.paused = make(chan struct{}, 1)
	fake.release = make(chan struct{})
	host, port := fake.hostPort()
	f := newDeliveryFixture(t, testServerWithMailer(t, types.SmtpConfig{
		Enabled: true, Host: host, Port: port, From: "f@x", TimeoutSec: 5,
	}), route)
	srv := f.srv
	_, a := f.contact(distinct("M0CMA"))
	missing := f.missing()

	var w *httptest.ResponseRecorder
	done := make(chan struct{})
	go func() {
		defer close(done)
		w = f.post(`{"to":"manager@example.com","uuids":` + uuidsBody(a, missing) + `}`)
	}()
	select {
	case <-fake.paused:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for the attachment to reach the mailer")
	}
	if err := srv.db.Close(); err != nil {
		t.Fatalf("close the database mid-send: %v", err)
	}
	close(fake.release)
	<-done

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (the mail left); body = %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{`"emailed":[]`, `"date":""`, `"sent":["` + a + `"]`, `"omitted":["` + missing + `"]`} {
		if !strings.Contains(body, want) {
			t.Errorf("body = %s; missing %s", body, want)
		}
	}
	if decodeAdifAttachment(t, fake.capturedBody()) == "" {
		t.Errorf("no attachment reached the SMTP fake: the send did not complete")
	}
}
