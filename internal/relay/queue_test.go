package relay

import (
	"context"
	"testing"
	"time"
)

// queueTestWaitForQueued 轮询通道并发快照, 直到指定渠道的排队数达到期望值。
func queueTestWaitForQueued(t *testing.T, channelID, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		queued := ChannelConcurrencySnapshot()[channelID].Queued
		if queued == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("channel %d queued = %d, want %d", channelID, queued, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// queueTestWaitResult 等待等待函数返回, 保证测试不会因阻塞而挂起。
func queueTestWaitResult(t *testing.T, result <-chan bool) bool {
	t.Helper()
	select {
	case woke := <-result:
		return woke
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for queue wait to return")
		return false
	}
}

func TestChannelQueueWaitClearsOnWakeup(t *testing.T) {
	const channelID = 91001
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		result <- waitChannelQueue(ctx, channelID, ready, 5*time.Second)
	}()

	queueTestWaitForQueued(t, channelID, 1)
	close(ready)
	if woke := queueTestWaitResult(t, result); !woke {
		t.Fatal("wakeup wait reported cancellation")
	}
	queueTestWaitForQueued(t, channelID, 0)
}

func TestChannelQueueWaitClearsOnCancel(t *testing.T) {
	const channelID = 91002
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		result <- waitChannelQueue(ctx, channelID, ready, 5*time.Second)
	}()

	queueTestWaitForQueued(t, channelID, 1)
	cancel()
	if woke := queueTestWaitResult(t, result); woke {
		t.Fatal("canceled wait reported wakeup")
	}
	queueTestWaitForQueued(t, channelID, 0)
}

func TestChannelQueueWaitClearsOnTimeout(t *testing.T) {
	const channelID = 91003
	ready := make(chan struct{})
	result := make(chan bool, 1)
	go func() {
		result <- waitChannelQueue(context.Background(), channelID, ready, 500*time.Millisecond)
	}()

	queueTestWaitForQueued(t, channelID, 1)
	if woke := queueTestWaitResult(t, result); !woke {
		t.Fatal("timed out wait reported cancellation")
	}
	queueTestWaitForQueued(t, channelID, 0)
}

func TestChannelQueueCountsConcurrentWaiters(t *testing.T) {
	const channelID = 91004
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ready := make(chan struct{})
	results := make(chan bool, 2)
	for i := 0; i < 2; i++ {
		go func() {
			results <- waitChannelQueue(ctx, channelID, ready, 5*time.Second)
		}()
	}

	queueTestWaitForQueued(t, channelID, 2)
	close(ready)
	for i := 0; i < 2; i++ {
		if woke := queueTestWaitResult(t, results); !woke {
			t.Fatal("wakeup wait reported cancellation")
		}
	}
	queueTestWaitForQueued(t, channelID, 0)
}

func TestChannelConcurrencySnapshotCopiesActiveAndQueued(t *testing.T) {
	routeMu.Lock()
	previousLoads := channelLoads
	previousQueued := channelQueued
	channelLoads = map[int]*channelLoad{
		92001: {active: 3},
		92002: {active: 1},
	}
	channelQueued = map[int]int{
		92001: 2,
		92003: 4,
	}
	routeMu.Unlock()
	t.Cleanup(func() {
		routeMu.Lock()
		channelLoads = previousLoads
		channelQueued = previousQueued
		routeMu.Unlock()
	})

	snapshot := ChannelConcurrencySnapshot()
	if got := snapshot[92001]; got.Active != 3 || got.Queued != 2 {
		t.Fatalf("channel 92001 snapshot = %+v, want active=3 queued=2", got)
	}
	if got := snapshot[92002]; got.Active != 1 || got.Queued != 0 {
		t.Fatalf("channel 92002 snapshot = %+v, want active=1 queued=0", got)
	}
	if got := snapshot[92003]; got.Active != 0 || got.Queued != 4 {
		t.Fatalf("channel 92003 snapshot = %+v, want active=0 queued=4", got)
	}

	// 快照是解锁前复制的独立数字, 后续状态变化不应影响已返回的结果。
	routeMu.Lock()
	channelLoads[92001].active = 99
	channelQueued[92001] = 99
	routeMu.Unlock()
	if got := snapshot[92001]; got.Active != 3 || got.Queued != 2 {
		t.Fatalf("snapshot mutated after return: %+v, want active=3 queued=2", got)
	}
}
