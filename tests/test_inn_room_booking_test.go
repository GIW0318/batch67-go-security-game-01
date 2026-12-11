package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-inn-room-booking"
)

func testInnConfig() impl.InnConfig {
	return impl.InnConfig{
		MaxRooms:    8,
		MaxBookings: 8,
		MaxNights:   5,
	}
}

func newTestInnLedger(t *testing.T) *impl.InnBookingLedger {
	t.Helper()
	return impl.NewInnBookingLedger(testInnConfig())
}

func addTestRoom(t *testing.T, l *impl.InnBookingLedger, id string) impl.Room {
	t.Helper()
	room, err := l.AddRoom(id, 2, 100)
	if err != nil {
		t.Fatalf("AddRoom(%q) failed: %v", id, err)
	}
	return room
}

func bookTestStay(t *testing.T, l *impl.InnBookingLedger, id, roomID, guest string, checkIn, checkOut int64) impl.Booking {
	t.Helper()
	booking, err := l.Book(id, roomID, guest, checkIn, checkOut)
	if err != nil {
		t.Fatalf("Book(%q) failed: %v", id, err)
	}
	return booking
}

func TestAddRoomRecordsRoom(t *testing.T) {
	l := newTestInnLedger(t)
	room := addTestRoom(t, l, "room-1")
	if room.ID != "room-1" || room.Beds != 2 || room.Rate != 100 {
		t.Fatalf("room = %+v, want a two-bed room costing 100", room)
	}
	stored, ok := l.Room("room-1")
	if !ok || stored.Beds != 2 || stored.Rate != 100 {
		t.Fatalf("stored room = %+v/%v, want the two-bed room", stored, ok)
	}
	if rooms := l.Rooms(); len(rooms) != 1 {
		t.Fatalf("rooms = %+v, want one", rooms)
	}
	if stats := l.Stats(); stats.Rooms != 1 || stats.Bookings != 0 {
		t.Fatalf("stats = %+v, want one room and no bookings", stats)
	}
}

func TestConfigureReplacesInnBounds(t *testing.T) {
	l := newTestInnLedger(t)
	cfg := impl.InnConfig{
		MaxRooms:    12,
		MaxBookings: 12,
		MaxNights:   7,
	}
	if err := l.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := l.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		addTestRoom(t, l, fmt.Sprintf("room-cfg-%02d", i))
	}
	if stats := l.Stats(); stats.Rooms != 12 {
		t.Fatalf("stats = %+v, want twelve rooms", stats)
	}
}

func TestBookRecordsStay(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	booking := bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	if booking.ID != "booking-1" || booking.RoomID != "room-1" || booking.Guest != "alice" ||
		booking.CheckIn != 100 || booking.CheckOut != 103 || booking.Nights != 3 || booking.State != impl.BookingBooked {
		t.Fatalf("booking = %+v, want a three-night stay starting at 100", booking)
	}
	stored, ok := l.Booking("booking-1")
	if !ok || stored.Nights != 3 || stored.State != impl.BookingBooked {
		t.Fatalf("stored booking = %+v/%v, want the three-night stay", stored, ok)
	}
	if roomBookings := l.RoomBookings("room-1"); len(roomBookings) != 1 || roomBookings[0].ID != "booking-1" {
		t.Fatalf("room bookings = %+v, want booking-1", roomBookings)
	}
	if active := l.ActiveBookings(); len(active) != 1 || active[0] != "booking-1" {
		t.Fatalf("active = %+v, want booking-1", active)
	}
	if stats := l.Stats(); stats.Bookings != 1 || stats.Active != 1 || stats.Nights != 3 {
		t.Fatalf("stats = %+v, want one active three-night booking", stats)
	}
}

func TestCheckInMarksGuest(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	booking, err := l.CheckIn("booking-1", 100)
	if err != nil {
		t.Fatalf("CheckIn failed: %v", err)
	}
	if booking.State != impl.BookingCheckedIn {
		t.Fatalf("booking = %+v, want checked in", booking)
	}
	if occupied := l.OccupiedRooms(); len(occupied) != 1 || occupied[0] != "room-1" {
		t.Fatalf("occupied = %+v, want room-1", occupied)
	}
	if stats := l.Stats(); stats.CheckedIn != 1 || stats.Active != 1 {
		t.Fatalf("stats = %+v, want one checked-in booking", stats)
	}
	if _, err := l.CheckIn("booking-1", 101); !errors.Is(err, impl.ErrWrongState) {
		t.Fatalf("second check-in error = %v, want ErrWrongState", err)
	}
}

func TestCheckOutFreesRoom(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	if _, err := l.CheckIn("booking-1", 100); err != nil {
		t.Fatalf("CheckIn failed: %v", err)
	}
	booking, err := l.CheckOut("booking-1", 103)
	if err != nil {
		t.Fatalf("CheckOut failed: %v", err)
	}
	if booking.State != impl.BookingCheckedOut {
		t.Fatalf("booking = %+v, want checked out", booking)
	}
	if active := l.ActiveBookings(); len(active) != 0 {
		t.Fatalf("active = %+v, want none", active)
	}
	if occupied := l.OccupiedRooms(); len(occupied) != 0 {
		t.Fatalf("occupied = %+v, want none", occupied)
	}
	if !l.Availability("room-1", 100, 103) {
		t.Fatalf("the room must be available after check-out")
	}
	if stats := l.Stats(); stats.CheckedOut != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one checked-out booking", stats)
	}
}

func TestCancelReleasesInterval(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	booking, err := l.Cancel("booking-1")
	if err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	if booking.State != impl.BookingCancelled {
		t.Fatalf("booking = %+v, want cancelled", booking)
	}
	if !l.Availability("room-1", 100, 103) {
		t.Fatalf("the room must be available after cancellation")
	}
	if active := l.ActiveBookings(); len(active) != 0 {
		t.Fatalf("active = %+v, want none", active)
	}
	if stats := l.Stats(); stats.Cancelled != 1 || stats.Active != 0 {
		t.Fatalf("stats = %+v, want one cancelled booking", stats)
	}
}

func TestAvailabilityReflectsBookings(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	if l.Availability("room-1", 102, 104) {
		t.Fatalf("overlapping nights must not be available")
	}
	if l.Availability("room-1", 100, 103) {
		t.Fatalf("the booked range must not be available")
	}
	if !l.Availability("room-1", 103, 105) {
		t.Fatalf("adjacent nights must be available")
	}
	if !l.Availability("room-1", 98, 100) {
		t.Fatalf("the nights before check-in must be available")
	}
}

func TestBookRejectsOverlap(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	if _, err := l.Book("booking-2", "room-1", "bob", 102, 104); !errors.Is(err, impl.ErrRoomBooked) {
		t.Fatalf("overlap error = %v, want ErrRoomBooked", err)
	}
	if bookings := l.Bookings(); len(bookings) != 1 {
		t.Fatalf("bookings = %+v, want only the original", bookings)
	}
	bob := bookTestStay(t, l, "booking-2", "room-1", "bob", 103, 105)
	if bob.Nights != 2 {
		t.Fatalf("booking = %+v, want the adjacent two-night stay", bob)
	}
}

func TestBookRejectsInvalidDates(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	if _, err := l.Book("booking-1", "room-1", "alice", 103, 103); !errors.Is(err, impl.ErrInvalidArgument) {
		t.Fatalf("zero-night error = %v, want ErrInvalidArgument", err)
	}
	if _, err := l.Book("booking-1", "room-1", "alice", 100, 106); !errors.Is(err, impl.ErrStayTooLong) {
		t.Fatalf("long stay error = %v, want ErrStayTooLong", err)
	}
	if bookings := l.Bookings(); len(bookings) != 0 {
		t.Fatalf("bookings = %+v, want none", bookings)
	}
}

func TestBookRejectsUnknownRoom(t *testing.T) {
	l := newTestInnLedger(t)
	if _, err := l.Book("booking-1", "room-missing", "alice", 100, 102); !errors.Is(err, impl.ErrRoomNotFound) {
		t.Fatalf("unknown room error = %v, want ErrRoomNotFound", err)
	}
	if stats := l.Stats(); stats.Bookings != 0 {
		t.Fatalf("stats = %+v, want no bookings", stats)
	}
}

func TestAddRoomEnforcesRoomCap(t *testing.T) {
	cfg := testInnConfig()
	cfg.MaxRooms = 2
	l := impl.NewInnBookingLedger(cfg)
	addTestRoom(t, l, "room-1")
	addTestRoom(t, l, "room-2")
	if _, err := l.AddRoom("room-3", 1, 50); !errors.Is(err, impl.ErrRoomCap) {
		t.Fatalf("room cap error = %v, want ErrRoomCap", err)
	}
	if stats := l.Stats(); stats.Rooms != 2 {
		t.Fatalf("stats = %+v, want two rooms", stats)
	}
}

func TestBookEnforcesBookingCap(t *testing.T) {
	cfg := testInnConfig()
	cfg.MaxBookings = 2
	l := impl.NewInnBookingLedger(cfg)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 101)
	bookTestStay(t, l, "booking-2", "room-1", "bob", 200, 201)
	if _, err := l.Book("booking-3", "room-1", "carol", 300, 301); !errors.Is(err, impl.ErrBookingCap) {
		t.Fatalf("booking cap error = %v, want ErrBookingCap", err)
	}
	if stats := l.Stats(); stats.Bookings != 2 {
		t.Fatalf("stats = %+v, want two bookings", stats)
	}
}

func TestSnapshotRestoresBooking(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewInnBookingLedger(testInnConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	booking, ok := restored.Booking("booking-1")
	if !ok || booking.State != impl.BookingBooked || booking.Nights != 3 || booking.CheckOut != 103 {
		t.Fatalf("restored booking = %+v/%v, want the three-night stay", booking, ok)
	}
	if restored.Availability("room-1", 102, 104) {
		t.Fatalf("the restored booking must still block overlapping nights")
	}
	if _, err := restored.CheckIn("booking-1", 100); err != nil {
		t.Fatalf("CheckIn after restore failed: %v", err)
	}
	if _, err := restored.CheckOut("booking-1", 103); err != nil {
		t.Fatalf("CheckOut after restore failed: %v", err)
	}
	if !restored.Availability("room-1", 100, 103) {
		t.Fatalf("the room must be available after checkout")
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	l := newTestInnLedger(t)
	addTestRoom(t, l, "room-1")
	bookTestStay(t, l, "booking-1", "room-1", "alice", 100, 103)
	data, err := l.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := l.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := l.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	booking, ok := l.Booking("booking-1")
	if !ok || booking.State != impl.BookingBooked || booking.Nights != 3 {
		t.Fatalf("booking after rejected restore = %+v/%v, want the untouched stay", booking, ok)
	}
	if l.Availability("room-1", 102, 104) {
		t.Fatalf("the untouched booking must still block overlapping nights")
	}
}

func TestConcurrentDistinctRoomsAreIsolated(t *testing.T) {
	cfg := testInnConfig()
	cfg.MaxRooms = 16
	cfg.MaxBookings = 16
	l := impl.NewInnBookingLedger(cfg)
	const workers = 8
	for i := 0; i < workers; i++ {
		addTestRoom(t, l, fmt.Sprintf("room-%02d", i))
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = l.Book(fmt.Sprintf("booking-%02d", i), fmt.Sprintf("room-%02d", i), fmt.Sprintf("guest-%02d", i), 100, 102)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("room %d booking failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		roomID := fmt.Sprintf("room-%02d", i)
		if l.Availability(roomID, 100, 102) {
			t.Fatalf("room %d must be booked", i)
		}
		bookings := l.RoomBookings(roomID)
		if len(bookings) != 1 || bookings[0].ID != fmt.Sprintf("booking-%02d", i) {
			t.Fatalf("room %d bookings = %+v", i, bookings)
		}
	}
	if stats := l.Stats(); stats.Bookings != workers || stats.Nights != 2*workers {
		t.Fatalf("stats = %+v, want %d two-night bookings", stats, workers)
	}
}
