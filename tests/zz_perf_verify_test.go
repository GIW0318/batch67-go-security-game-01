package task

import (
	"fmt"
	"runtime"
	"sort"
	"testing"
	"time"

	impl "gsb/batch67-go-security-scim-user-provision-ledger"
)

func percentile(samples []time.Duration, p float64) time.Duration {
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	index := int(float64(len(samples)-1) * p)
	return samples[index]
}

func TestPerfAndMemoryVerify(t *testing.T) {
	if testing.Short() {
		t.Skip("stress test")
	}
	const entities = 50000
	const groupsPerUser = 16
	cfg := impl.Config{
		MaxUsers:         entities + 1000,
		MaxGroups:        entities,
		MaxMemberships:   entities * groupsPerUser,
		MaxGroupsPerUser: groupsPerUser,
		UserRetention:    2,
		GroupRetention:   2,
	}
	l := impl.NewSCIMProvisionLedger(cfg)
	var memory runtime.MemStats
	for i := 0; i < entities; i++ {
		if _, err := l.ProvisionUser(impl.UserSpec{
			UserID:     fmt.Sprintf("user-%06d", i),
			ExternalID: fmt.Sprintf("ext-%06d", i),
			UserName:   fmt.Sprintf("User %d", i),
			Active:     true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&memory)
	t.Logf("after users heap=%d MiB sys=%d MiB", memory.Alloc/1024/1024, memory.Sys/1024/1024)
	for i := 0; i < entities; i++ {
		if _, err := l.CreateGroup(impl.GroupSpec{GroupID: fmt.Sprintf("group-%06d", i), DisplayName: fmt.Sprintf("Group %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&memory)
	t.Logf("after groups heap=%d MiB sys=%d MiB", memory.Alloc/1024/1024, memory.Sys/1024/1024)
	for i := 0; i < entities; i++ {
		for j := 0; j < groupsPerUser; j++ {
			groupIndex := (i*groupsPerUser + j) % entities
			if _, err := l.AddMember(fmt.Sprintf("group-%06d", groupIndex), fmt.Sprintf("user-%06d", i)); err != nil {
				t.Fatal(err)
			}
		}
	}

	runtime.GC()
	// var memory runtime.MemStats
	runtime.ReadMemStats(&memory)
	t.Logf("heap alloc=%d MiB inuse=%d MiB idle=%d MiB released=%d MiB sys=%d MiB memberships=%d", memory.Alloc/1024/1024, memory.HeapInuse/1024/1024, memory.HeapIdle/1024/1024, memory.HeapReleased/1024/1024, memory.Sys/1024/1024, l.MembershipCount())

	const samples = 1000
	durations := make([]time.Duration, 0, samples)
	for i := 0; i < samples; i++ {
		start := time.Now()
		_, _ = l.UserByExternalID(fmt.Sprintf("ext-%06d", i))
		durations = append(durations, time.Since(start))
	}
	t.Logf("external lookup p99=%s", percentile(durations, 0.99))

	durations = durations[:0]
	for i := 0; i < samples; i++ {
		start := time.Now()
		_ = l.GroupsOf(fmt.Sprintf("user-%06d", i))
		durations = append(durations, time.Since(start))
	}
	t.Logf("groups-of p99=%s", percentile(durations, 0.99))

	durations = durations[:0]
	for i := 0; i < samples; i++ {
		start := time.Now()
		_, _ = l.ProvisionUser(impl.UserSpec{
			UserID:     fmt.Sprintf("extra-%06d", i),
			ExternalID: fmt.Sprintf("extra-ext-%06d", i),
			UserName:   "Extra",
			Active:     true,
		})
		durations = append(durations, time.Since(start))
	}
	t.Logf("provision p99=%s", percentile(durations, 0.99))
}
