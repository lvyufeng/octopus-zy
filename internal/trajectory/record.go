package trajectory

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// SessionHeader 是 Claude Code 在每个请求上带的会话标识头。
const SessionHeader = "x-claude-code-session-id"

// Record 是一次完整往返在轨迹文件里的一行。
// 字段与 mitmproxy 收集脚本保持一致，这样同一套分析脚本可以直接读两边的产物：
// request 是客户端原始请求体，response 是模型这一轮的完整回复（流式已重组）。
type Record struct {
	Request  json.RawMessage `json:"request"`
	Response json.RawMessage `json:"response"`
	FlowID   string          `json:"flow_id"`
	Duration float64         `json:"duration"`
}

// Input 是构造一条记录所需的原始材料，全部来自 relay 已有的状态。
type Input struct {
	// RequestBody 是客户端发来的原始请求体，未经归一化。
	RequestBody []byte
	// ResponseBody 是写回客户端的响应体；流式场景下由 relay 聚合后传入。
	ResponseBody []byte
	// Headers 是客户端请求头，用于提取会话 ID。
	Headers http.Header
	// FlowID 标识本次往返。
	FlowID string
	// Duration 是本次往返耗时。
	Duration time.Duration
}

// SessionID 返回请求头里的 Claude Code 会话 ID，未携带时返回空串。
func (in Input) SessionID() string {
	if in.Headers == nil {
		return ""
	}
	return strings.TrimSpace(in.Headers.Get(SessionHeader))
}

// newRecord 把一次往返组装成可写入的记录。
// 请求体和响应体都必须是合法 JSON：轨迹文件的每一行本身是一个 JSON 对象，
// 内嵌非法片段会让整行无法解析，宁可丢掉这一条也不要写出坏行。
func newRecord(in Input) (Record, error) {
	if !json.Valid(in.RequestBody) {
		return Record{}, fmt.Errorf("request body is not valid json")
	}
	if !json.Valid(in.ResponseBody) {
		return Record{}, fmt.Errorf("response body is not valid json")
	}

	return Record{
		Request:  json.RawMessage(in.RequestBody),
		Response: json.RawMessage(in.ResponseBody),
		FlowID:   in.FlowID,
		// mitmproxy 版本的 duration 以秒为单位，这里保持一致而不是改用毫秒。
		Duration: in.Duration.Seconds(),
	}, nil
}

// marshalLine 把记录序列化成一行 JSONL（含结尾换行）。
func marshalLine(rec Record) ([]byte, error) {
	encoded, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
