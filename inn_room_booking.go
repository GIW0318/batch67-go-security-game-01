package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the inn booking ledger.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrRoomExists      = errors.New("room already exists")
	ErrRoomNotFound    = errors.New("room not found")
	ErrRoomCap         = errors.New("room capacity exhausted")
	ErrRoomBooked      = errors.New("room is already booked for the requested nights")
	ErrBookingExists   = errors.New("booking already exists")
	ErrBookingNotFound = errors.New("booking not found")
	ErrBookingCap      = errors.New("booking capacity exhausted")
	ErrStayTooLong     = errors.New("stay exceeds the maximum nights")
	ErrWrongState      = errors.New("booking is not in the required state")
	ErrNotYet          = errors.New("check-in time has not arrived")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Booking states kept by the ledger.
const (
	BookingBooked     = "booked"
	BookingCheckedIn  = "checked-in"
	BookingCheckedOut = "checked-out"
	BookingCancelled  = "cancelled"
)

// InnConfig bounds one inn booking ledger.
type InnConfig struct {
	MaxRooms    int
	MaxBookings int
	MaxNights   int
}

// Room is one bookable inn room.
type Room struct {
	ID    string
	Beds  int
	Rate  int64
	State string
}

// Booking is one reserved stay.
type Booking struct {
	ID         string
	RoomID     string
	Guest      string
	CheckIn    int64
	CheckOut   int64
	Nights     int
	State      string
	Generation uint64
}

// InnStats counts the activity of one inn booking ledger.
type InnStats struct {
	Rooms      int
	Bookings   int
	Active     int
	CheckedIn  int
	CheckedOut int
	Cancelled  int
	Nights     int64
	Rejections int
	Generation uint64
}

// InnBookingLedger tracks rooms, the reservation calendar, guest bookings and
// the check-in ledger.
type InnBookingLedger struct {
	cfg      InnConfig
	mu       sync.Mutex
	gen      uint64
	rooms    map[string]*Room
	bookings map[string]*Booking
	stats    InnStats
}

// NewInnBookingLedger builds an empty ledger with the given bounds.
func NewInnBookingLedger(cfg InnConfig) *InnBookingLedger {
	return &InnBookingLedger{
		cfg:      cfg,
		rooms:    make(map[string]*Room),
		bookings: make(map[string]*Booking),
	}
}

// Active reports whether one booking still occupies its room interval.
func (b *Booking) Active() bool {
	return b.State == BookingBooked || b.State == BookingCheckedIn
}

// Configure replaces the bounds of the ledger.
func (l *InnBookingLedger) Configure(cfg InnConfig) error {
	return errNotImplemented
}

// Config returns the bounds the ledger was built with.
func (l *InnBookingLedger) Config() InnConfig {
	return l.cfg
}

// AddRoom records one bookable room.
func (l *InnBookingLedger) AddRoom(id string, beds int, rate int64) (Room, error) {
	return Room{}, errNotImplemented
}

// Room returns one room.
func (l *InnBookingLedger) Room(id string) (Room, bool) {
	return Room{}, false
}

// Rooms lists every room.
func (l *InnBookingLedger) Rooms() []Room {
	return nil
}

// Book reserves one room for a date range.
func (l *InnBookingLedger) Book(id, roomID, guest string, checkIn, checkOut int64) (Booking, error) {
	return Booking{}, errNotImplemented
}

// Booking returns one booking.
func (l *InnBookingLedger) Booking(id string) (Booking, bool) {
	return Booking{}, false
}

// Bookings lists every booking.
func (l *InnBookingLedger) Bookings() []Booking {
	return nil
}

// RoomBookings lists the bookings of one room in check-in order.
func (l *InnBookingLedger) RoomBookings(roomID string) []Booking {
	return nil
}

// GuestBookings lists the bookings made by one guest.
func (l *InnBookingLedger) GuestBookings(guest string) []Booking {
	return nil
}

// Availability reports whether one room has no active booking overlapping the
// requested nights.
func (l *InnBookingLedger) Availability(roomID string, checkIn, checkOut int64) bool {
	return false
}

// Cancel voids one not-yet-checked-in booking.
func (l *InnBookingLedger) Cancel(id string) (Booking, error) {
	return Booking{}, errNotImplemented
}

// CheckIn marks one booked guest as arrived.
func (l *InnBookingLedger) CheckIn(id string, at int64) (Booking, error) {
	return Booking{}, errNotImplemented
}

// CheckOut closes one checked-in stay.
func (l *InnBookingLedger) CheckOut(id string, at int64) (Booking, error) {
	return Booking{}, errNotImplemented
}

// Nights reports the number of nights of one booking.
func (l *InnBookingLedger) Nights(id string) int {
	return 0
}

// EndsAt reports the check-out time of one booking.
func (l *InnBookingLedger) EndsAt(id string) int64 {
	return 0
}

// ActiveBookings lists the identifiers of bookings that still occupy a room.
func (l *InnBookingLedger) ActiveBookings() []string {
	return nil
}

// OccupiedRooms lists the identifiers of rooms with a checked-in guest.
func (l *InnBookingLedger) OccupiedRooms() []string {
	return nil
}

// Stats reports the counters of the ledger.
func (l *InnBookingLedger) Stats() InnStats {
	return InnStats{}
}

// Generation reports the generation of the ledger.
func (l *InnBookingLedger) Generation() uint64 {
	return l.gen
}

// Snapshot exports the rooms, bookings and counters.
func (l *InnBookingLedger) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole ledger state with a snapshot.
func (l *InnBookingLedger) Restore(data []byte) error {
	return errNotImplemented
}

// innSnapshot is the serialized form written by Snapshot.
type innSnapshot struct {
	Version  int
	Config   InnConfig
	Gen      uint64
	Rooms    []Room
	Bookings []Booking
	Stats    InnStats
}

// marshalInnSnapshot encodes a snapshot.
func marshalInnSnapshot(snap innSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validInnConfig reports whether the bounds are usable.
func validInnConfig(cfg InnConfig) bool {
	return cfg.MaxRooms > 0 && cfg.MaxBookings > 0 && cfg.MaxNights > 0
}
