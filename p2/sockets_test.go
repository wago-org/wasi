package p2

import (
	"context"
	"os"
	"sync"
	"testing"

	component "github.com/wago-org/component-model"
)

func TestNetworkHandlesBoundedAndReclaimed(t *testing.T) {
	s := &hostState{limits: Limits{MaxNetworkHandles: 2}.normalized()}
	for i := 0; i < 2; i++ {
		if _, err := s.acquireNetwork(); err != nil {
			t.Fatalf("network %d: %v", i, err)
		}
	}
	if _, err := s.acquireNetwork(); err == nil {
		t.Fatal("third network handle exceeded quota")
	}
	s.releaseNetwork(1)
	if _, err := s.acquireNetwork(); err != nil {
		t.Fatalf("network after drop: %v", err)
	}
}

func TestNetworkHandleLimitConcurrent(t *testing.T) {
	s := &hostState{limits: Limits{MaxNetworkHandles: 1}.normalized()}
	const callers = 32
	var wg sync.WaitGroup
	results := make(chan bool, callers)
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.acquireNetwork()
			results <- err == nil
		}()
	}
	wg.Wait()
	close(results)
	successes := 0
	for ok := range results {
		if ok {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("concurrent network acquisitions = %d successes, want 1", successes)
	}
}

func TestSocketHandlePairRollsBackOnSecondAllocationFailure(t *testing.T) {
	wasm, err := os.ReadFile("testdata/tcp.wasm")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rt, err := newTestComponentRuntime(t, ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	err = WithInstance(ctx, rt, wasm, Config{}, func(in *component.Instance) error {
		fs := &filesystemState{resources: in.Resources(), limits: Limits{MaxStreams: 2}}
		if err := fs.resources.SetLimit(1); err != nil {
			return err
		}
		if handles, ok := fs.addSocketStreams(nil); ok || len(handles) != 0 {
			t.Fatalf("allocating two TCP streams with one free handle returned %v, %t", handles, ok)
		}
		if len(fs.streams) != 0 {
			t.Fatalf("failed allocation left %d stream representations", len(fs.streams))
		}
		if err := fs.resources.SetLimit(2); err != nil {
			return err
		}
		handles, ok := fs.addSocketStreams(nil)
		if !ok || len(handles) != 2 || handles[0] == uint32(0) || handles[1] == uint32(0) {
			t.Fatalf("retrying TCP stream pair allocation returned %v, %t", handles, ok)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
