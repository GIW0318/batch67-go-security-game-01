package task

import (
	"encoding/json"
	"errors"
	"sync"
)

// errNotImplemented marks every operation whose behaviour still has to be
// supplied.
var errNotImplemented = errors.New("not implemented")

// Errors reported by the field registry.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrFieldNotFound   = errors.New("field not found")
	ErrDuplicateField  = errors.New("field already registered")
	ErrFieldConflict   = errors.New("field name already used")
	ErrRequiredField   = errors.New("required field cannot be removed")
	ErrVersionCap      = errors.New("schema version limit reached")
	ErrFieldCap        = errors.New("schema field capacity exhausted")
	ErrBadSnapshot     = errors.New("malformed snapshot")
)

// Field states kept by the registry.
const (
	FieldDraft      = "draft"
	FieldActive     = "active"
	FieldDeprecated = "deprecated"
	FieldRemoved    = "removed"
)

// SchemaConfig bounds one field registry.
type SchemaConfig struct {
	MaxFields  int
	MaxVersion int
}

// SchemaField is the externally visible state of one schema field.
type SchemaField struct {
	ID       int
	Name     string
	Version  int
	Required bool
	State    string
}

// SchemaStats counts the activity of one registry.
type SchemaStats struct {
	Fields     int
	Active     int
	Draft      int
	Deprecated int
	Removed    int
	Publishes  int
	Rejected   int
}

// FieldRegistry tracks schema fields, their introduction versions and their
// compatibility state.
type FieldRegistry struct {
	cfg     SchemaConfig
	mu      sync.Mutex
	current int
	fields  map[int]*SchemaField
	order   []int
	stats   SchemaStats
}

// NewFieldRegistry builds an empty registry at version one.
func NewFieldRegistry(cfg SchemaConfig) *FieldRegistry {
	return &FieldRegistry{
		cfg:     cfg,
		current: 1,
		fields:  make(map[int]*SchemaField),
	}
}

// Configure replaces the bounds of the registry.
func (r *FieldRegistry) Configure(cfg SchemaConfig) error {
	return errNotImplemented
}

// Config returns the bounds the registry was built with.
func (r *FieldRegistry) Config() SchemaConfig {
	return r.cfg
}

// AddField registers one field introduced at the given version.
func (r *FieldRegistry) AddField(id int, name string, version int, required bool) (SchemaField, error) {
	return SchemaField{}, errNotImplemented
}

// Publish advances the schema to the next version.
func (r *FieldRegistry) Publish(version int) error {
	return errNotImplemented
}

// Deprecate marks one active field as deprecated.
func (r *FieldRegistry) Deprecate(id int) (SchemaField, error) {
	return SchemaField{}, errNotImplemented
}

// Remove retires one non-required field from the current view.
func (r *FieldRegistry) Remove(id int) (SchemaField, error) {
	return SchemaField{}, errNotImplemented
}

// FieldOf returns one field by identifier.
func (r *FieldRegistry) FieldOf(id int) (SchemaField, bool) {
	return SchemaField{}, false
}

// Fields returns every retained field in registration order.
func (r *FieldRegistry) Fields() []SchemaField {
	return nil
}

// ViewAt returns the fields visible at one schema version.
func (r *FieldRegistry) ViewAt(version int) ([]SchemaField, error) {
	return nil, errNotImplemented
}

// StateOf reports the state of one field.
func (r *FieldRegistry) StateOf(id int) (string, error) {
	return "", errNotImplemented
}

// SetRequired changes the required flag of one field.
func (r *FieldRegistry) SetRequired(id int, required bool) (SchemaField, error) {
	return SchemaField{}, errNotImplemented
}

// CurrentVersion reports the published schema version.
func (r *FieldRegistry) CurrentVersion() int {
	return 0
}

// MaxVersion reports the highest allowed schema version.
func (r *FieldRegistry) MaxVersion() int {
	return 0
}

// Usage reports how many fields are retained outside the removed state.
func (r *FieldRegistry) Usage() int {
	return 0
}

// NameOf reports the name registered for one field.
func (r *FieldRegistry) NameOf(id int) string {
	return ""
}

// CountAt reports how many fields are visible at one version.
func (r *FieldRegistry) CountAt(version int) int {
	return 0
}

// Compatible reports whether one version can be served by the registry.
func (r *FieldRegistry) Compatible(version int) bool {
	return false
}

// Stats reports the counters of the registry.
func (r *FieldRegistry) Stats() SchemaStats {
	return SchemaStats{}
}

// Snapshot exports the fields, version and counters.
func (r *FieldRegistry) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the whole registry state with a snapshot.
func (r *FieldRegistry) Restore(data []byte) error {
	return errNotImplemented
}

// Reset clears the registry and its counters.
func (r *FieldRegistry) Reset() error {
	return errNotImplemented
}

// Order lists field identifiers in registration order.
func (r *FieldRegistry) Order() []int {
	return nil
}

// schemaSnapshot is the serialized form written by Snapshot.
type schemaSnapshot struct {
	Config  SchemaConfig
	Current int
	Fields  []SchemaField
	Stats   SchemaStats
}

// marshalSchemaSnapshot encodes a snapshot.
func marshalSchemaSnapshot(snap schemaSnapshot) ([]byte, error) {
	return json.Marshal(snap)
}

// validSchemaConfig reports whether the bounds are usable.
func validSchemaConfig(cfg SchemaConfig) bool {
	return cfg.MaxFields > 0 && cfg.MaxVersion > 0
}
