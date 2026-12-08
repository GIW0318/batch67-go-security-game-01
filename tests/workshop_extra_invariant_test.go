package task

import (
	"encoding/json"
	"fmt"
	"testing"

	impl "gsb/batch67-go-game-other-03"
)

type auditSnapshot struct {
	Reserved     int64 `json:"reserved"`
	EnabledBytes int64 `json:"enabled_bytes"`
	Subs         []struct {
		ID            string `json:"id"`
		Phase         int    `json:"phase"`
		AdmittedBytes int64  `json:"admitted_bytes"`
	} `json:"subs"`
}

func auditBudgetInvariant(t *testing.T, w *impl.WorkshopSubscriptionWarden, budget int64) {
	t.Helper()
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("snapshot for audit: %v", err)
	}
	var snap auditSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		t.Fatalf("audit snapshot json: %v", err)
	}
	var activeBytes int64
	for _, sub := range snap.Subs {
		if sub.Phase == 1 { // phaseActive
			activeBytes += sub.AdmittedBytes
		}
	}
	if snap.Reserved != activeBytes+snap.EnabledBytes {
		t.Fatalf("budget conservation broken: reserved=%d active=%d enabled=%d", snap.Reserved, activeBytes, snap.EnabledBytes)
	}
	if budget-snap.Reserved != w.BudgetLeft() {
		t.Fatalf("BudgetLeft mismatch: gauge=%d api=%d", budget-snap.Reserved, w.BudgetLeft())
	}
	if w.BudgetLeft() < 0 {
		t.Fatalf("budget overrun: BudgetLeft=%d", w.BudgetLeft())
	}
}

func TestWorkshopExtraBudgetConservationRandomLifecycle(t *testing.T) {
	cfg := impl.WorkshopConfig{DiskBudget: 5000, MaxBatchItems: 16, RetainFrames: 3}
	w := newWarden(cfg)
	rng := xwNewRand(987654)

	type manifest struct {
		sub      impl.Subscription
		payloads map[string][]byte
		itemIDs  []string
	}
	manifests := make(map[string]*manifest)
	ids := []string{"m0", "m1", "m2", "m3"}
	for _, id := range ids {
		n := 2 + rng.Intn(8)
		m := &manifest{payloads: map[string][]byte{}}
		items := make([]impl.SubItem, 0, n)
		for i := 0; i < n; i++ {
			itemID := fmt.Sprintf("%s-item-%d", id, i)
			payload := xwCRCBytes(byte(rng.Intn(256)), 16+rng.Intn(64))
			m.payloads[itemID] = payload
			m.itemIDs = append(m.itemIDs, itemID)
			var deps []string
			if i > 0 && rng.Intn(3) == 0 {
				deps = []string{fmt.Sprintf("%s-item-%d", id, rng.Intn(i))}
			}
			items = append(items, impl.SubItem{
				ItemID:   itemID,
				Version:  1,
				Bytes:    int64(50 + rng.Intn(400)),
				Checksum: checksumOf(payload),
				Deps:     deps,
			})
		}
		m.sub = subscription(id, items...)
		manifests[id] = m
		mustSubscribe(t, w, m.sub)
	}

	for step := 0; step < 1500; step++ {
		id := ids[rng.Intn(len(ids))]
		m := manifests[id]
		switch rng.Intn(10) {
		case 0:
			mustAdmit(t, w, id, step%10)
		case 1:
			itemID := m.itemIDs[rng.Intn(len(m.itemIDs))]
			chunk := rng.Intn(3)
			if rng.Intn(8) == 0 {
				chunk = -1
			}
			var data []byte
			if rng.Intn(2) == 0 {
				data = m.payloads[itemID]
			} else {
				data = xwCRCBytes(byte(step), 20)
			}
			_ = w.StageChunk(id, itemID, chunk, data)
		case 2:
			_ = w.VerifyItem(id, m.itemIDs[rng.Intn(len(m.itemIDs))])
		case 3:
			_, _ = w.Commit(id, step%10)
		case 4:
			_, _ = w.Cancel(id)
		case 5:
			_, _ = w.Tick(step % 12)
		case 6:
			_ = w.Enabled()
			_ = w.Staged(id)
			_ = w.Stats()
		case 7:
			_, _ = w.Subscribe(m.sub) // duplicate must stay idempotent
		default:
			// Stage a correct chunk 0 for every item occasionally to drive commits.
			for _, itemID := range m.itemIDs {
				_ = w.StageChunk(id, itemID, 0, m.payloads[itemID])
			}
		}
		if w.BudgetLeft() < 0 {
			t.Fatalf("step %d (%s) overrun: BudgetLeft=%d", step, id, w.BudgetLeft())
		}
		if step%75 == 0 {
			auditBudgetInvariant(t, w, cfg.DiskBudget)
		}
	}
	auditBudgetInvariant(t, w, cfg.DiskBudget)

	// Snapshot/restore of the final random state must preserve the audit identity.
	data, err := w.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored := newWarden(cfg)
	if err := restored.Restore(data); err != nil {
		t.Fatalf("restore: %v", err)
	}
	auditBudgetInvariant(t, restored, cfg.DiskBudget)
	if restored.BudgetLeft() != w.BudgetLeft() {
		t.Fatalf("restored left %d != live %d", restored.BudgetLeft(), w.BudgetLeft())
	}
}
