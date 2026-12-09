package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch67-go-quic-credit-ledger-01"
)

func ledgerLimits() impl.LedgerLimits {
	return impl.LedgerLimits{ConnCredit: 40, StreamCredit: 10, MaxStreams: 16}
}

func mustOpen(t *testing.T, l *impl.QUICStreamCreditLedger, streamID uint32) impl.StreamView {
	t.Helper()
	view, err := l.OpenStream(streamID)
	if err != nil {
		t.Fatalf("OpenStream(%d) failed: %v", streamID, err)
	}
	return view
}

func mustSend(t *testing.T, l *impl.QUICStreamCreditLedger, streamID uint32, amount int) impl.StreamView {
	t.Helper()
	view, err := l.Send(streamID, amount)
	if err != nil {
		t.Fatalf("Send(%d, %d) failed: %v", streamID, amount, err)
	}
	return view
}

func mustReceive(t *testing.T, l *impl.QUICStreamCreditLedger, streamID uint32, amount int) impl.StreamView {
	t.Helper()
	view, err := l.Receive(streamID, amount)
	if err != nil {
		t.Fatalf("Receive(%d, %d) failed: %v", streamID, amount, err)
	}
	return view
}

func mustClose(t *testing.T, l *impl.QUICStreamCreditLedger, streamID uint32) impl.StreamView {
	t.Helper()
	view, err := l.CloseStream(streamID)
	if err != nil {
		t.Fatalf("CloseStream(%d) failed: %v", streamID, err)
	}
	return view
}

func mustReset(t *testing.T, l *impl.QUICStreamCreditLedger, streamID uint32, code uint32) impl.StreamView {
	t.Helper()
	view, err := l.ResetStream(streamID, code)
	if err != nil {
		t.Fatalf("ResetStream(%d, %d) failed: %v", streamID, code, err)
	}
	return view
}

func mustLedgerSnapshot(t *testing.T, l *impl.QUICStreamCreditLedger) impl.LedgerImage {
	t.Helper()
	image, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	return image
}

func cloneLedgerImage(image impl.LedgerImage) impl.LedgerImage {
	cloned := image
	cloned.Streams = append([]impl.StreamView(nil), image.Streams...)
	return cloned
}

func findStream(image impl.LedgerImage, streamID uint32) (impl.StreamView, bool) {
	for _, stream := range image.Streams {
		if stream.StreamID == streamID {
			return stream, true
		}
	}
	return impl.StreamView{}, false
}

func TestConfigExposesMandatoryBounds(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	if got := l.Config(); got != ledgerLimits() {
		t.Fatalf("Config() = %+v, want %+v", got, ledgerLimits())
	}
	connection := l.ConnectionState()
	if connection.Limit != 40 || connection.Used != 0 || connection.Available != 40 || connection.Generation != 1 || connection.OpenStreams != 0 || connection.Records != 0 {
		t.Fatalf("empty connection = %+v, want a full pool at generation one", connection)
	}
	report := l.Stats()
	if report.Generation != 1 || report.ConnLimit != 40 || report.ConnUsed != 0 || report.ConnAvailable != 40 || report.CreditDrift != 0 {
		t.Fatalf("empty stats = %+v, want a balanced empty ledger", report)
	}
	badLimits := []impl.LedgerLimits{
		{ConnCredit: 0, StreamCredit: 10, MaxStreams: 16},
		{ConnCredit: 40, StreamCredit: 0, MaxStreams: 16},
		{ConnCredit: impl.ConnCreditCeiling + 1, StreamCredit: 10, MaxStreams: 16},
		{ConnCredit: 40, StreamCredit: impl.StreamCreditCeiling + 1, MaxStreams: 16},
		{ConnCredit: 40, StreamCredit: 20, MaxStreams: 16},
		{ConnCredit: 40, StreamCredit: 10, MaxStreams: impl.StreamTableCeiling + 1},
	}
	for _, limits := range badLimits {
		if err := l.Configure(limits); !errors.Is(err, impl.ErrBadLimits) {
			t.Fatalf("Configure(%+v) error = %v, want ErrBadLimits", limits, err)
		}
	}
	if got := l.Config(); got != ledgerLimits() {
		t.Fatalf("Config() after rejected limits = %+v, want the original limits", got)
	}
	if err := l.Configure(impl.LedgerLimits{ConnCredit: 64, StreamCredit: 16, MaxStreams: 8}); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != (impl.LedgerLimits{ConnCredit: 64, StreamCredit: 16, MaxStreams: 8}) {
		t.Fatalf("Config() after configure = %+v, want the new limits", got)
	}
	if err := l.SetClock(5); err != nil {
		t.Fatalf("SetClock(5) failed: %v", err)
	}
	if err := l.SetClock(4); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards clock error = %v, want ErrBadClock", err)
	}
	if err := l.SetClock(5); err != nil {
		t.Fatalf("equal clock failed: %v", err)
	}
}

func TestOpenStreamReservesConnectionCredit(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	view := mustOpen(t, l, 2)
	if view.StreamID != 2 || view.State != impl.StreamOpen || view.Credit != 10 || view.Reserved != 10 {
		t.Fatalf("opened stream = %+v, want ten credits reserved", view)
	}
	if view.OpenedGeneration != 1 || view.OpenedAt != 0 || view.Sent != 0 || view.Received != 0 {
		t.Fatalf("opened stream = %+v, want generation one at clock zero", view)
	}
	connection := l.ConnectionState()
	if connection.Used != 10 || connection.Available != 30 || connection.OpenStreams != 1 || connection.Records != 1 {
		t.Fatalf("connection = %+v, want ten used and thirty available", connection)
	}
	report := l.Stats()
	if report.Opened != 1 || report.Streams != 1 || report.Records != 1 || report.ConnUsed != 10 || report.CreditDrift != 0 {
		t.Fatalf("stats = %+v, want one open stream and no drift", report)
	}
	if _, err := l.OpenStream(2); !errors.Is(err, impl.ErrStreamExists) {
		t.Fatalf("duplicate open error = %v, want ErrStreamExists", err)
	}
	if _, err := l.OpenStream(0); !errors.Is(err, impl.ErrBadStreamID) {
		t.Fatalf("zero stream error = %v, want ErrBadStreamID", err)
	}
	stored, ok := l.StreamState(2)
	if !ok || stored.State != impl.StreamOpen || stored.Credit != 10 {
		t.Fatalf("StreamState(2) = %+v/%v, want the open stream", stored, ok)
	}
	if _, ok := l.StreamState(99); ok {
		t.Fatal("StreamState returned a record for an identifier that was never opened")
	}
	mustOpen(t, l, 4)
	connection = l.ConnectionState()
	if connection.Used != 20 || connection.Available != 20 || connection.OpenStreams != 2 || connection.Records != 2 {
		t.Fatalf("connection = %+v, want twenty used and two open streams", connection)
	}
}

func TestOpenStreamEnforcesConnCreditAndTableCap(t *testing.T) {
	poor := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 20, StreamCredit: 10, MaxStreams: 16})
	mustOpen(t, poor, 2)
	mustOpen(t, poor, 4)
	if _, err := poor.OpenStream(6); !errors.Is(err, impl.ErrConnCreditExhausted) {
		t.Fatalf("connection credit error = %v, want ErrConnCreditExhausted", err)
	}
	if connection := poor.ConnectionState(); connection.Used != 20 || connection.Available != 0 {
		t.Fatalf("connection = %+v, want the pool fully reserved", connection)
	}

	narrow := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 100, StreamCredit: 10, MaxStreams: 2})
	mustOpen(t, narrow, 2)
	mustOpen(t, narrow, 4)
	if _, err := narrow.OpenStream(6); !errors.Is(err, impl.ErrStreamTableFull) {
		t.Fatalf("table cap error = %v, want ErrStreamTableFull", err)
	}
	mustClose(t, narrow, 2)
	if _, err := narrow.OpenStream(6); !errors.Is(err, impl.ErrStreamTableFull) {
		t.Fatalf("table cap after close error = %v, want ErrStreamTableFull", err)
	}
	report := narrow.Stats()
	if report.Opened != 2 || report.Closed != 1 || report.Records != 2 || report.Streams != 1 {
		t.Fatalf("stats = %+v, want two records and one open stream", report)
	}
}

func TestSendDebitsStreamCreditWithoutTouchingConnUsed(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, l, 2)
	view := mustSend(t, l, 2, 4)
	if view.Credit != 6 || view.Sent != 4 {
		t.Fatalf("stream after send = %+v, want six credits and four sent", view)
	}
	if connection := l.ConnectionState(); connection.Used != 10 {
		t.Fatalf("connection usage = %d, want the reservation to stay at ten", connection.Used)
	}
	if report := l.Stats(); report.Sent != 4 || report.ConnUsed != 10 || report.CreditDrift != 0 {
		t.Fatalf("stats = %+v, want four sent and no drift", report)
	}
	if _, err := l.Send(2, 7); !errors.Is(err, impl.ErrStreamCredit) {
		t.Fatalf("over-send error = %v, want ErrStreamCredit", err)
	}
	if _, err := l.Send(2, 0); !errors.Is(err, impl.ErrBadAmount) {
		t.Fatalf("zero send error = %v, want ErrBadAmount", err)
	}
	if _, err := l.Send(2, -3); !errors.Is(err, impl.ErrBadAmount) {
		t.Fatalf("negative send error = %v, want ErrBadAmount", err)
	}
	if _, err := l.Send(99, 1); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown send error = %v, want ErrStreamNotFound", err)
	}
	stored, ok := l.StreamState(2)
	if !ok || stored.Credit != 6 || stored.Sent != 4 {
		t.Fatalf("StreamState(2) = %+v/%v, want the untouched credit after rejections", stored, ok)
	}
	if report := l.Stats(); report.Sent != 4 {
		t.Fatalf("sent counter = %d, want rejected sends not to count", report.Sent)
	}
}

func TestReceiveReturnsStreamCreditUpToCeiling(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, l, 2)
	mustSend(t, l, 2, 4)
	view := mustReceive(t, l, 2, 3)
	if view.Credit != 9 || view.Received != 3 {
		t.Fatalf("stream after receive = %+v, want nine credits and three received", view)
	}
	if _, err := l.Receive(2, 2); !errors.Is(err, impl.ErrCreditOverflow) {
		t.Fatalf("overflow receive error = %v, want ErrCreditOverflow", err)
	}
	if stored, ok := l.StreamState(2); !ok || stored.Credit != 9 {
		t.Fatalf("StreamState(2) = %+v/%v, want the credit unchanged after overflow", stored, ok)
	}
	view = mustReceive(t, l, 2, 1)
	if view.Credit != 10 || view.Received != 4 {
		t.Fatalf("stream after top up = %+v, want the full window restored", view)
	}
	view = mustSend(t, l, 2, 10)
	if view.Credit != 0 || view.Sent != 14 {
		t.Fatalf("stream after full send = %+v, want zero credit", view)
	}
	view = mustReceive(t, l, 2, 1)
	if view.Credit != 1 || view.Received != 5 {
		t.Fatalf("stream after receive = %+v, want one credit", view)
	}
	report := l.Stats()
	if report.Sent != 14 || report.Received != 5 || report.ConnUsed != 10 || report.CreditDrift != 0 {
		t.Fatalf("stats = %+v, want fourteen sent, five received and no drift", report)
	}
	if _, err := l.Receive(2, 0); !errors.Is(err, impl.ErrBadAmount) {
		t.Fatalf("zero receive error = %v, want ErrBadAmount", err)
	}
	if _, err := l.Receive(99, 1); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown receive error = %v, want ErrStreamNotFound", err)
	}
}

func TestCloseMarksStreamClosed(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 20, StreamCredit: 10, MaxStreams: 16})
	mustOpen(t, l, 2)
	mustSend(t, l, 2, 6)
	mustClose(t, l, 2)
	stored, ok := l.StreamState(2)
	if !ok || stored.State != impl.StreamClosed {
		t.Fatalf("StreamState(2) = %+v/%v, want a closed stream", stored, ok)
	}
}

func TestCloseThenOpenUnrelatedStream(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 20, StreamCredit: 10, MaxStreams: 16})
	mustOpen(t, l, 2)
	unrelated := mustOpen(t, l, 4)
	if unrelated.State != impl.StreamOpen || unrelated.Credit != 10 {
		t.Fatalf("second stream = %+v, want an open stream with ten credits", unrelated)
	}
	mustClose(t, l, 2)
	sent := mustSend(t, l, 4, 3)
	if sent.State != impl.StreamOpen || sent.Credit != 7 {
		t.Fatalf("stream after closing the other one = %+v, want an open stream with seven credits", sent)
	}
}

func TestSendOnUnknownStreamRejected(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	if _, err := l.Send(99, 1); !errors.Is(err, impl.ErrStreamNotFound) {
		t.Fatalf("unknown send error = %v, want ErrStreamNotFound", err)
	}
	if report := l.Stats(); report.Sent != 0 {
		t.Fatalf("sent counter = %d, want the rejected send not to count", report.Sent)
	}
	if _, ok := l.StreamState(99); ok {
		t.Fatal("StreamState returned a record for an identifier that was never opened")
	}
}

func TestResetMarksStreamReset(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 20, StreamCredit: 10, MaxStreams: 16})
	mustOpen(t, l, 2)
	mustSend(t, l, 2, 6)
	view := mustReset(t, l, 2, 7)
	if view.State != impl.StreamReset || view.ResetCode != 7 {
		t.Fatalf("reset stream = %+v, want a reset tombstone with code seven", view)
	}
	stored, ok := l.StreamState(2)
	if !ok || stored.State != impl.StreamReset || stored.ResetCode != 7 {
		t.Fatalf("StreamState(2) = %+v/%v, want the reset record", stored, ok)
	}
}

func TestConcurrentCloseAndResetDoNotPanic(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 20, StreamCredit: 10, MaxStreams: 16})
	mustOpen(t, l, 2)
	mustSend(t, l, 2, 6)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = l.CloseStream(2)
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = l.ResetStream(2, 1)
		}()
	}
	wg.Wait()
	stored, ok := l.StreamState(2)
	if !ok || (stored.State != impl.StreamClosed && stored.State != impl.StreamReset) {
		t.Fatalf("StreamState(2) = %+v/%v, want a terminal record after the race", stored, ok)
	}
}

func TestReopenClosedStreamRejected(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, l, 2)
	mustClose(t, l, 2)
	if _, err := l.OpenStream(2); !errors.Is(err, impl.ErrStreamRetired) {
		t.Fatalf("reopen closed error = %v, want ErrStreamRetired", err)
	}
	mustOpen(t, l, 4)
	mustReset(t, l, 4, 2)
	if _, err := l.OpenStream(4); !errors.Is(err, impl.ErrStreamRetired) {
		t.Fatalf("reopen reset error = %v, want ErrStreamRetired", err)
	}
	mustOpen(t, l, 6)
	report := l.Stats()
	if report.Opened != 3 || report.Closed != 1 || report.Resets != 1 || report.Records != 3 || report.Streams != 1 {
		t.Fatalf("stats = %+v, want three records and one live stream", report)
	}
}

func TestRestoreRejectsMalformedImages(t *testing.T) {
	source := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, source, 2)
	mustSend(t, source, 2, 3)
	mustOpen(t, source, 4)
	mustSend(t, source, 4, 2)
	mustClose(t, source, 4)
	image := mustLedgerSnapshot(t, source)
	if image.Version != impl.SnapshotVersion || image.Generation != 1 || image.ConnUsed != 10 || len(image.Streams) != 2 {
		t.Fatalf("source image = %+v, want generation one with one open stream", image)
	}
	if image.Report.Opened != 2 || image.Report.Sent != 5 || image.Report.Closed != 1 || image.Report.ConnUsed != 10 || image.Report.Streams != 1 || image.Report.Records != 2 {
		t.Fatalf("source report = %+v, want two opened, five sent and one closed stream", image.Report)
	}
	if stream, ok := findStream(image, 2); !ok || stream.State != impl.StreamOpen || stream.Credit != 7 {
		t.Fatalf("image stream 2 = %+v/%v, want an open stream with seven credits", stream, ok)
	}
	if stream, ok := findStream(image, 4); !ok || stream.State != impl.StreamClosed || stream.Credit != 0 {
		t.Fatalf("image stream 4 = %+v/%v, want a closed stream with zero credit", stream, ok)
	}

	target := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, target, 9)
	mustSend(t, target, 9, 1)
	before := target.Stats()
	beforeConnection := target.ConnectionState()

	cases := map[string]impl.LedgerImage{}

	cases["zero image"] = impl.LedgerImage{}

	version := cloneLedgerImage(image)
	version.Version = impl.SnapshotVersion + 1
	cases["wrong version"] = version

	duplicate := cloneLedgerImage(image)
	duplicate.Streams = append(duplicate.Streams, duplicate.Streams[0])
	cases["duplicate stream identifier"] = duplicate

	closedCredit := cloneLedgerImage(image)
	for i := range closedCredit.Streams {
		if closedCredit.Streams[i].StreamID == 4 {
			closedCredit.Streams[i].Credit = 5
		}
	}
	cases["closed stream carries credit"] = closedCredit

	generation := cloneLedgerImage(image)
	for i := range generation.Streams {
		if generation.Streams[i].StreamID == 2 {
			generation.Streams[i].OpenedGeneration = generation.Generation + 1
		}
	}
	cases["stream generation ahead"] = generation

	drift := cloneLedgerImage(image)
	drift.Report.CreditDrift = 1
	cases["nonzero drift"] = drift

	overCredit := cloneLedgerImage(image)
	for i := range overCredit.Streams {
		if overCredit.Streams[i].StreamID == 2 {
			overCredit.Streams[i].Credit = 99
		}
	}
	cases["credit above reservation"] = overCredit

	reservation := cloneLedgerImage(image)
	for i := range reservation.Streams {
		if reservation.Streams[i].StreamID == 2 {
			reservation.Streams[i].Reserved = 5
		}
	}
	cases["reservation differs from the window"] = reservation

	state := cloneLedgerImage(image)
	for i := range state.Streams {
		if state.Streams[i].StreamID == 2 {
			state.Streams[i].State = "ghost"
		}
	}
	cases["unknown stream state"] = state

	records := cloneLedgerImage(image)
	records.Report.Records = 9
	cases["report record count split"] = records

	clock := cloneLedgerImage(image)
	clock.Clock = -1
	cases["negative clock"] = clock

	futureOpen := cloneLedgerImage(image)
	for i := range futureOpen.Streams {
		if futureOpen.Streams[i].StreamID == 2 {
			futureOpen.Streams[i].OpenedAt = futureOpen.Clock + 1
		}
	}
	cases["stream opened in the future"] = futureOpen

	for name, broken := range cases {
		if err := target.Restore(broken); !errors.Is(err, impl.ErrCorruptImage) {
			t.Fatalf("%s restore error = %v, want ErrCorruptImage", name, err)
		}
		if after := target.Stats(); after != before {
			t.Fatalf("%s restore changed stats to %+v, want %+v", name, after, before)
		}
		if after := target.ConnectionState(); after != beforeConnection {
			t.Fatalf("%s restore changed connection to %+v, want %+v", name, after, beforeConnection)
		}
		if stream, ok := target.StreamState(9); !ok || stream.Credit != 9 {
			t.Fatalf("%s restore changed the live stream: %+v/%v", name, stream, ok)
		}
	}
}

func TestRestoreKeepsStreamTable(t *testing.T) {
	source := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, source, 2)
	mustSend(t, source, 2, 3)
	mustOpen(t, source, 4)
	mustSend(t, source, 4, 5)
	image := mustLedgerSnapshot(t, source)
	if len(image.Streams) != 2 {
		t.Fatalf("image streams = %d, want 2", len(image.Streams))
	}

	target := impl.NewQUICStreamCreditLedger(ledgerLimits())
	mustOpen(t, target, 9)
	mustSend(t, target, 9, 1)
	if err := target.Restore(image); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	for _, want := range image.Streams {
		if _, ok := target.StreamState(want.StreamID); !ok {
			t.Fatalf("restore dropped stream %d", want.StreamID)
		}
	}
	if _, ok := target.StreamState(9); ok {
		t.Fatal("restore kept a stream that is absent from the image")
	}
}

func TestCreditDriftStaysZeroAcrossManyCycles(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(impl.LedgerLimits{ConnCredit: 1000, StreamCredit: 10, MaxStreams: 4096})
	var wg sync.WaitGroup
	failures := make(chan string, 2400)
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for round := 0; round < 300; round++ {
				streamID := uint32(worker*300 + round + 1)
				if _, err := l.OpenStream(streamID); err != nil {
					failures <- "open: " + err.Error()
					return
				}
				amount := round%10 + 1
				if _, err := l.Send(streamID, amount); err != nil {
					failures <- "send: " + err.Error()
					return
				}
				if _, err := l.Receive(streamID, 1); err != nil {
					failures <- "receive: " + err.Error()
					return
				}
				if _, err := l.CloseStream(streamID); err != nil {
					failures <- "close: " + err.Error()
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(failures)
	for failure := range failures {
		t.Fatalf("cycle failed: %s", failure)
	}
	connection := l.ConnectionState()
	if connection.Used != 0 || connection.Available != 1000 || connection.OpenStreams != 0 || connection.Records != 2400 {
		t.Fatalf("connection = %+v, want a full pool and 2400 tombstones", connection)
	}
	report := l.Stats()
	if report.Opened != 2400 || report.Closed != 2400 || report.ConnUsed != 0 || report.Streams != 0 || report.Records != 2400 {
		t.Fatalf("stats = %+v, want 2400 balanced cycles", report)
	}
	if report.CreditDrift != 0 || report.ReturnedConnCredit != 24000 {
		t.Fatalf("stats = %+v, want zero drift and exactly 24000 returned connection credits", report)
	}
	if report.Sent != 13200 || report.Received != 2400 || report.ReturnedStreamCredit != 13200 {
		t.Fatalf("stats = %+v, want exact stream credit accounting across 2400 cycles", report)
	}
}

func TestSnapshotCarriesClockAndLedgerState(t *testing.T) {
	l := impl.NewQUICStreamCreditLedger(ledgerLimits())
	if err := l.SetClock(50); err != nil {
		t.Fatalf("SetClock(50) failed: %v", err)
	}
	mustOpen(t, l, 2)
	mustSend(t, l, 2, 4)
	mustOpen(t, l, 4)
	mustClose(t, l, 4)
	image := mustLedgerSnapshot(t, l)
	if image.Version != impl.SnapshotVersion || image.Generation != 1 || image.ConnUsed != 10 || image.Clock != 50 || len(image.Streams) != 2 {
		t.Fatalf("image = %+v, want generation one at clock fifty", image)
	}
	if image.Report.Generation != 1 || image.Report.ConnUsed != 10 || image.Report.ConnAvailable != 30 || image.Report.Streams != 1 || image.Report.Records != 2 {
		t.Fatalf("image report = %+v, want one open and two total streams", image.Report)
	}
	if image.Report.Opened != 2 || image.Report.Sent != 4 || image.Report.Closed != 1 || image.Report.ReturnedConnCredit != 10 || image.Report.CreditDrift != 0 {
		t.Fatalf("image report = %+v, want two opened and one closed stream", image.Report)
	}
	if stream, ok := findStream(image, 2); !ok || stream.Credit != 6 || stream.OpenedAt != 50 {
		t.Fatalf("image stream 2 = %+v/%v, want six credits opened at clock fifty", stream, ok)
	}
	if stream, ok := findStream(image, 4); !ok || stream.State != impl.StreamClosed || stream.Credit != 0 {
		t.Fatalf("image stream 4 = %+v/%v, want a closed tombstone", stream, ok)
	}

	restored := impl.NewQUICStreamCreditLedger(ledgerLimits())
	if err := restored.Restore(image); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	connection := restored.ConnectionState()
	if connection.Generation != 2 || connection.Records != 2 {
		t.Fatalf("restored connection = %+v, want generation two with two records", connection)
	}
	if report := restored.Stats(); report.Restores != 1 || report.Generation != 2 {
		t.Fatalf("restored stats = %+v, want one restore at generation two", report)
	}
	if err := restored.SetClock(49); !errors.Is(err, impl.ErrBadClock) {
		t.Fatalf("backwards clock after restore error = %v, want ErrBadClock", err)
	}
	if err := restored.SetClock(50); err != nil {
		t.Fatalf("equal clock after restore failed: %v", err)
	}
	image.Streams[0].Credit = 3
	image.Limits.ConnCredit = 999
	image.Report.ConnUsed = 0
	stream, ok := restored.StreamState(2)
	if !ok || stream.Credit != 6 {
		t.Fatalf("StreamState(2) = %+v/%v, want the restored credit independent of the image", stream, ok)
	}
	if got := restored.Config().ConnCredit; got != 40 {
		t.Fatalf("restored connection limit = %d, want the original forty", got)
	}
}
