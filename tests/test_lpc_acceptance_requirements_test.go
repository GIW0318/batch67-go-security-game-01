package task

import (
	"errors"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch67-go-game-av-05"
)

func acceptanceRandomSamples(n int, seed int64) []int32 {
	rng := rand.New(rand.NewSource(seed))
	samples := make([]int32, n)
	for i := range samples {
		samples[i] = int32(rng.Uint32())
	}
	return samples
}

func tinySegmentPack() *impl.LpcResidualPack {
	return impl.NewLpcResidualPack(impl.PackConfig{
		BlockSize:   1,
		MaxBlockLen: 256,
		MaxOrder:    8,
		SegmentSize: 1,
		MaxSegments: 256,
	})
}

func TestAcceptanceCapacityAndLosslessThresholds(t *testing.T) {
	sineCases := []struct {
		name   string
		config func() *impl.LpcResidualPack
		n      int
		cycles float64
		amp    float64
	}{
		{name: "base-64", config: newPack, n: 64, cycles: 2, amp: 12000},
		{name: "base-100", config: newPack, n: 100, cycles: 3, amp: 8000},
		{name: "base-128", config: newPack, n: 128, cycles: 4, amp: 9000},
		{name: "base-256", config: newPack, n: 256, cycles: 8, amp: 10000},
		{name: "high-segment-256", config: highOverheadPack, n: 256, cycles: 8, amp: 10000},
		{name: "base-512", config: newPack, n: 512, cycles: 8, amp: 12000},
		{name: "tiny-segment-32", config: tinySegmentPack, n: 32, cycles: 2, amp: 10000},
		{name: "tiny-segment-64", config: tinySegmentPack, n: 64, cycles: 4, amp: 10000},
	}

	for _, tc := range sineCases {
		t.Run("sine/"+tc.name, func(t *testing.T) {
			pack := tc.config()
			samples := sineBlock(tc.n, tc.cycles, tc.amp)
			block := mustEncodeBlock(t, pack, 0, samples)
			decoded := mustDecodeBlock(t, pack, block)
			if !reflect.DeepEqual(decoded, samples) {
				t.Fatalf("decoded sine samples differ for n=%d cycles=%g", tc.n, tc.cycles)
			}
			limit := 12 * tc.n / 5
			if block.Bytes > limit {
				t.Fatalf("sine bytes=%d exceed 60%% raw limit=%d (raw=%d)", block.Bytes, limit, 4*tc.n)
			}
		})
	}

	for _, n := range []int{64, 128, 256, 512} {
		for seed := uint32(1); seed <= 4; seed++ {
			t.Run("white-noise", func(t *testing.T) {
				pack := newPack()
				samples := noiseBlock(n, seed*7919+17)
				block := mustEncodeBlock(t, pack, 0, samples)
				decoded := mustDecodeBlock(t, pack, block)
				if !reflect.DeepEqual(decoded, samples) {
					t.Fatalf("decoded noise samples differ for n=%d seed=%d", n, seed)
				}
				if block.Bytes > 4*n {
					t.Fatalf("noise bytes=%d exceed raw storage=%d", block.Bytes, 4*n)
				}
			})
		}
		for seed := int64(1); seed <= 4; seed++ {
			t.Run("random", func(t *testing.T) {
				pack := newPack()
				samples := acceptanceRandomSamples(n, seed*104729+int64(n))
				block := mustEncodeBlock(t, pack, 0, samples)
				decoded := mustDecodeBlock(t, pack, block)
				if !reflect.DeepEqual(decoded, samples) {
					t.Fatalf("decoded random samples differ for n=%d seed=%d", n, seed)
				}
				if block.Bytes > 4*n {
					t.Fatalf("random bytes=%d exceed raw storage=%d", block.Bytes, 4*n)
				}
			})
		}
	}
}

func TestAcceptanceChecksumFailureSuppressesLaterOutput(t *testing.T) {
	pack := newPack()
	samples := sineBlock(128, 4, 9000)
	good := mustEncodeBlock(t, pack, 0, samples)

	tampered := good
	tampered.Residuals = append([]int32(nil), good.Residuals...)
	tampered.Residuals[10]++

	decoded, err := pack.DecodeBlock(tampered)
	if !errors.Is(err, impl.ErrChecksum) {
		t.Fatalf("tampered decode error=%v, want ErrChecksum", err)
	}
	if decoded != nil {
		t.Fatalf("tampered decode returned %d samples", len(decoded))
	}
	if !pack.Terminated() {
		t.Fatal("packer was not terminated after checksum failure")
	}

	decoded, err = pack.DecodeBlock(good)
	if !errors.Is(err, impl.ErrTerminated) {
		t.Fatalf("post-failure decode error=%v, want ErrTerminated", err)
	}
	if decoded != nil {
		t.Fatalf("post-failure decode returned %d samples", len(decoded))
	}
	if err := pack.Commit(good); !errors.Is(err, impl.ErrTerminated) {
		t.Fatalf("post-failure commit error=%v, want ErrTerminated", err)
	}
}

func TestAcceptanceConcurrentEncodeDecodeStats(t *testing.T) {
	pack := newPack()
	const workers = 8
	const iterations = 20

	var wg sync.WaitGroup
	errCh := make(chan error, workers*iterations)
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iteration := 0; iteration < iterations; iteration++ {
				n := 64 + (worker*13+iteration*7)%128
				samples := sineBlock(n, float64(1+iteration%6), 5000+float64(iteration%50)*100)
				index := worker*iterations + iteration
				block, err := pack.EncodeBlock(index, samples)
				if err != nil {
					errCh <- err
					return
				}
				decoded, err := pack.DecodeBlock(block)
				if err != nil {
					errCh <- err
					return
				}
				if !reflect.DeepEqual(decoded, samples) {
					errCh <- errors.New("concurrent decode produced different samples")
					return
				}
				_ = pack.Stats()
				_ = pack.Blocks()
				_ = pack.NextIndex()
				_ = pack.Terminated()
				_ = pack.Checksum(samples)
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Error(err)
	}
	if stats := pack.Stats(); stats.Encoded != workers*iterations {
		t.Fatalf("Encoded=%d, want %d", stats.Encoded, workers*iterations)
	}
}
