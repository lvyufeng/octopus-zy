package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/gin-contrib/sse"
	"github.com/gin-gonic/gin"
	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm/transformer/anthropic"
	"github.com/looplj/axonhub/llm/transformer/openai"
	"github.com/looplj/axonhub/llm/transformer/openai/responses"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Forward 按客户端协议承载一个请求的完整转发过程: 解析请求, 定位分组, 循环选目标请求上游, 直至提交响应或请求结束。
func Forward(format llm.APIFormat) gin.HandlerFunc {
	// 客户端协议同时定出入站转换器和请求协议位: 后者随请求状态推给界面, 也是每轮选择上游协议的首选。
	var inbound transformer.Inbound
	requestProtocol := model.ProtocolOpenAIChatCompletion
	switch format {
	case llm.APIFormatOpenAIResponse:
		inbound = responses.NewInboundTransformer()
		requestProtocol = model.ProtocolOpenAIResponse
	case llm.APIFormatAnthropicMessage:
		inbound = anthropic.NewInboundTransformer()
		requestProtocol = model.ProtocolAnthropicMessage
	default:
		inbound = openai.NewInboundTransformer()
	}

	return func(c *gin.Context) {
		// 完整读取客户端请求, 正文先登记到请求状态, 后续每轮直接改写为当前目标请求。
		raw, err := httpclient.ReadHTTPRequest(c.Request)
		if err != nil {
			rejectRequest(c, inbound, err)
			return
		}

		// 此处只读取选组和分流所需字段; 完整协议校验由同协议上游或跨协议 pipeline 完成。
		var metadata struct {
			Model     string `json:"model"`  // 客户端请求的分组名称。
			Streaming bool   `json:"stream"` // 客户端是否请求流式响应。
		}
		if err := json.Unmarshal(raw.Body, &metadata); err != nil {
			rejectRequest(c, inbound, err)
			return
		}

		// API Key 限定了模型范围时只放行范围内的模型, 为空表示不限制。
		if allowed, ok := c.Get("supported_models"); ok {
			if names, _ := allowed.([]string); len(names) > 0 && !slices.Contains(names, metadata.Model) {
				rejectRequest(c, inbound, errors.New("model not supported by this api key"))
				return
			}
		}

		// 客户端请求的模型名称即分组名称; 分组不存在说明模型名错误, 等待也不会出现该分组。
		// 分组主键随请求状态一并登记, 界面由此可直接按主键取分组而不必按名称回查。
		group, err := op.GroupGetByName(metadata.Model)
		if err != nil {
			rejectRequest(c, inbound, errors.New("model not found"))
			return
		}

		// 登记进程内请求状态, 返回的记录是后续全部状态写入和前端可视化推送的入口。
		// 入站转换器统一解析各协议的思考等级; 解析失败仍由原有转发流程处理请求。
		reasoningEffort := ""
		if parsed, parseErr := inbound.TransformRequest(c.Request.Context(), raw); parseErr == nil {
			reasoningEffort = parsed.ReasoningEffort
		}
		request := newRequestState(c.Request.Context(), metadata.Model, reasoningEffort, group.ID, requestProtocol, string(raw.Body), c.GetInt("api_key_id"))
		ctx := request.requestCtx
		var hint routeHint
		var identified bool
		meter := routingMeter{started: request.StartedAt, last: RoutingSample{GroupID: group.ID}}
		defer meter.finish()
		// Freeze the safety envelope for this request, even if the group is edited.
		policy := group.RelayConfig
		model.NormalizeGroupRelayConfig(&policy)
		guarded := policy.GuardedRouting && group.Mode != model.GroupModeManual
		estimated := (len(raw.Body) + 2) / 3
		hint.guard = guarded
		hint.long = estimated >= policy.LongContextTokens
		hint.cheap = !hint.long && estimated <= 2048
		deadline := request.StartedAt.Add(time.Duration(policy.RetryBudgetSeconds) * time.Second)
		var lastFailure upstreamFailure
		var limitedUntil time.Time
		budgetFailure := func() {
			code := http.StatusServiceUnavailable
			if lastFailure.code == 429 {
				code = 429
				c.Header("Retry-After", retrySeconds(time.Until(limitedUntil)))
			}
			if !time.Now().Before(deadline) {
				code = http.StatusGatewayTimeout
			}
			failAdmission(c, request, code, "overloaded_error", "Upstream retry budget exhausted")
		}
		waitFor := func(seconds int) bool {
			delay := time.Duration(seconds) * time.Second
			if guarded && time.Until(deadline) <= delay {
				budgetFailure()
				return false
			}
			started := time.Now()
			ok := request.wait(ctx, seconds)
			meter.backoff += time.Since(started)
			return ok
		}
		var capacityDeadline time.Time
		var release func()
		releaseSlot := func() {
			if release != nil {
				release()
				release = nil
			}
		}
		defer releaseSlot()
		failedItemID := 0 // 当前累计连续失败次数的成员 ID。
		failures := 0     // 该成员包含首次请求的连续失败次数。

		for {
			releaseSlot()
			if ctx.Err() != nil {
				request.markCanceled(ctx.Err(), "", nil)
				return
			}

			// 分组配置和成员随时可改, 故每轮重新读取; 分组被删除时等待它重新出现。
			if guarded && (meter.attempts >= policy.MaxTotalAttempts || !time.Now().Before(deadline)) {
				budgetFailure()
				return
			}
			group, err = op.GroupGetByName(metadata.Model)
			if err != nil {
				if !waitFor(model.DefaultGroupRelayConfig().MemberRetryIntervalSeconds) {
					return
				}
				continue
			}

			if guarded {
				if group.Mode == model.GroupModeManual || !group.RelayConfig.GuardedRouting || group.ID != request.GroupID {
					failAdmission(c, request, 503, "overloaded_error", "Route changed during retry")
					return
				}
				model.NormalizeGroupRelayConfig(&group.RelayConfig)
			}
			if (group.Mode == model.GroupModeSmart || guarded) && !identified {
				hint.session = sessionKey(c.Request.Header, raw.Body, requestProtocol, request.apiKeyID)
				if requestProtocol == model.ProtocolOpenAIResponse {
					if prev := gjson.GetBytes(raw.Body, "previous_response_id").Str; prev != "" {
						hint.previous = hintDigest(request.apiKeyID, requestProtocol, "response", prev)
					}
				}
				identified = true
			}
			hint.attempts = meter.attempts
			choice := reserveRoute(group, hint)
			release = choice.release
			item := choice.item
			if choice.missingResponse {
				failAdmission(c, request, http.StatusConflict, "invalid_request_error", "Previous response route unavailable. Resubmit the conversation without previous_response_id.")
				return
			}
			if !choice.blockedUntil.IsZero() {
				delay := time.Until(choice.blockedUntil)
				if delay <= 0 {
					continue
				}
				if capacityDeadline.IsZero() {
					capacityDeadline = time.Now().Add(time.Duration(policy.CapacityWaitSeconds) * time.Second)
				}
				if choice.item.ID == 0 || choice.blockedUntil.After(capacityDeadline) || !choice.blockedUntil.Before(deadline) {
					c.Header("Retry-After", retrySeconds(delay))
					failAdmission(c, request, 429, "rate_limit_error", "Upstream credential rate limited")
					return
				}
				started := time.Now()
				select {
				case <-ctx.Done():
					request.markCanceled(ctx.Err(), "", nil)
					return
				case <-time.After(delay):
				}
				meter.backoff += time.Since(started)
				continue
			}
			if choice.ready != nil {
				request.waitingFor(choice)
				if capacityDeadline.IsZero() {
					seconds := group.RelayConfig.CapacityWaitSeconds
					if seconds < 1 {
						seconds = model.DefaultGroupRelayConfig().CapacityWaitSeconds
					}
					capacityDeadline = time.Now().Add(time.Duration(seconds) * time.Second)
				}
				remaining := time.Until(capacityDeadline)
				if guarded {
					remaining = min(remaining, time.Until(deadline))
				}
				if remaining <= 0 {
					c.Header("Retry-After", "1")
					failAdmission(c, request, http.StatusTooManyRequests, "rate_limit_error", "Channel concurrency limit exceeded")
					return
				}
				// A slot release wakes waiters immediately. Recheck periodically
				// for edits to limits, membership or routing mode.
				// Only this real select wait counts as queued on the channel,
				// including waits caused by a full upstream credential; backoff
				// and cooldown waits above are not counted.
				queuedAt := time.Now()
				if !waitChannelQueue(ctx, item.ChannelID, choice.ready, min(remaining, time.Second)) {
					meter.wait += time.Since(queuedAt)
					request.markCanceled(ctx.Err(), "", nil)
					return
				}
				meter.wait += time.Since(queuedAt)
				continue
			}
			capacityDeadline = time.Time{}
			if item.ID == 0 {
				request.waitingFor(routeChoice{})
				if group.Mode == model.GroupModeSmart || guarded {
					c.Header("Retry-After", "1")
					failAdmission(c, request, http.StatusServiceUnavailable, "overloaded_error", "No healthy channel available")
					return
				}
				if !waitFor(group.RelayConfig.MemberRetryIntervalSeconds) {
					return
				}
				continue
			}

			// 成员指向的授权缺失, 凭据被停用或两侧已被删除时等待, 该成员可能很快被改回可用配置。
			// ChannelGrantGet 一次校验齐这几种情况, 取到的授权必然可直接转发, 无需再逐项检查。
			grant, err := op.ChannelGrantGet(item.ChannelGrantID)
			if err != nil {
				releaseSlot()
				releaseRouteProbe(group, item.ID)
				if !waitFor(group.RelayConfig.MemberRetryIntervalSeconds) {
					return
				}
				continue
			}
			if grant.ChannelKeyID != choice.keyID || grant.ChannelModelID != choice.modelID {
				releaseRouteProbe(group, item.ID)
				failAdmission(c, request, 503, "overloaded_error", "Upstream grant changed")
				return
			}
			channelModel := grant.ChannelModel
			channelKey := grant.ChannelKey

			// 成员指向的渠道已被删除时同样等待, 该成员可能很快被改回可用渠道。
			channel, err := op.ChannelGet(channelModel.ChannelID)
			if err != nil {
				releaseSlot()
				releaseRouteProbe(group, item.ID)
				if !waitFor(group.RelayConfig.MemberRetryIntervalSeconds) {
					return
				}
				continue
			}

			// 将分组成员配置的真实模型写入本轮上游请求。
			raw.Body, err = sjson.SetBytes(raw.Body, "model", channelModel.Name)
			if err != nil {
				request.markFailed(err, "", nil)
				rejectRequest(c, inbound, err)
				return
			}
			// OpenAI Chat 流式响应需显式要求上游在末尾附带用量。
			if metadata.Streaming && format == llm.APIFormatOpenAIChatCompletion {
				raw.Body, err = sjson.SetBytes(raw.Body, "stream_options.include_usage", true)
				if err != nil {
					request.markFailed(err, "", nil)
					rejectRequest(c, inbound, err)
					return
				}
			}

			// 在渠道授权支持的协议内选出本轮上游协议, 按该协议的路径与授权绑定的凭据构造出站转换器。
			// 先于登记本轮目标: 选中的协议是本轮目标的一部分, 需与渠道和模型一并推给界面。
			outbound, targetProtocol, passthrough, err := buildOutbound(channel, grant, *channelKey, requestProtocol)

			// 为本轮上游调用建立独立取消入口并登记当前目标; 取消原因用于区分人工中止与响应超时。
			roundCtx, cancelRoundCause := context.WithCancelCause(ctx)
			// 人工中止和本轮完成都使用普通 canceled 原因, 超时回调则写入具体的超时错误。
			cancelRound := func() {
				cancelRoundCause(context.Canceled)
			}
			meter.begin(choice)
			request.startRound(choice, cancelRound, channel.Name+" · "+channelKey.Name, channelModel.Name, targetProtocol)

			roundStartedAt := time.Now() // 本轮上游调用的开始时间, 用于统计首个有效响应耗时。

			// 请求上游并等待首个有效响应: 非流式等待完整响应, 流式暂存启动事件直到输出开始或成功结束。
			// 同协议渠道原样直通, 跨协议渠道经转换后请求; 此时尚未写给客户端, 失败仍可换目标重试。
			var result *upstreamResponse
			if err == nil {
				timeoutSeconds := group.RelayConfig.MemberNonStreamResponseTimeoutSeconds // 非流式等待完整响应, 流式分支限制首个可提交响应的等待时间。
				timeoutErr := errors.New("upstream non-stream response timeout")          // 具体错误用于区分超时与人工中止。
				if metadata.Streaming {
					timeoutSeconds = group.RelayConfig.MemberStreamFirstEventTimeoutSeconds
					timeoutErr = errors.New("upstream stream first event timeout")
				}
				// 计时器取消本轮上下文, 让等待 HTTP 响应或暂存启动事件的调用及时返回。
				timeout := time.Duration(timeoutSeconds) * time.Second
				if guarded {
					timeout = min(timeout, time.Until(deadline))
				}
				timeoutTimer := time.AfterFunc(timeout, func() {
					cancelRoundCause(timeoutErr)
				})
				// 客户端与渠道协议一致时直接透传, 其余组合通过 pipeline 转换。
				if passthrough {
					result, err = sendPassthrough(roundCtx, format, raw, channel, outbound, metadata.Streaming, channelModel.Name)
				} else {
					result, err = sendConverted(roundCtx, format, raw, channel, outbound, metadata.Streaming)
				}
				// A complete response can race the timer. Do not replay an already
				// successful prefill merely because the timer callback also ran.
				expired := !timeoutTimer.Stop()
				if expired && err != nil {
					cancelRoundCause(timeoutErr)
				}
				if err != nil && context.Cause(roundCtx) == timeoutErr {
					err = timeoutErr
					// Close a partial response returned together with an error.
					if result != nil && result.events != nil {
						result.events.Close()
						if result.closeIdle != nil {
							result.closeIdle()
						}
					}
				}
			}

			if err != nil {
				// 记录本轮上游调用已经结束及其失败原因。
				category := "error"
				if context.Cause(roundCtx) == context.Canceled || ctx.Err() != nil {
					category = "interrupted"
				} else if context.Cause(roundCtx) != nil || errors.Is(err, context.DeadlineExceeded) {
					category = "timeout"
				}
				failure := classifyFailure(err, category == "timeout")
				if category != "interrupted" {
					category = failure.reason
					lastFailure = failure
				}
				if category != "interrupted" && failure.code >= 400 && failure.code <= 599 {
					meter.last.UpstreamStatus = failure.code
				}
				meter.finishRound(category, nil, "")
				request.finishRound(err.Error(), category)
				// 父上下文结束说明客户端已经取消, 归还探测占用并以取消终态结束请求。
				if ctx.Err() != nil {
					releaseRouteProbe(group, item.ID)
					request.markCanceled(ctx.Err(), "", nil)
					return
				}
				// 仅人工中止本轮时不计失败也不等待; 响应超时属于真实失败并消耗尝试次数。
				if context.Cause(roundCtx) == context.Canceled {
					releaseRouteProbe(group, item.ID)
					continue
				}
				cancelRound()
				// 本轮真实失败只计入当前渠道和成员, 客户端取消与人工中止不计为渠道故障。
				metrics := model.StatsMetrics{WaitTime: time.Since(roundStartedAt).Milliseconds(), RequestFailed: 1}
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)

				// 成员改变时重新开始累计该成员在本请求内的连续失败次数。
				if failedItemID == item.ID {
					failures++
				} else {
					failedItemID = item.ID
					failures = 1
				}
				// 达到总尝试次数时成员进入冷却并立即重新选路, 否则等待后重试。
				if guarded && failure.reason == "client" {
					releaseRouteProbe(group, item.ID)
					failAdmission(c, request, failure.code, "invalid_request_error", "Upstream rejected the request. Check parameters and context length.")
					return
				}
				var cooled bool
				if guarded {
					cooled = choice.penalize(group, failure, failures)
					if failure.code == 429 {
						routeMu.Lock()
						if p := penalties[choice.scope(false)]; p != nil {
							limitedUntil = p.until
						}
						routeMu.Unlock()
					}
					releaseRouteProbe(group, item.ID)
				} else {
					cooled = recordRouteFailure(group, item.ID, failures)
				}
				if cooled {
					hint.retry = 0
					continue
				}
				hint.retry = item.ID
				releaseSlot()
				if !waitFor(group.RelayConfig.MemberRetryIntervalSeconds) {
					return
				}
				continue
			}
			// 记录本轮已经取得可提交的上游响应。
			request.finishRound("", "")
			// 请求级取消可能与上游成功同时到达, 此时不应提交响应或继续重试。
			if ctx.Err() != nil {
				releaseRouteProbe(group, item.ID)
				if result.events != nil {
					result.events.Close()
				}
				if result.closeIdle != nil {
					result.closeIdle()
				}
				cancelRound()
				request.markCanceled(ctx.Err(), "", result.usage)
				return
			}
			roundWaitTime := time.Since(roundStartedAt).Milliseconds() // 流式响应统计到启动事件可以提交为止。
			// 上游成功后解除该成员的冷却与探测占用, 并按路由配置开始亲和。
			choice.succeeded()
			recordRouteSuccess(group, item.ID)
			noteRouteSuccess(group, item, time.Since(roundStartedAt))
			rememberResponse := func(data []byte, path string) {
				if (group.Mode != model.GroupModeSmart && !guarded) || requestProtocol != model.ProtocolOpenAIResponse {
					return
				}
				if id := gjson.GetBytes(data, path).Str; id != "" {
					scope := sessionScope{group.ID, hintDigest(request.apiKeyID, requestProtocol, "response", id)}
					routeMu.Lock()
					if pin := bindLocked(scope, item, time.Now()); pin != nil {
						pin.warm = true
						pin.keyID = choice.keyID
					}
					routeMu.Unlock()
				}
			}
			// 同协议透传时原样返回上游响应头; 跨协议响应没有需要透传的响应头。
			for key, values := range result.header {
				c.Writer.Header()[key] = values
			}

			// 非流式响应已经完整取得, 提交后一次写给客户端。
			if !metadata.Streaming {
				cancelRound()
				if c.Writer.Header().Get("Content-Type") == "" {
					c.Header("Content-Type", "application/json")
				}
				// 非流式响应已有完整用量, 本轮渠道和成员统计可在提交前一次完成。
				metrics := usageMetrics(channelModel.Name, result.usage)
				metrics.WaitTime = roundWaitTime
				metrics.RequestSuccess = 1
				_ = op.ChannelStatsUpdate(channel.ID, metrics)
				_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
				_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
				meter.finishRound("", result.usage, channelModel.Name)
				rememberResponse(result.body, "id")
				request.markCommitted(false)
				n, err := c.Writer.Write(result.body)
				if err == nil && n != len(result.body) {
					err = io.ErrShortWrite
				}
				if err != nil {
					if ctx.Err() != nil {
						request.markCanceled(ctx.Err(), string(result.body), result.usage)
					} else {
						request.markFailed(err, string(result.body), result.usage)
					}
					return
				}
				request.markSucceeded(string(result.body), result.usage)
				return
			}

			// 首帧提交后仍需逐个事件判断协议终态: 上游发出结束事件后未必立即关闭响应体, 继续读取会一直阻塞到
			// 客户端断开, 从而把已完整交付的响应误判为 context canceled。
			if c.Writer.Header().Get("Content-Type") == "" {
				c.Header("Content-Type", "text/event-stream")
			}
			var encoded bytes.Buffer
			var chunks []*httpclient.StreamEvent
			event := result.first
			last := result.last // 已转发的最后一个事件是否已按客户端协议结束整个响应流。
			committed := false
			for {
				if event != nil {
					if last || len(chunks) == 0 {
						rememberResponse(event.Data, "response.id")
					}
					chunks = append(chunks, event)
					// 每个事件计一个输出字符供日志页展示, 按节流间隔发布。
					request.addOutput()
					encoded.Reset()
					if encodeErr := sse.Encode(&encoded, sse.Event{Id: event.LastEventID, Event: event.Type, Data: event.Data}); encodeErr != nil {
						err = encodeErr
						break
					}
					if !committed {
						meter.last.FirstMS = time.Since(request.StartedAt).Milliseconds()
						meter.last.FirstCount = 1
						request.markCommitted(true)
						committed = true
					}
					n, writeErr := c.Writer.Write(encoded.Bytes())
					if writeErr == nil && n != encoded.Len() {
						writeErr = io.ErrShortWrite
					}
					if writeErr != nil {
						err = writeErr
						break
					}
					c.Writer.Flush()
				}
				if last {
					break
				}
				if !result.events.Next() {
					err = result.events.Err()
					break
				}
				event = result.events.Current()
				// 已提交的响应不能再换目标重试, 结束事件自身携带的失败原样转发给客户端, 并在转发后作为本请求终态。
				last, err = inspectStreamEvent(format, event)
			}
			request.finishStream()
			result.events.Close()
			// 事件流已读完, 渠道专用代理的独占连接池到此归还。
			if result.closeIdle != nil {
				result.closeIdle()
			}
			cancelRound()
			releaseSlot()
			// 使用客户端协议转换器聚合已转发事件, 统一取得最终响应正文和用量。
			responseBody, meta, aggregateErr := inbound.AggregateStreamChunks(context.WithoutCancel(ctx), chunks)
			if aggregateErr == nil {
				result.usage = meta.Usage
			}
			// 流式响应结束并聚合出用量后, 按最终结果完成本轮渠道和成员统计。
			metrics := usageMetrics(channelModel.Name, result.usage)
			metrics.WaitTime = roundWaitTime
			reason := ""
			if err != nil && ctx.Err() != nil {
				reason = "interrupted"
			} else if err != nil {
				reason = classifyFailure(err, false).reason
			}
			meter.finishRound(reason, result.usage, channelModel.Name)
			if err == nil {
				metrics.RequestSuccess = 1
			} else {
				metrics.RequestFailed = 1
			}
			_ = op.ChannelStatsUpdate(channel.ID, metrics)
			_ = op.ChannelModelStatsUpdate(channelModel.ID, metrics)
			_ = op.ChannelKeyStatsUpdate(channelKey.ID, metrics)
			if err != nil {
				if ctx.Err() != nil {
					request.markCanceled(ctx.Err(), string(responseBody), result.usage)
				} else {
					request.markFailed(err, string(responseBody), result.usage)
				}
				return
			}
			request.markSucceeded(string(responseBody), result.usage)
			return
		}
	}
}

func failAdmission(c *gin.Context, r *RequestState, status int, typ, message string) {
	r.markFailed(errors.New(message), "", nil)
	c.AbortWithStatusJSON(status, gin.H{"type": "error", "error": gin.H{"type": typ, "message": message}})
}

// rejectRequest 以客户端协议的错误格式返回请求级失败, 用于尚未登记状态因而无需定稿的请求。
func rejectRequest(c *gin.Context, inbound transformer.Inbound, err error) {
	response := inbound.TransformError(c.Request.Context(), &llm.ResponseError{
		StatusCode: http.StatusBadRequest,
		Detail:     llm.ErrorDetail{Message: err.Error(), Type: "invalid_request_error"},
	})
	c.Data(response.StatusCode, "application/json", response.Body)
	c.Abort()
}

func retrySeconds(d time.Duration) string {
	return strconv.Itoa(max(1, int((d+time.Second-1)/time.Second)))
}
