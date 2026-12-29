package middleware

import (
	"net/http"

	"github.com/bestruirui/octopus/internal/concurrency"
	"github.com/gin-gonic/gin"
)

const (
	contextKeyAPIKeyID             = "api_key_id"
	contextKeyAPIKeyMaxConcurrency = "api_key_max_concurrency"
)

type concurrencyErrorResponse struct {
	Type  string                 `json:"type"`
	Error concurrencyErrorDetail `json:"error"`
}

type concurrencyErrorDetail struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// APIKeyConcurrency 按 API Key 限制本进程内正在执行的请求数, 0 表示不限制。
// 计数覆盖一次完整的 c.Next (含排队、重试与流式响应), 请求结束即释放, 锁不跨越 c.Next。
// 接纳、释放与拦截计数统一交由 concurrency 包记录, 请求流程与错误响应保持不变。
func APIKeyConcurrency() gin.HandlerFunc {
	return func(c *gin.Context) {
		keyID := c.GetInt(contextKeyAPIKeyID)
		maxConcurrency := c.GetInt(contextKeyAPIKeyMaxConcurrency)

		if !concurrency.TryAcquire(keyID, maxConcurrency) {
			c.Header("Retry-After", "1")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, concurrencyErrorResponse{
				Type: "error",
				Error: concurrencyErrorDetail{
					Type:    "rate_limit_error",
					Message: "API key concurrency limit exceeded",
				},
			})
			return
		}
		defer concurrency.Release(keyID)

		c.Next()
	}
}
