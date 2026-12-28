package relay

import (
	"testing"
	"time"

	"github.com/bestruirui/octopus/internal/model"
)

func updateTestRoute(t *testing.T, groupID int, mutate func(*RouteState)) {
	t.Helper()
	routeMu.Lock()
	defer routeMu.Unlock()
	route := routes[groupID]
	if route == nil {
		t.Fatalf("route state for group %d is not initialized", groupID)
	}
	mutate(route)
}

func TestFailoverPrefersHealthyAndProbesEarliestExpiredCooldown(t *testing.T) {
	const groupID = 101
	t.Cleanup(func() { ResetRouteState(groupID) })
	config := model.GroupRelayConfig{MemberMaxAttempts: 2, MemberCooldownSeconds: 60, MemberAffinitySeconds: 300}
	items := []model.GroupItem{
		{ID: 1, GroupID: groupID, ChannelGrantID: 1, Priority: 1},
		{ID: 2, GroupID: groupID, ChannelGrantID: 2, Priority: 2},
		{ID: 3, GroupID: groupID, ChannelGrantID: 3, Priority: 3},
	}
	group := model.Group{
		ID:          groupID,
		Mode:        model.GroupModeFailover,
		RelayConfig: config,
		Items:       items,
	}

	if got := pickGroupItem(group); got.ID != 1 {
		t.Fatalf("initial pick = %d, want A(1)", got.ID)
	}

	if !recordRouteFailure(group, 1, group.RelayConfig.MemberMaxAttempts) {
		t.Fatal("exhausted A should enter cooldown")
	}
	state := RouteStateOf(group)
	if state.CurrentItemID != 0 {
		t.Fatalf("after A failure current = %d, want 0", state.CurrentItemID)
	}
	if _, ok := state.Cooldowns[1]; !ok {
		t.Fatal("A should remain marked unrecovered in cooldowns")
	}

	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("after A failure pick = %d, want B(2)", got.ID)
	}
	if state = RouteStateOf(group); state.CurrentItemID != 2 {
		t.Fatalf("after A failover current = %d, want B(2)", state.CurrentItemID)
	}

	recordRouteSuccess(group, 2)
	state = RouteStateOf(group)
	if state.CurrentItemID != 2 || state.AffinityUntil == 0 {
		t.Fatalf("B success state = current %d affinity %d, want current B with affinity", state.CurrentItemID, state.AffinityUntil)
	}

	// 手动把 A 的冷却与 B 的亲和都改到过去, 模拟双过期后亲和消失的场景。
	expired := time.Now().Add(-time.Minute).UnixMilli()
	updateTestRoute(t, groupID, func(route *RouteState) {
		route.Cooldowns[1] = expired
		route.AffinityUntil = expired
	})
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("after cooldown and affinity expiry pick = %d, want healthy current B(2)", got.ID)
	}
	state = RouteStateOf(group)
	if state.CurrentItemID != 2 || state.ProbeItemID != 0 {
		t.Fatalf("double expiry state = current %d probe %d, want healthy current B and no probe", state.CurrentItemID, state.ProbeItemID)
	}
	if deadline, ok := state.Cooldowns[1]; !ok || deadline != expired {
		t.Fatalf("expired A cooldown = (%d, %t), want retained entry %d", deadline, ok, expired)
	}

	if !recordRouteFailure(group, 2, group.RelayConfig.MemberMaxAttempts) {
		t.Fatal("exhausted B should enter cooldown")
	}
	if got := pickGroupItem(group); got.ID != 3 {
		t.Fatalf("after B failure pick = %d, want healthy C(3) before expired failed members", got.ID)
	}
	if state = RouteStateOf(group); state.CurrentItemID != 3 {
		t.Fatalf("after B failure current = %d, want C(3)", state.CurrentItemID)
	}

	if !recordRouteFailure(group, 3, group.RelayConfig.MemberMaxAttempts) {
		t.Fatal("exhausted C should enter cooldown")
	}

	// 所有成员均未恢复且冷却未到期时不允许探测。
	future := time.Now().Add(time.Minute).UnixMilli()
	updateTestRoute(t, groupID, func(route *RouteState) {
		route.Cooldowns[1] = future
		route.Cooldowns[2] = future
		route.Cooldowns[3] = future
	})
	if got := pickGroupItem(group); got.ID != 0 {
		t.Fatalf("unexpired cooldowns should not be selected for probe, got %d", got.ID)
	}
	if state = RouteStateOf(group); state.ProbeItemID != 0 {
		t.Fatalf("unexpired cooldowns should not occupy probe, probe = %d", state.ProbeItemID)
	}

	// 健康成员耗尽后按最早冷却到期者探测, 不按优先级; 到期条目晚于最早者也不能抢先。
	now := time.Now().UnixMilli()
	updateTestRoute(t, groupID, func(route *RouteState) {
		route.Cooldowns[1] = now - 1000
		route.Cooldowns[2] = now - 5000
		route.Cooldowns[3] = now + 60000
	})
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("probe should pick earliest expired cooldown B(2), got %d", got.ID)
	}
	state = RouteStateOf(group)
	if state.ProbeItemID != 2 || state.CurrentItemID != 0 {
		t.Fatalf("probe state = probe %d current %d, want only B(2) probed", state.ProbeItemID, state.CurrentItemID)
	}

	if got := pickGroupItem(group); got.ID != 0 {
		t.Fatalf("while probe is occupied pick = %d, want 0", got.ID)
	}
	if state = RouteStateOf(group); state.ProbeItemID != 2 {
		t.Fatalf("probe slot after concurrent pick = %d, want B(2)", state.ProbeItemID)
	}

	releaseRouteProbe(group, 2)
	if state = RouteStateOf(group); state.ProbeItemID != 0 {
		t.Fatalf("canceled probe should be released, probe = %d", state.ProbeItemID)
	}
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("after probe release pick = %d, want B(2) probed again", got.ID)
	}

	recordRouteSuccess(group, 2)
	state = RouteStateOf(group)
	if state.ProbeItemID != 0 {
		t.Fatalf("probe success should clear probe, probe = %d", state.ProbeItemID)
	}
	if _, ok := state.Cooldowns[2]; ok {
		t.Fatal("probe success should remove B from cooldowns")
	}
	if state.CurrentItemID != 2 {
		t.Fatalf("probe success current = %d, want recovered B(2)", state.CurrentItemID)
	}
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("after B recovery pick = %d, want healthy B(2)", got.ID)
	}
}

func TestAffinityExpiryAllowsNewHealthyHigherPriorityTakeover(t *testing.T) {
	const groupID = 105
	t.Cleanup(func() { ResetRouteState(groupID) })
	config := model.GroupRelayConfig{MemberMaxAttempts: 1, MemberCooldownSeconds: 60, MemberAffinitySeconds: 300}
	items := []model.GroupItem{
		{ID: 1, GroupID: groupID, ChannelGrantID: 1, Priority: 1},
		{ID: 2, GroupID: groupID, ChannelGrantID: 2, Priority: 2},
	}
	group := model.Group{
		ID:          groupID,
		Mode:        model.GroupModeFailover,
		RelayConfig: config,
		Items:       items,
	}
	if got := pickGroupItem(group); got.ID != 1 {
		t.Fatalf("initial pick = %d, want 1", got.ID)
	}
	if !recordRouteFailure(group, 1, 1) {
		t.Fatal("exhausted item 1 should enter cooldown")
	}
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("failover pick = %d, want 2", got.ID)
	}
	recordRouteSuccess(group, 2)
	state := RouteStateOf(group)
	if state.CurrentItemID != 2 || state.AffinityUntil == 0 {
		t.Fatalf("route state = current %d affinity %d, want current 2 with affinity", state.CurrentItemID, state.AffinityUntil)
	}

	stream := OpenRouteStream()
	defer CloseRouteStream(stream)

	// 亲和期内新增的未失败高优先级成员不抢走当前成员, 也不发布变更。
	group.Items = []model.GroupItem{
		{ID: 3, GroupID: groupID, ChannelGrantID: 3, Priority: 0},
		{ID: 1, GroupID: groupID, ChannelGrantID: 1, Priority: 1},
		{ID: 2, GroupID: groupID, ChannelGrantID: 2, Priority: 2},
	}
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("within affinity pick = %d, want current 2", got.ID)
	}
	select {
	case update := <-stream:
		t.Fatalf("within affinity pick published %+v", update)
	default:
	}

	// 亲和过期后按配置原顺序扫描健康成员, 新成员 3 接管并发布一次。
	updateTestRoute(t, groupID, func(route *RouteState) {
		route.AffinityUntil = time.Now().Add(-time.Minute).UnixMilli()
	})
	if got := pickGroupItem(group); got.ID != 3 {
		t.Fatalf("after affinity expiry pick = %d, want new healthy item 3", got.ID)
	}
	state = RouteStateOf(group)
	if state.CurrentItemID != 3 {
		t.Fatalf("after takeover current = %d, want 3", state.CurrentItemID)
	}
	select {
	case update := <-stream:
		if update.CurrentItemID != 3 {
			t.Fatalf("takeover update current = %d, want 3", update.CurrentItemID)
		}
	default:
		t.Fatal("takeover should publish route state")
	}

	// 亲和再次过期且仍命中同一当前项时不重复发布。
	updateTestRoute(t, groupID, func(route *RouteState) {
		route.AffinityUntil = time.Now().Add(-time.Minute).UnixMilli()
	})
	if got := pickGroupItem(group); got.ID != 3 {
		t.Fatalf("repeated pick = %d, want 3", got.ID)
	}
	select {
	case update := <-stream:
		t.Fatalf("same current pick published %+v", update)
	default:
	}
}

func TestProbeSuccessKeepsNewHealthyCurrent(t *testing.T) {
	const groupID = 106
	t.Cleanup(func() { ResetRouteState(groupID) })
	config := model.GroupRelayConfig{MemberMaxAttempts: 1, MemberCooldownSeconds: 60, MemberAffinitySeconds: 300}
	items := []model.GroupItem{
		{ID: 1, GroupID: groupID, ChannelGrantID: 1, Priority: 1},
		{ID: 2, GroupID: groupID, ChannelGrantID: 2, Priority: 2},
	}
	oldGroup := model.Group{
		ID:          groupID,
		Mode:        model.GroupModeFailover,
		RelayConfig: config,
		Items:       items,
	}

	// 请求发出时只见过成员 1,2; 探测期间新增成员 3 并已成为健康当前成员。
	cooldowns := map[int]int64{
		1: time.Now().Add(-time.Minute).UnixMilli(),
		2: time.Now().Add(-time.Minute).UnixMilli(),
	}
	routeMu.Lock()
	routes[groupID] = &RouteState{
		GroupID:       groupID,
		CurrentItemID: 3,
		ProbeItemID:   1,
		Cooldowns:     cooldowns,
	}
	routeMu.Unlock()

	recordRouteSuccess(oldGroup, 1)
	state := RouteStateOf(oldGroup)
	if state.ProbeItemID != 0 {
		t.Fatalf("probe success should clear probe, probe = %d", state.ProbeItemID)
	}
	if _, ok := state.Cooldowns[1]; ok {
		t.Fatal("probe success should recover item 1")
	}
	if state.CurrentItemID != 3 {
		t.Fatalf("probe success current = %d, want new healthy current 3", state.CurrentItemID)
	}
}

func TestPickGroupItemManualModeUnchanged(t *testing.T) {
	const groupID = 102
	t.Cleanup(func() { ResetRouteState(groupID) })
	config := model.GroupRelayConfig{MemberMaxAttempts: 2, MemberCooldownSeconds: 60, MemberAffinitySeconds: 300}
	items := []model.GroupItem{
		{ID: 1, GroupID: groupID, ChannelGrantID: 1, Priority: 1},
		{ID: 2, GroupID: groupID, ChannelGrantID: 2, Priority: 2},
	}
	group := model.Group{
		ID:           groupID,
		Mode:         model.GroupModeManual,
		ActiveItemID: 2,
		RelayConfig:  config,
		Items:        items,
	}

	// 即使同分组残留故障转移状态, 手动模式也只返回人工指定的成员。
	routeMu.Lock()
	routes[groupID] = &RouteState{
		GroupID:       groupID,
		CurrentItemID: 1,
		Cooldowns:     map[int]int64{2: time.Now().Add(time.Hour).UnixMilli()},
	}
	routeMu.Unlock()

	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("manual pick = %d, want active item 2 despite cooldowns", got.ID)
	}
	state := RouteStateOf(group)
	if state.CurrentItemID != 2 || state.ProbeItemID != 0 || len(state.Cooldowns) != 0 {
		t.Fatalf("manual route state = current %d probe %d cooldowns %d, want active item 2 and no failover state", state.CurrentItemID, state.ProbeItemID, len(state.Cooldowns))
	}
	if recordRouteFailure(group, 2, 2) {
		t.Fatal("manual mode should not cool down failed item")
	}
	recordRouteSuccess(group, 2)
	if got := pickGroupItem(group); got.ID != 2 {
		t.Fatalf("manual pick after success/failure = %d, want active item 2", got.ID)
	}
	group.ActiveItemID = 0
	if got := pickGroupItem(group); got.ID != 0 {
		t.Fatalf("manual pick without active item = %d, want 0", got.ID)
	}
	group.ActiveItemID = 99
	if got := pickGroupItem(group); got.ID != 0 {
		t.Fatalf("manual pick with missing active item = %d, want 0", got.ID)
	}
}

func TestFailoverStateIsolatedByGroup(t *testing.T) {
	const firstGroupID = 103
	const secondGroupID = 104
	t.Cleanup(func() {
		ResetRouteState(firstGroupID)
		ResetRouteState(secondGroupID)
	})
	newGroup := func(id int) model.Group {
		config := model.GroupRelayConfig{MemberMaxAttempts: 1, MemberCooldownSeconds: 60, MemberAffinitySeconds: 300}
		items := []model.GroupItem{
			{ID: 1, GroupID: id, ChannelGrantID: 1, Priority: 1},
			{ID: 2, GroupID: id, ChannelGrantID: 2, Priority: 2},
		}
		return model.Group{
			ID:          id,
			Mode:        model.GroupModeFailover,
			RelayConfig: config,
			Items:       items,
		}
	}
	firstGroup := newGroup(firstGroupID)
	secondGroup := newGroup(secondGroupID)

	if got := pickGroupItem(firstGroup); got.ID != 1 {
		t.Fatalf("first group initial pick = %d, want 1", got.ID)
	}
	if !recordRouteFailure(firstGroup, 1, 1) {
		t.Fatal("first group exhausted item 1 should enter cooldown")
	}
	if got := pickGroupItem(firstGroup); got.ID != 2 {
		t.Fatalf("first group failover pick = %d, want 2", got.ID)
	}

	if got := pickGroupItem(secondGroup); got.ID != 1 {
		t.Fatalf("second group initial pick = %d, want 1 without first group's cooldown", got.ID)
	}
	secondState := RouteStateOf(secondGroup)
	if secondState.CurrentItemID != 1 || len(secondState.Cooldowns) != 0 {
		t.Fatalf("second group state = current %d cooldowns %d, want current 1 and no cooldowns", secondState.CurrentItemID, len(secondState.Cooldowns))
	}

	ResetRouteState(firstGroupID)
	firstState := RouteStateOf(firstGroup)
	if firstState.CurrentItemID != 0 || len(firstState.Cooldowns) != 0 {
		t.Fatalf("first group state after reset = current %d cooldowns %d, want zeroed", firstState.CurrentItemID, len(firstState.Cooldowns))
	}
	if got := pickGroupItem(secondGroup); got.ID != 1 {
		t.Fatalf("second group pick after first group reset = %d, want 1", got.ID)
	}
}
