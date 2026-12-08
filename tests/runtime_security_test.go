package task

import (
	"bytes"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	impl "gsb/batch67-go-safety-net-13"
)

func runtimeStressConfig() impl.FastopenConfig {
	return impl.FastopenConfig{
		MaxIssuesPerAddress: 16,
		MaxEarlyDataBytes:   128,
		MaxUnackedBytes:     1 << 24,
		OverlapGenerations:  1,
		MaxConnections:      1 << 16,
	}
}

func TestRuntimeConcurrentAcceptWaves(t *testing.T) {
	gate := impl.NewTcpFastopenCookieGate(runtimeStressConfig())
	cookie, err := gate.IssueCookie("wave.example")
	if err != nil {
		t.Fatalf("IssueCookie: %v", err)
	}

	const lanes = 32
	const perLane = 100
	var ready sync.WaitGroup
	ready.Add(lanes)
	start := make(chan struct{})
	var workers sync.WaitGroup
	workers.Add(lanes)
	var accepted int64
	var unexpected int64

	for lane := 0; lane < lanes; lane++ {
		go func(lane int) {
			defer workers.Done()
			ready.Done()
			<-start

			for index := 0; index < perLane; index++ {
				connID := fmt.Sprintf("wave-%d-%04d", lane, index)
				payload := []byte(fmt.Sprintf("wave-payload-%04d", index))
				verdict, acceptErr := gate.Accept(impl.FastopenRequest{
					ConnID:    connID,
					Address:   "wave.example",
					Cookie:    cookie,
					EarlyData: payload,
				})
				if acceptErr != nil || !verdict.EarlyDataAccepted {
					atomic.AddInt64(&unexpected, 1)
					t.Errorf("Accept(%s) err=%v verdict=%+v", connID, acceptErr, verdict)
					continue
				}
				atomic.AddInt64(&accepted, 1)

				if index%2 == 0 {
					result, completeErr := gate.HandshakeComplete(connID)
					if completeErr != nil || !result.Delivered || !bytes.Equal(result.Data, payload) {
						atomic.AddInt64(&unexpected, 1)
						t.Errorf("Complete(%s) err=%v result=%+v", connID, completeErr, result)
					}
				} else if failErr := gate.HandshakeFailed(connID); failErr != nil {
					atomic.AddInt64(&unexpected, 1)
					t.Errorf("Failed(%s): %v", connID, failErr)
				}
			}
		}(lane)
	}

	ready.Wait()
	close(start)
	workers.Wait()

	if got := atomic.LoadInt64(&accepted); got != lanes*perLane {
		t.Fatalf("accepted=%d, want %d", got, lanes*perLane)
	}
	if got := atomic.LoadInt64(&unexpected); got != 0 {
		t.Fatalf("unexpected outcomes=%d", got)
	}
	if stats := gate.Stats(); stats.UnackedBytes != 0 {
		t.Fatalf("UnackedBytes=%d, want 0", stats.UnackedBytes)
	}
}

func TestRuntimeConcurrentTerminalTransitions(t *testing.T) {
	gate := impl.NewTcpFastopenCookieGate(runtimeStressConfig())
	cookie, err := gate.IssueCookie("terminal.example")
	if err != nil {
		t.Fatalf("IssueCookie: %v", err)
	}

	const pairs = 128
	for index := 0; index < pairs; index++ {
		connID := fmt.Sprintf("terminal-%04d", index)
		payload := []byte(fmt.Sprintf("terminal-payload-%04d", index))
		verdict, err := gate.Accept(impl.FastopenRequest{
			ConnID:    connID,
			Address:   "terminal.example",
			Cookie:    cookie,
			EarlyData: payload,
		})
		if err != nil || !verdict.EarlyDataAccepted {
			t.Fatalf("setup %s: err=%v verdict=%+v", connID, err, verdict)
		}

		var wait sync.WaitGroup
		wait.Add(2)
		var completeResult impl.DeliveryResult
		var completeErr, failErr error
		go func() {
			defer wait.Done()
			completeResult, completeErr = gate.HandshakeComplete(connID)
		}()
		go func() {
			defer wait.Done()
			failErr = gate.HandshakeFailed(connID)
		}()
		wait.Wait()

		completeWon := completeErr == nil
		failWon := failErr == nil
		if completeWon == failWon {
			t.Fatalf("terminal race %s has completeErr=%v failErr=%v", connID, completeErr, failErr)
		}

		if completeWon {
			if !completeResult.Delivered || !bytes.Equal(completeResult.Data, payload) {
				t.Fatalf("complete winner %s returned %+v", connID, completeResult)
			}
			if !errors.Is(failErr, impl.ErrConnClosed) {
				t.Fatalf("losing failure for %s = %v, want ErrConnClosed", connID, failErr)
			}
		} else {
			if !errors.Is(completeErr, impl.ErrConnClosed) {
				t.Fatalf("losing complete for %s = %v, want ErrConnClosed", connID, completeErr)
			}
			if failErr != nil || gate.PendingEarlyData(connID) != 0 {
				t.Fatalf("failure winner %s left state: err=%v pending=%d", connID, failErr, gate.PendingEarlyData(connID))
			}
		}
	}

	if stats := gate.Stats(); stats.UnackedBytes != 0 || stats.EarlyDelivered+stats.EarlyDiscarded != pairs {
		t.Fatalf("stats=%+v, want zero unacked and %d terminal data outcomes", stats, pairs)
	}
}

func TestRuntimeRepeatedAttackChainDoesNotLeakPayload(t *testing.T) {
	cfg := testFastopenConfig()
	cfg.MaxConnections = 1024
	cfg.MaxEarlyDataBytes = 128
	cfg.MaxUnackedBytes = 4096
	gate := impl.NewTcpFastopenCookieGate(cfg)
	cookie := issueTestCookie(t, gate, "attack-chain.example")

	for round := 0; round < 200; round++ {
		failedID := fmt.Sprintf("attack-failed-%04d", round)
		oldPayload := []byte(fmt.Sprintf("stale-%04d", round))
		acceptTestConn(t, gate, failedID, "attack-chain.example", cookie, oldPayload)
		if err := gate.HandshakeFailed(failedID); err != nil {
			t.Fatalf("round %d HandshakeFailed: %v", round, err)
		}
		if pending := gate.PendingEarlyData(failedID); pending != 0 {
			t.Fatalf("round %d leftover=%d", round, pending)
		}

		nextID := fmt.Sprintf("attack-next-%04d", round)
		freshPayload := []byte(fmt.Sprintf("fresh-%04d", round))
		verdict := acceptTestConn(t, gate, nextID, "attack-chain.example", cookie, freshPayload)
		if verdict.BufferedBytes != len(freshPayload) {
			t.Fatalf("round %d verdict=%+v", round, verdict)
		}
		result, err := gate.HandshakeComplete(nextID)
		if err != nil {
			t.Fatalf("round %d complete: %v", round, err)
		}
		if !bytes.Equal(result.Data, freshPayload) || bytes.Equal(result.Data, oldPayload) {
			t.Fatalf("round %d delivery=%q", round, result.Data)
		}
	}
}
