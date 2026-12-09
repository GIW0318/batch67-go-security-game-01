package task

import (
	"encoding/json"
	"fmt"
	"strings"
)

const snapshotVersion = 1

type snapshotPayload struct {
	Version     int                       `json:"version"`
	Config      GateConfig                `json:"config"`
	Fields      map[string]FieldSpec      `json:"fields"`
	Now         int64                     `json:"now"`
	Budgets     map[string]BudgetState    `json:"budgets"`
	Global      BudgetState               `json:"global"`
	GlobalReady bool                      `json:"globalReady"`
	Persisted   map[string]PersistedQuery `json:"persisted"`
	Stats       GateStats                 `json:"stats"`
}

func (g *GraphqlCostGate) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stats.Snapshots++
	payload := snapshotPayload{
		Version:     snapshotVersion,
		Config:      g.cfg,
		Fields:      g.fields,
		Now:         g.now,
		Budgets:     g.budgets,
		Global:      g.global,
		GlobalReady: g.globalReady,
		Persisted:   g.persisted,
		Stats:       g.stats,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot encode snapshot: %v", ErrBadSnapshot, err)
	}
	return data, nil
}

func (g *GraphqlCostGate) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return fmt.Errorf("%w: invalid JSON snapshot: %v", ErrBadSnapshot, err)
	}
	if err := validateSnapshotPayload(&payload); err != nil {
		return fmt.Errorf("%w: %v", ErrBadSnapshot, err)
	}

	if payload.Fields == nil {
		payload.Fields = make(map[string]FieldSpec)
	}
	if payload.Budgets == nil {
		payload.Budgets = make(map[string]BudgetState)
	}
	if payload.Persisted == nil {
		payload.Persisted = make(map[string]PersistedQuery)
	}

	g.cfg = payload.Config
	g.fields = payload.Fields
	g.now = payload.Now
	g.budgets = payload.Budgets
	g.global = payload.Global
	g.globalReady = payload.GlobalReady
	g.persisted = payload.Persisted
	g.stats = payload.Stats
	g.stats.Restores++
	return nil
}

func validateSnapshotPayload(payload *snapshotPayload) error {
	if payload.Version != snapshotVersion {
		return fmt.Errorf("unsupported snapshot version %d", payload.Version)
	}
	if err := validateGateConfig(payload.Config); err != nil {
		return err
	}
	if payload.Now < 0 {
		return fmt.Errorf("negative logical clock %d", payload.Now)
	}
	for key, spec := range payload.Fields {
		if key != spec.Path {
			return fmt.Errorf("field map key %q does not match path %q", key, spec.Path)
		}
		if err := validateFieldSpec(spec); err != nil {
			return err
		}
	}

	for key, state := range payload.Budgets {
		if state.Client != key {
			return fmt.Errorf("budget map key %q does not match client %q", key, state.Client)
		}
		if state.WindowStart < 0 || state.Remaining < 0 || state.Consumed < 0 || state.Rejected < 0 || state.Refilled < 0 {
			return fmt.Errorf("client %q budget contains negative counters", key)
		}
	}

	if payload.GlobalReady {
		if payload.Global.Client != "" {
			return fmt.Errorf("global budget must have an empty client name")
		}
		if payload.Global.WindowStart < 0 || payload.Global.Remaining < 0 || payload.Global.Consumed < 0 || payload.Global.Rejected < 0 || payload.Global.Refilled < 0 {
			return fmt.Errorf("global budget contains negative counters")
		}
	}

	for id, entry := range payload.Persisted {
		if entry.ID != id {
			return fmt.Errorf("persisted map key %q does not match id %q", id, entry.ID)
		}
		if entry.Generation < 1 {
			return fmt.Errorf("persisted query %q has invalid generation %d", id, entry.Generation)
		}
		if strings.TrimSpace(entry.Query) == "" {
			return fmt.Errorf("persisted query %q has an empty body", id)
		}
		if _, err := parseGraphQLDocument(entry.Query); err != nil {
			return fmt.Errorf("persisted query %q is not parseable: %v", id, err)
		}
	}

	stats := payload.Stats
	if stats.Requests < 0 || stats.Allowed < 0 || stats.Rejected < 0 ||
		stats.DepthRejects < 0 || stats.ComplexityRejects < 0 || stats.AliasRejects < 0 ||
		stats.FragmentRejects < 0 || stats.CycleRejects < 0 || stats.DirectiveRejects < 0 ||
		stats.PaginationRejects < 0 || stats.VariableRejects < 0 || stats.ParseRejects < 0 ||
		stats.BatchRejects < 0 || stats.BudgetRejects < 0 || stats.CacheRejects < 0 ||
		stats.Snapshots < 0 || stats.Restores < 0 {
		return fmt.Errorf("snapshot counters contain negative values")
	}
	return nil
}
