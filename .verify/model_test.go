package verify

import (
	"errors"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"

	impl "gsb/batch67-go-game-quest-progress-compaction"
)

type mEntry struct {
	def      impl.QuestDef
	progress int
	state    string
	rev      uint64
	cycle    uint64
}

type mRec struct {
	player string
	quest  string
	cycle  uint64
}

type model struct {
	cfg         impl.QuestConfig
	defs        map[string]impl.QuestDef
	entries     map[string]map[string]*mEntry
	records     []mRec
	rev         uint64
	gen         uint64
	claims      int64
	rewards     int64
	folded      int64
	cpRuns      int64
	reconciled  int64
	examined    int
	rejected    int64
	checkpoints map[string]int
}

func newModel(cfg impl.QuestConfig) *model {
	return &model{
		cfg:         cfg,
		defs:        map[string]impl.QuestDef{},
		entries:     map[string]map[string]*mEntry{},
		gen:         1,
		checkpoints: map[string]int{},
	}
}

func (m *model) countState(state string) int {
	n := 0
	for _, pm := range m.entries {
		for _, e := range pm {
			if e.state == state {
				n++
			}
		}
	}
	return n
}

func (m *model) liveCount(player string) int {
	n := 0
	for _, e := range m.entries[player] {
		if e.state == impl.QuestActive || e.state == impl.QuestReady {
			n++
		}
	}
	return n
}

func (m *model) expectedStats() impl.QuestStats {
	return impl.QuestStats{
		Players:        len(m.entries),
		Active:         m.countState(impl.QuestActive),
		Ready:          m.countState(impl.QuestReady),
		Claimed:        m.countState(impl.QuestClaimed),
		Abandoned:      m.countState(impl.QuestAbandoned),
		Claims:         m.claims,
		Rewards:        m.rewards,
		Folded:         m.folded,
		CheckpointRuns: m.cpRuns,
		Reconciled:     m.reconciled,
		Examined:       m.examined,
		Rejected:       m.rejected,
		Generation:     m.gen,
	}
}

func checkInvariants(t *testing.T, q *impl.QuestCheckpointCompactor, m *model, label string, players []string) {
	t.Helper()
	if got := q.Generation(); got != m.gen {
		t.Errorf("[%s] Generation=%d want %d", label, got, m.gen)
	}
	if got := q.Cycle(); got != 0 {
		t.Errorf("[%s] Cycle=%d want 0", label, got)
	}
	if got := q.Uncheckpointed(); got != len(m.records) {
		t.Errorf("[%s] Uncheckpointed=%d want %d", label, got, len(m.records))
	}
	if got, want := q.Stats(), m.expectedStats(); !reflect.DeepEqual(got, want) {
		t.Errorf("[%s] Stats mismatch:\n got=%+v\nwant=%+v", label, got, want)
	}
	gotDefs := q.Definitions()
	wantDefs := make([]impl.QuestDef, 0, len(m.defs))
	for _, d := range m.defs {
		wantDefs = append(wantDefs, d)
	}
	sort.Slice(wantDefs, func(i, j int) bool { return wantDefs[i].QuestID < wantDefs[j].QuestID })
	if !reflect.DeepEqual(gotDefs, wantDefs) {
		t.Errorf("[%s] Definitions=%+v want %+v", label, gotDefs, wantDefs)
	}
	if gotCfg := q.Config(); gotCfg != m.cfg {
		t.Errorf("[%s] Config=%+v want %+v", label, gotCfg, m.cfg)
	}
	for _, p := range players {
		gotProgress := q.PlayerProgress(p)
		wantPM := m.entries[p]
		want := make([]impl.QuestProgress, 0, len(wantPM))
		for qid, e := range wantPM {
			want = append(want, impl.QuestProgress{
				PlayerID: p, QuestID: qid, Progress: e.progress, Target: e.def.Target,
				State: e.state, Revision: e.rev, Cycle: e.cycle,
			})
		}
		sort.Slice(want, func(i, j int) bool { return want[i].QuestID < want[j].QuestID })
		if len(gotProgress) != len(want) {
			t.Errorf("[%s] PlayerProgress(%s) len=%d want %d got=%+v", label, p, len(gotProgress), len(want), gotProgress)
			continue
		}
		for i := range want {
			if !reflect.DeepEqual(gotProgress[i], want[i]) {
				t.Errorf("[%s] PlayerProgress(%s)[%d]=%+v want %+v", label, p, i, gotProgress[i], want[i])
			}
		}
		if got := q.ActiveCount(p); got != m.liveCount(p) {
			t.Errorf("[%s] ActiveCount(%s)=%d want %d", label, p, got, m.liveCount(p))
		}
		for qid, e := range wantPM {
			got, ok := q.Lookup(p, qid)
			wantProg := impl.QuestProgress{
				PlayerID: p, QuestID: qid, Progress: e.progress, Target: e.def.Target,
				State: e.state, Revision: e.rev, Cycle: e.cycle,
			}
			if !ok || !reflect.DeepEqual(got, wantProg) {
				t.Errorf("[%s] Lookup(%s,%s)=%+v/%v want %+v", label, p, qid, got, ok, wantProg)
			}
		}
	}
}

func TestRandomizedModelWalk(t *testing.T) {
	players := []string{"p0", "p1", "p2", "p3", "p4", "p5"}
	for seed := int64(1); seed <= 4; seed++ {
		rng := rand.New(rand.NewSource(seed * 7919))
		cfg := impl.QuestConfig{MaxPlayers: 6, MaxActiveQuests: 3, MaxSteps: 20, ProgressBudget: 5, CheckpointBudget: 4}
		q := impl.NewQuestCheckpointCompactor(cfg)
		m := newModel(cfg)

		// Seed a few definitions so the walk has legal targets.
		for i := 0; i < 5; i++ {
			id := fmt.Sprintf("q%d", i)
			def := impl.QuestDef{QuestID: id, Target: 1 + rng.Intn(10), Reward: rng.Intn(50)}
			if err := q.Define(def); err != nil {
				t.Fatalf("seed Define: %v", err)
			}
			m.defs[id] = def
		}

		for step := 0; step < 500; step++ {
			label := fmt.Sprintf("seed%d-step%d", seed, step)
			switch rng.Intn(100) {
			case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11: // Define
				id := fmt.Sprintf("q%d", rng.Intn(8))
				target := rng.Intn(26) - 1 // includes 0 and negative-ish via -1
				reward := rng.Intn(7) - 2
				def := impl.QuestDef{QuestID: id, Target: target, Reward: reward}
				err := q.Define(def)
				wantErr := defineModelError(m, def)
				if !errors.Is(err, wantErr) {
					t.Fatalf("[%s] Define(%+v) err=%v want %v", label, def, err, wantErr)
				}
				if wantErr == nil {
					m.defs[id] = def
				} else {
					m.rejected++
				}
			case 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29: // Begin
				pid := players[rng.Intn(len(players))]
				qid := fmt.Sprintf("q%d", rng.Intn(7))
				if rng.Intn(10) == 0 {
					pid = ""
				}
				if rng.Intn(10) == 0 {
					qid = ""
				}
				got, err := q.Begin(pid, qid)
				wantErr, newRev := beginModel(m, pid, qid)
				if !errors.Is(err, wantErr) {
					t.Fatalf("[%s] Begin(%q,%q) err=%v want %v", label, pid, qid, err, wantErr)
				}
				if wantErr == nil {
					if got.Revision != newRev || got.State != impl.QuestActive || got.Progress != 0 {
						t.Fatalf("[%s] Begin returned %+v, want rev %d active p0", label, got, newRev)
					}
					m.rev = newRev
				} else {
					m.rejected++
				}
			case 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51: // Advance
				pid := players[rng.Intn(len(players))]
				qid := fmt.Sprintf("q%d", rng.Intn(6))
				steps := []int{-2, -1, 0, 1, 1, 2, 3, 5, 21}[rng.Intn(9)]
				got, err := q.Advance(pid, qid, steps)
				wantErr, newRev, becameReady := advanceModel(m, pid, qid, steps)
				if !errors.Is(err, wantErr) {
					t.Fatalf("[%s] Advance(%s,%s,%d) err=%v want %v", label, pid, qid, steps, err, wantErr)
				}
				if wantErr == nil {
					if got.Revision != newRev {
						t.Fatalf("[%s] Advance rev=%d want %d", label, got.Revision, newRev)
					}
					m.rev = newRev
					if becameReady && got.State != impl.QuestReady {
						t.Fatalf("[%s] Advance expected ready, got %+v", label, got)
					}
				} else {
					m.rejected++
				}
			case 52, 53, 54, 55, 56, 57, 58, 59, 60, 61: // Claim
				pid := players[rng.Intn(len(players))]
				qid := fmt.Sprintf("q%d", rng.Intn(6))
				receipt, err := q.Claim(pid, qid)
				wantErr, newRev, amount := claimModel(m, pid, qid)
				if !errors.Is(err, wantErr) {
					t.Fatalf("[%s] Claim(%s,%s) err=%v want %v", label, pid, qid, err, wantErr)
				}
				if wantErr == nil {
					if receipt.Revision != newRev || receipt.Amount != amount {
						t.Fatalf("[%s] Claim receipt=%+v want rev %d amount %d", label, receipt, newRev, amount)
					}
					m.rev = newRev
				} else {
					m.rejected++
				}
			case 62, 63, 64, 65, 66, 67, 68, 69, 70, 71: // Abandon
				pid := players[rng.Intn(len(players))]
				qid := fmt.Sprintf("q%d", rng.Intn(6))
				err := q.Abandon(pid, qid)
				wantErr, newRev := abandonModel(m, pid, qid)
				if !errors.Is(err, wantErr) {
					t.Fatalf("[%s] Abandon(%s,%s) err=%v want %v", label, pid, qid, err, wantErr)
				}
				if wantErr == nil {
					m.rev = newRev
				} else {
					m.rejected++
				}
			case 72, 73, 74, 75, 76, 77, 78, 79, 80: // Checkpoint
				pid := players[rng.Intn(len(players))]
				rep, err := q.Checkpoint(pid)
				if err != nil {
					t.Fatalf("[%s] Checkpoint: %v", label, err)
				}
				want := checkpointModel(m, pid, m.cfg.CheckpointBudget)
				if rep.Folded != want.folded || rep.Retained != want.retained ||
					rep.Checkpoints != want.checkpoints || rep.Generation != want.gen {
					t.Fatalf("[%s] Checkpoint(%s)=%+v want %+v", label, pid, rep, want)
				}
			case 82, 83, 84, 85, 86, 87, 88, 89, 90: // Reconcile
				cycle := uint64(0)
				if rng.Intn(5) == 0 {
					cycle = 100
				}
				rep, err := q.Reconcile(cycle)
				if err != nil {
					t.Fatalf("[%s] Reconcile: %v", label, err)
				}
				want := reconcileModel(m, cycle, m.cfg.ProgressBudget)
				if rep.Examined != want.examined || rep.Folded != want.folded || rep.Dropped != want.dropped ||
					rep.BudgetLeft != m.cfg.ProgressBudget-want.examined || rep.Generation != want.gen ||
					rep.Cycle != cycle {
					t.Fatalf("[%s] Reconcile(%d)=%+v want %+v", label, cycle, rep, want)
				}
			case 91, 92, 93: // Compact
				rep, err := q.Compact()
				if err != nil {
					t.Fatalf("[%s] Compact: %v", label, err)
				}
				want := compactModel(m, "")
				if rep.EntriesBefore != want.before || rep.EntriesAfter != want.after ||
					rep.Dropped != want.dropped || rep.RecordsDropped != want.records || rep.Generation != want.gen {
					t.Fatalf("[%s] Compact=%+v want %+v", label, rep, want)
				}
			case 94, 95: // CompactPlayer
				pid := players[rng.Intn(len(players))]
				rep, err := q.CompactPlayer(pid)
				if err != nil {
					t.Fatalf("[%s] CompactPlayer: %v", label, err)
				}
				want := compactModel(m, pid)
				if rep.EntriesBefore != want.before || rep.EntriesAfter != want.after ||
					rep.Dropped != want.dropped || rep.RecordsDropped != want.records || rep.Generation != want.gen {
					t.Fatalf("[%s] CompactPlayer(%s)=%+v want %+v", label, pid, rep, want)
				}
			case 96, 97, 98, 99: // Configure + snapshot/restore probes
				if rng.Intn(2) == 0 {
					cfg := m.cfg
					cfg.MaxActiveQuests = 1 + rng.Intn(4)
					cfg.MaxPlayers = 4 + rng.Intn(8)
					cfg.ProgressBudget = 2 + rng.Intn(8)
					cfg.CheckpointBudget = 2 + rng.Intn(8)
					if err := q.Configure(cfg); err != nil {
						t.Fatalf("[%s] Configure: %v", label, err)
					}
					m.cfg = cfg
				} else {
					data, err := q.Snapshot()
					if err != nil {
						t.Fatalf("[%s] Snapshot: %v", label, err)
					}
					q2 := impl.NewQuestCheckpointCompactor(m.cfg)
					if err := q2.Restore(data); err != nil {
						t.Fatalf("[%s] Restore into q2: %v", label, err)
					}
					checkInvariants(t, q2, m, label+"/restored", players)
					// Self-restore must also preserve the model fact.
					if err := q.Restore(data); err != nil {
						t.Fatalf("[%s] self Restore: %v", label, err)
					}
					if err := q.Restore([]byte("not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
						t.Fatalf("[%s] bad Restore err=%v want ErrBadSnapshot", label, err)
					}
				}
			}
			if step%25 == 24 {
				checkInvariants(t, q, m, label, players)
			}
		}

		// Final full compaction leaves only live entries; everything must match.
		if _, err := q.Compact(); err != nil {
			t.Fatal(err)
		}
		compactModel(m, "")
		checkInvariants(t, q, m, fmt.Sprintf("seed%d/final", seed), players)

		// After tidy, advancing a surviving quest must line up with the model.
		for p, pm := range m.entries {
			for qid, e := range pm {
				if e.state == impl.QuestActive {
					before := e.progress
					got, err := q.Advance(p, qid, 1)
					if err != nil {
						t.Fatalf("post-compact Advance(%s,%s): %v", p, qid, err)
					}
					m.rev++
					e.rev = m.rev
					e.progress = before + 1
					if e.progress >= e.def.Target {
						e.progress = e.def.Target
						e.state = impl.QuestReady
					}
					m.records = append(m.records, mRec{player: p, quest: qid})
					if got.Revision != m.rev || got.Progress != e.progress || got.State != e.state {
						t.Fatalf("post-compact advance mismatch: got %+v model p=%d state=%s rev=%d", got, e.progress, e.state, e.rev)
					}
				}
			}
		}
		checkInvariants(t, q, m, fmt.Sprintf("seed%d/post-advance", seed), players)
	}
}

// ---- model operation rules (mirrors the documented contract) ----

func defineModelError(m *model, def impl.QuestDef) error {
	if def.QuestID == "" {
		return impl.ErrInvalidArgument
	}
	if def.Target <= 0 || def.Target > m.cfg.MaxSteps {
		return impl.ErrInvalidArgument
	}
	if def.Reward < 0 {
		return impl.ErrInvalidArgument
	}
	if _, ok := m.defs[def.QuestID]; ok {
		return impl.ErrQuestExists
	}
	return nil
}

func beginModel(m *model, pid, qid string) (error, uint64) {
	if pid == "" || qid == "" {
		return impl.ErrInvalidArgument, 0
	}
	def, ok := m.defs[qid]
	if !ok {
		return impl.ErrQuestUndefined, 0
	}
	pm := m.entries[pid]
	if pm != nil {
		if _, exists := pm[qid]; exists {
			return impl.ErrQuestExists, 0
		}
	}
	if len(pm) == 0 && len(m.entries) >= m.cfg.MaxPlayers {
		return impl.ErrPlayerLimit, 0
	}
	if m.liveCount(pid) >= m.cfg.MaxActiveQuests {
		return impl.ErrQuestLimit, 0
	}
	m.rev++
	if m.entries[pid] == nil {
		m.entries[pid] = map[string]*mEntry{}
	}
	m.entries[pid][qid] = &mEntry{def: def, progress: 0, state: impl.QuestActive, rev: m.rev}
	m.records = append(m.records, mRec{player: pid, quest: qid})
	return nil, m.rev
}

func advanceModel(m *model, pid, qid string, steps int) (error, uint64, bool) {
	if steps <= 0 {
		return impl.ErrInvalidArgument, 0, false
	}
	def, ok := m.defs[qid]
	if !ok {
		return impl.ErrQuestUndefined, 0, false
	}
	pm := m.entries[pid]
	e := pm[qid]
	if e == nil {
		return impl.ErrQuestMissing, 0, false
	}
	if e.state != impl.QuestActive {
		return impl.ErrQuestState, 0, false
	}
	remaining := e.def.Target - e.progress
	if steps >= remaining {
		e.progress = e.def.Target
	} else {
		e.progress += steps
	}
	m.rev++
	e.rev = m.rev
	becameReady := e.progress >= e.def.Target
	if becameReady {
		e.state = impl.QuestReady
	}
	_ = def
	m.records = append(m.records, mRec{player: pid, quest: qid})
	return nil, m.rev, becameReady
}

func claimModel(m *model, pid, qid string) (error, uint64, int) {
	e := m.entries[pid][qid]
	if e == nil {
		return impl.ErrQuestMissing, 0, 0
	}
	if e.state != impl.QuestReady {
		return impl.ErrQuestState, 0, 0
	}
	m.rev++
	e.state = impl.QuestClaimed
	e.rev = m.rev
	m.claims++
	m.rewards += int64(e.def.Reward)
	return nil, m.rev, e.def.Reward
}

func abandonModel(m *model, pid, qid string) (error, uint64) {
	e := m.entries[pid][qid]
	if e == nil {
		return impl.ErrQuestMissing, 0
	}
	if e.state != impl.QuestActive && e.state != impl.QuestReady {
		return impl.ErrQuestState, 0
	}
	m.rev++
	e.state = impl.QuestAbandoned
	e.rev = m.rev
	return nil, m.rev
}

type passExpect struct {
	folded      int
	retained    int
	checkpoints int
	examined    int
	dropped     int
	gen         uint64
	before      int
	after       int
	droppedE    int
	records     int
}

func checkpointModel(m *model, pid string, budget int) passExpect {
	out := passExpect{checkpoints: m.checkpoints[pid], gen: m.gen}
	if budget < 0 {
		budget = 0
	}
	idx := -1
	consumed := 0
	kept := m.records[:0:0]
	firstN := budget
	for i, rec := range m.records {
		if rec.player == pid && consumed < firstN {
			consumed++
			idx = i
			continue
		}
		kept = append(kept, rec)
	}
	_ = idx
	m.records = kept
	if consumed > 0 {
		m.checkpoints[pid]++
		m.cpRuns++
		m.folded += int64(consumed)
		m.gen++
	}
	out.folded = consumed
	out.retained = 0
	for _, rec := range m.records {
		if rec.player == pid {
			out.retained++
		}
	}
	out.checkpoints = m.checkpoints[pid]
	out.gen = m.gen
	return out
}

func reconcileModel(m *model, cycle uint64, budget int) passExpect {
	out := passExpect{gen: m.gen}
	if budget < 0 {
		budget = 0
	}
	examined, folded, dropped := 0, 0, 0
	kept := make([]mRec, 0, len(m.records))
	for _, rec := range m.records {
		if examined < budget && rec.cycle <= cycle {
			examined++
			e := m.entries[rec.player][rec.quest]
			live := e != nil && (e.state == impl.QuestActive || e.state == impl.QuestReady)
			m.reconciled++
			if live {
				folded++
				m.folded++
			} else {
				dropped++
			}
			continue
		}
		kept = append(kept, rec)
	}
	m.records = kept
	m.examined = examined
	if examined > 0 {
		m.gen++
	}
	out.examined = examined
	out.folded = folded
	out.dropped = dropped
	out.gen = m.gen
	return out
}

func compactModel(m *model, onlyPlayer string) passExpect {
	out := passExpect{gen: m.gen}
	before := 0
	for pid, pm := range m.entries {
		if onlyPlayer == "" || pid == onlyPlayer {
			before += len(pm)
		}
	}
	terminal := map[string]map[string]struct{}{}
	droppedE := 0
	for pid, pm := range m.entries {
		if onlyPlayer != "" && pid != onlyPlayer {
			continue
		}
		for qid, e := range pm {
			if e.state == impl.QuestClaimed || e.state == impl.QuestAbandoned {
				if terminal[pid] == nil {
					terminal[pid] = map[string]struct{}{}
				}
				terminal[pid][qid] = struct{}{}
				delete(pm, qid)
				droppedE++
			}
		}
		if len(pm) == 0 {
			delete(m.entries, pid)
			delete(m.checkpoints, pid)
		}
	}
	recordsDropped := 0
	kept := make([]mRec, 0, len(m.records))
	for _, rec := range m.records {
		if qs := terminal[rec.player]; qs != nil {
			if _, bad := qs[rec.quest]; bad {
				recordsDropped++
				continue
			}
		}
		kept = append(kept, rec)
	}
	m.records = kept
	if droppedE > 0 || recordsDropped > 0 {
		m.gen++
	}
	out.before = before
	out.after = before - droppedE
	out.dropped = droppedE
	out.records = recordsDropped
	out.gen = m.gen
	return out
}
