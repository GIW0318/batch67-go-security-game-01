package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch69-go-game-expedition-dispatch"
)

func testExpeditionConfig() impl.ExpeditionConfig {
	return impl.ExpeditionConfig{
		MaxTeams:      8,
		MaxMissions:   8,
		MaxParty:      4,
		RewardPerHour: 10,
	}
}

func newTestDispatcher(t *testing.T) *impl.ExpeditionDispatch {
	t.Helper()
	e := impl.NewExpeditionDispatch(testExpeditionConfig())
	if err := e.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	return e
}

func registerTestTeam(t *testing.T, e *impl.ExpeditionDispatch, id string, members ...string) impl.Team {
	t.Helper()
	team, err := e.RegisterTeam(id, members)
	if err != nil {
		t.Fatalf("RegisterTeam(%q) failed: %v", id, err)
	}
	return team
}

func addTestMission(t *testing.T, e *impl.ExpeditionDispatch, id string, hours int64, minParty int) impl.Mission {
	t.Helper()
	mission, err := e.AddMission(id, "ruins", hours, minParty)
	if err != nil {
		t.Fatalf("AddMission(%q) failed: %v", id, err)
	}
	return mission
}

func dispatchTestTeam(t *testing.T, e *impl.ExpeditionDispatch, teamID, missionID, ticket string, at int64) impl.Dispatch {
	t.Helper()
	dispatch, err := e.Dispatch(teamID, missionID, ticket, at)
	if err != nil {
		t.Fatalf("Dispatch(%q) failed: %v", ticket, err)
	}
	return dispatch
}

func TestRegisterTeamStoresMembers(t *testing.T) {
	e := newTestDispatcher(t)
	team := registerTestTeam(t, e, "team-1", "alice", "bob")
	if team.ID != "team-1" || len(team.Members) != 2 || team.Members[0] != "alice" || team.Busy || team.MissionID != "" {
		t.Fatalf("team = %+v, want an idle team with alice and bob", team)
	}
	stored, ok := e.Team("team-1")
	if !ok || len(stored.Members) != 2 || stored.Busy {
		t.Fatalf("stored team = %+v/%v, want the idle team", stored, ok)
	}
	if got := e.Busy("team-1"); got {
		t.Fatalf("team must not be busy")
	}
	if stats := e.Stats(); stats.Teams != 1 || stats.Dispatched != 0 {
		t.Fatalf("stats = %+v, want one idle team", stats)
	}
}

func TestConfigureReplacesExpeditionBounds(t *testing.T) {
	e := newTestDispatcher(t)
	cfg := impl.ExpeditionConfig{
		MaxTeams:      12,
		MaxMissions:   12,
		MaxParty:      6,
		RewardPerHour: 20,
	}
	if err := e.Configure(cfg); err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if got := e.Config(); got != cfg {
		t.Fatalf("Config() = %+v, want %+v", got, cfg)
	}
	for i := 0; i < 12; i++ {
		registerTestTeam(t, e, fmt.Sprintf("team-cfg-%02d", i), "alice", "bob")
	}
	if stats := e.Stats(); stats.Teams != 12 {
		t.Fatalf("stats = %+v, want twelve teams", stats)
	}
}

func TestAddMissionRecordsMission(t *testing.T) {
	e := newTestDispatcher(t)
	mission := addTestMission(t, e, "mission-1", 5, 2)
	if mission.ID != "mission-1" || mission.Name != "ruins" || mission.Hours != 5 ||
		mission.MinParty != 2 || mission.State != impl.MissionAvailable || mission.TeamID != "" {
		t.Fatalf("mission = %+v, want an available five-hour mission for two", mission)
	}
	stored, ok := e.Mission("mission-1")
	if !ok || stored.Hours != 5 || stored.State != impl.MissionAvailable {
		t.Fatalf("stored mission = %+v/%v, want the available mission", stored, ok)
	}
	if missions := e.Missions(); len(missions) != 1 {
		t.Fatalf("missions = %+v, want one", missions)
	}
	if stats := e.Stats(); stats.Missions != 1 {
		t.Fatalf("stats = %+v, want one mission", stats)
	}
}

func TestDispatchMarksTeamBusy(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatch := dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	if dispatch.ID != "ticket-1" || dispatch.TeamID != "team-1" || dispatch.MissionID != "mission-1" ||
		dispatch.StartedAt != 1000 || dispatch.EndsAt != 1005 || dispatch.State != impl.DispatchRunning {
		t.Fatalf("dispatch = %+v, want a running five-hour expedition ending at 1005", dispatch)
	}
	team, ok := e.Team("team-1")
	if !ok || !team.Busy || team.MissionID != "mission-1" {
		t.Fatalf("team = %+v/%v, want busy on mission-1", team, ok)
	}
	mission, ok := e.Mission("mission-1")
	if !ok || mission.State != impl.MissionDispatched || mission.TeamID != "team-1" {
		t.Fatalf("mission = %+v/%v, want dispatched by team-1", mission, ok)
	}
	if !e.Busy("team-1") {
		t.Fatalf("team-1 must be busy")
	}
	if active := e.ActiveDispatches(); len(active) != 1 || active[0] != "ticket-1" {
		t.Fatalf("active = %+v, want ticket-1", active)
	}
	if stats := e.Stats(); stats.Dispatched != 1 {
		t.Fatalf("stats = %+v, want one dispatch", stats)
	}
}

func TestCompleteRewardsAndFreesTeam(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	if err := e.SetClock(1006); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	reward, err := e.Complete("ticket-1", 1006)
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if reward.TeamID != "team-1" || reward.MissionID != "mission-1" || reward.Amount != 50 {
		t.Fatalf("reward = %+v, want 50 to team-1", reward)
	}
	if got := e.RewardOf("team-1"); got != 50 {
		t.Fatalf("team reward = %d, want 50", got)
	}
	team, ok := e.Team("team-1")
	if !ok || team.Busy || team.MissionID != "" {
		t.Fatalf("team = %+v/%v, want idle after completion", team, ok)
	}
	mission, ok := e.Mission("mission-1")
	if !ok || mission.State != impl.MissionAvailable || mission.TeamID != "" {
		t.Fatalf("mission = %+v/%v, want available again", mission, ok)
	}
	if rewards := e.Rewards(); len(rewards) != 1 || rewards[0].Amount != 50 {
		t.Fatalf("rewards = %+v, want one payout of 50", rewards)
	}
	if stats := e.Stats(); stats.Completed != 1 || stats.Rewards != 50 {
		t.Fatalf("stats = %+v, want one completion worth 50", stats)
	}
}

func TestRecallFreesTeamWithoutReward(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	dispatch, err := e.Recall("ticket-1")
	if err != nil {
		t.Fatalf("Recall failed: %v", err)
	}
	if dispatch.State != impl.DispatchRecalled {
		t.Fatalf("dispatch = %+v, want recalled", dispatch)
	}
	if got := e.RewardOf("team-1"); got != 0 {
		t.Fatalf("team reward = %d, want 0 after recall", got)
	}
	if e.Busy("team-1") {
		t.Fatalf("team must be idle after recall")
	}
	mission, ok := e.Mission("mission-1")
	if !ok || mission.State != impl.MissionAvailable {
		t.Fatalf("mission = %+v/%v, want available after recall", mission, ok)
	}
	if stats := e.Stats(); stats.Recalled != 1 || stats.Completed != 0 || stats.Rewards != 0 {
		t.Fatalf("stats = %+v, want one recall with no reward", stats)
	}
}

func TestReadyBeforeAndAfterEnd(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	if err := e.SetClock(1004); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if e.Ready("ticket-1") {
		t.Fatalf("expedition must not be ready before its end time")
	}
	if _, err := e.Complete("ticket-1", 1004); !errors.Is(err, impl.ErrNotReady) {
		t.Fatalf("early complete error = %v, want ErrNotReady", err)
	}
	if err := e.SetClock(1005); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if !e.Ready("ticket-1") {
		t.Fatalf("expedition must be ready at its end time")
	}
}

func TestDispatchRejectsSmallParty(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice")
	addTestMission(t, e, "mission-1", 5, 2)
	if _, err := e.Dispatch("team-1", "mission-1", "ticket-1", 1000); !errors.Is(err, impl.ErrPartyTooSmall) {
		t.Fatalf("small party error = %v, want ErrPartyTooSmall", err)
	}
	if e.Busy("team-1") {
		t.Fatalf("team must remain idle after the rejected dispatch")
	}
	mission, ok := e.Mission("mission-1")
	if !ok || mission.State != impl.MissionAvailable {
		t.Fatalf("mission = %+v/%v, want available", mission, ok)
	}
}

func TestDispatchRejectsUnknownMission(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	if _, err := e.Dispatch("team-1", "mission-missing", "ticket-1", 1000); !errors.Is(err, impl.ErrMissionNotFound) {
		t.Fatalf("unknown mission error = %v, want ErrMissionNotFound", err)
	}
	if _, err := e.Dispatch("team-missing", "mission-1", "ticket-1", 1000); !errors.Is(err, impl.ErrTeamNotFound) {
		t.Fatalf("unknown team error = %v, want ErrTeamNotFound", err)
	}
	if stats := e.Stats(); stats.Dispatched != 0 {
		t.Fatalf("stats = %+v, want no dispatch", stats)
	}
}

func TestDispatchRejectsDuplicateTicket(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	if _, err := e.Dispatch("team-1", "mission-1", "ticket-1", 1001); !errors.Is(err, impl.ErrTicketExists) {
		t.Fatalf("duplicate ticket error = %v, want ErrTicketExists", err)
	}
	if active := e.ActiveDispatches(); len(active) != 1 {
		t.Fatalf("active = %+v, want only ticket-1", active)
	}
}

func TestRegisterTeamEnforcesTeamCap(t *testing.T) {
	cfg := testExpeditionConfig()
	cfg.MaxTeams = 2
	e := impl.NewExpeditionDispatch(cfg)
	if err := e.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	registerTestTeam(t, e, "team-1", "alice", "bob")
	registerTestTeam(t, e, "team-2", "carol", "dave")
	if _, err := e.RegisterTeam("team-3", []string{"eve", "frank"}); !errors.Is(err, impl.ErrTeamCap) {
		t.Fatalf("team cap error = %v, want ErrTeamCap", err)
	}
	if stats := e.Stats(); stats.Teams != 2 {
		t.Fatalf("stats = %+v, want two teams", stats)
	}
}

func TestAddMissionEnforcesMissionCap(t *testing.T) {
	cfg := testExpeditionConfig()
	cfg.MaxMissions = 2
	e := impl.NewExpeditionDispatch(cfg)
	if err := e.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	addTestMission(t, e, "mission-1", 5, 2)
	addTestMission(t, e, "mission-2", 5, 2)
	if _, err := e.AddMission("mission-3", "ruins", 5, 2); !errors.Is(err, impl.ErrMissionCap) {
		t.Fatalf("mission cap error = %v, want ErrMissionCap", err)
	}
	if stats := e.Stats(); stats.Missions != 2 {
		t.Fatalf("stats = %+v, want two missions", stats)
	}
}

func TestSnapshotRestoresDispatch(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	restored := impl.NewExpeditionDispatch(testExpeditionConfig())
	if err := restored.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	dispatch, ok := restored.DispatchView("ticket-1")
	if !ok || dispatch.State != impl.DispatchRunning || dispatch.EndsAt != 1005 {
		t.Fatalf("restored dispatch = %+v/%v, want the running expedition", dispatch, ok)
	}
	if !restored.Busy("team-1") {
		t.Fatalf("team-1 must stay busy after restore")
	}
	mission, ok := restored.Mission("mission-1")
	if !ok || mission.State != impl.MissionDispatched {
		t.Fatalf("restored mission = %+v/%v, want dispatched", mission, ok)
	}
	if err := restored.SetClock(1006); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	if !restored.Ready("ticket-1") {
		t.Fatalf("restored expedition must be ready at 1006")
	}
	reward, err := restored.Complete("ticket-1", 1006)
	if err != nil {
		t.Fatalf("Complete after restore failed: %v", err)
	}
	if reward.Amount != 50 || restored.RewardOf("team-1") != 50 {
		t.Fatalf("reward = %+v and total %d, want 50", reward, restored.RewardOf("team-1"))
	}
}

func TestRestoreRejectsMalformedSnapshot(t *testing.T) {
	e := newTestDispatcher(t)
	registerTestTeam(t, e, "team-1", "alice", "bob")
	addTestMission(t, e, "mission-1", 5, 2)
	dispatchTestTeam(t, e, "team-1", "mission-1", "ticket-1", 1000)
	data, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if err := e.Restore(nil); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("nil snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := e.Restore(data[:len(data)/2]); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("truncated snapshot error = %v, want ErrBadSnapshot", err)
	}
	if err := e.Restore([]byte("{broken")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("broken snapshot error = %v, want ErrBadSnapshot", err)
	}
	dispatch, ok := e.DispatchView("ticket-1")
	if !ok || dispatch.State != impl.DispatchRunning {
		t.Fatalf("dispatch after rejected restore = %+v/%v, want running", dispatch, ok)
	}
	if !e.Busy("team-1") {
		t.Fatalf("team-1 must stay busy after rejected restore")
	}
}

func TestConcurrentDistinctTeamsAreIsolated(t *testing.T) {
	cfg := testExpeditionConfig()
	cfg.MaxTeams = 16
	cfg.MaxMissions = 16
	e := impl.NewExpeditionDispatch(cfg)
	if err := e.SetClock(1000); err != nil {
		t.Fatalf("SetClock failed: %v", err)
	}
	const workers = 8
	for i := 0; i < workers; i++ {
		registerTestTeam(t, e, fmt.Sprintf("team-%02d", i), "alice", "bob")
		addTestMission(t, e, fmt.Sprintf("mission-%02d", i), 5, 2)
	}
	var wg sync.WaitGroup
	errs := make([]error, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			_, errs[i] = e.Dispatch(fmt.Sprintf("team-%02d", i), fmt.Sprintf("mission-%02d", i), fmt.Sprintf("ticket-%02d", i), 1000)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("team %d dispatch failed: %v", i, err)
		}
	}
	for i := 0; i < workers; i++ {
		if !e.Busy(fmt.Sprintf("team-%02d", i)) {
			t.Fatalf("team %d must be busy", i)
		}
		mission, ok := e.Mission(fmt.Sprintf("mission-%02d", i))
		if !ok || mission.State != impl.MissionDispatched {
			t.Fatalf("mission %d = %+v/%v, want dispatched", i, mission, ok)
		}
	}
	if active := e.ActiveDispatches(); len(active) != workers {
		t.Fatalf("active = %+v, want %d", active, workers)
	}
	if stats := e.Stats(); stats.Dispatched != workers {
		t.Fatalf("stats = %+v, want %d dispatches", stats, workers)
	}
}
