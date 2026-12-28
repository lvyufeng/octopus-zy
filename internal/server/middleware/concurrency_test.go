package middleware

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func newConcurrencyTestRouter(handler gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		keyID, _ := strconv.Atoi(c.GetHeader("X-Test-Key-ID"))
		maxConcurrency, _ := strconv.Atoi(c.GetHeader("X-Test-Limit"))
		c.Set(contextKeyAPIKeyID, keyID)
		c.Set(contextKeyAPIKeyMaxConcurrency, maxConcurrency)
		c.Next()
	})
	router.POST("/relay", APIKeyConcurrency(), handler)
	return router
}

func newConcurrencyTestRequest(keyID, maxConcurrency int, block bool) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/relay", nil)
	req.Header.Set("X-Test-Key-ID", strconv.Itoa(keyID))
	req.Header.Set("X-Test-Limit", strconv.Itoa(maxConcurrency))
	if block {
		req.Header.Set("X-Test-Block", "1")
	}
	return req
}

func testConcurrencyHandler(entered chan<- struct{}, release <-chan struct{}) gin.HandlerFunc {
	return func(c *gin.Context) {
		entered <- struct{}{}
		if c.GetHeader("X-Test-Block") != "" {
			<-release
		}
		c.Status(http.StatusOK)
	}
}

func waitForConcurrencyHandlerEntered(t *testing.T, entered <-chan struct{}) {
	t.Helper()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for request to enter handler")
	}
}

func assertRateLimited(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	if recorder.Code != http.StatusTooManyRequests {
		t.Fatalf("expected status %d, got %d: %s", http.StatusTooManyRequests, recorder.Code, recorder.Body.String())
	}
	if got := recorder.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("expected Retry-After 1, got %q", got)
	}
	var body struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("expected JSON error body, got %v: %s", err, recorder.Body.String())
	}
	if body.Type != "error" {
		t.Fatalf("expected top-level type error, got %q", body.Type)
	}
	if body.Error.Type != "rate_limit_error" {
		t.Fatalf("expected error.type rate_limit_error, got %q", body.Error.Type)
	}
}

func assertNoInFlightAPIKeyRequests(t *testing.T, keyIDs ...int) {
	t.Helper()
	apiKeyConcurrencyMu.Lock()
	defer apiKeyConcurrencyMu.Unlock()
	for _, keyID := range keyIDs {
		if count, exists := apiKeyInFlight[keyID]; exists {
			t.Fatalf("expected in-flight entry for key %d to be deleted, got %d", keyID, count)
		}
	}
}

func TestAPIKeyConcurrencyBlocksSameKeyAndSeparateKey(t *testing.T) {
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() { close(release) })
	}
	defer releaseAll()

	router := newConcurrencyTestRouter(testConcurrencyHandler(entered, release))

	first := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, newConcurrencyTestRequest(1001, 1, true))
		first <- recorder
	}()
	waitForConcurrencyHandlerEntered(t, entered)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, newConcurrencyTestRequest(1001, 1, false))
	assertRateLimited(t, recorder)
	select {
	case <-entered:
		t.Fatal("same key request should not reach handler when limit is reached")
	default:
	}

	other := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, newConcurrencyTestRequest(1002, 1, true))
		other <- recorder
	}()
	waitForConcurrencyHandlerEntered(t, entered)

	releaseAll()
	if recorder := <-first; recorder.Code != http.StatusOK {
		t.Fatalf("expected first request status %d, got %d", http.StatusOK, recorder.Code)
	}
	if recorder := <-other; recorder.Code != http.StatusOK {
		t.Fatalf("expected other key request status %d, got %d", http.StatusOK, recorder.Code)
	}

	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, newConcurrencyTestRequest(1001, 1, false))
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected released key request status %d, got %d", http.StatusOK, recorder.Code)
	}
	assertNoInFlightAPIKeyRequests(t, 1001, 1002)
}

func TestAPIKeyConcurrencyUnlimitedAndOnlineAdjustment(t *testing.T) {
	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() { close(release) })
	}
	defer releaseAll()

	router := newConcurrencyTestRouter(testConcurrencyHandler(entered, release))

	done := make(chan *httptest.ResponseRecorder, 2)
	for i := 0; i < 2; i++ {
		go func() {
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, newConcurrencyTestRequest(2001, 0, true))
			done <- recorder
		}()
		waitForConcurrencyHandlerEntered(t, entered)
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, newConcurrencyTestRequest(2001, 1, false))
	assertRateLimited(t, recorder)
	select {
	case <-entered:
		t.Fatal("request should not reach handler after limit tightened to in-flight count")
	default:
	}

	releaseAll()
	for i := 0; i < 2; i++ {
		if recorder := <-done; recorder.Code != http.StatusOK {
			t.Fatalf("expected unlimited request status %d, got %d", http.StatusOK, recorder.Code)
		}
	}

	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, newConcurrencyTestRequest(2001, 1, false))
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected single request status %d, got %d", http.StatusOK, recorder.Code)
	}
	assertNoInFlightAPIKeyRequests(t, 2001)
}
