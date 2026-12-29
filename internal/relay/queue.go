package relay

import (
	"context"
	"sync"
	"time"
)

// channelQueued 记录各渠道当前停在容量等待 select 中的请求数。
// 与渠道, 凭据的占用计数共用 routeMu, 使快照能在同一临界区内读取两组的数值。
var channelQueued = make(map[int]int)

// trackChannelQueue 将 channelID 的排队计数加一, 并返回幂等的释放函数。
func trackChannelQueue(channelID int) func() {
	routeMu.Lock()
	channelQueued[channelID]++
	routeMu.Unlock()

	return sync.OnceFunc(func() {
		routeMu.Lock()
		if remaining := channelQueued[channelID] - 1; remaining > 0 {
			channelQueued[channelID] = remaining
		} else {
			delete(channelQueued, channelID)
		}
		routeMu.Unlock()
	})
}

// waitChannelQueue 在 ready 唤醒, 等待到期或上下文取消前阻塞, 只对这段真实等待
// 计入 channelID 的排队数。defer 释放使取消, 到期与唤醒三条返回路径都会清零。
// 返回 false 表示等待因上下文取消而结束。
func waitChannelQueue(ctx context.Context, channelID int, ready <-chan struct{}, timeout time.Duration) bool {
	release := trackChannelQueue(channelID)
	defer release()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-ready:
		return true
	case <-timer.C:
		return true
	}
}

// ChannelConcurrency 是单个渠道的实时并发观测值。
type ChannelConcurrency struct {
	Active int // 正在转发并占用渠道名额的请求数。
	Queued int // 正在容量等待 select 中排队的请求数。
}

// ChannelConcurrencySnapshot 在 routeMu 内复制全部渠道的占用与排队数字, 解锁后返回。
// 返回值是独立副本, 调用方读取时不持有路由锁。
func ChannelConcurrencySnapshot() map[int]ChannelConcurrency {
	routeMu.Lock()
	defer routeMu.Unlock()

	snapshot := make(map[int]ChannelConcurrency, len(channelLoads)+len(channelQueued))
	for id := range channelLoads {
		snapshot[id] = ChannelConcurrency{Active: activeLocked(id)}
	}
	for id, queued := range channelQueued {
		entry := snapshot[id]
		entry.Queued = queued
		snapshot[id] = entry
	}
	return snapshot
}
