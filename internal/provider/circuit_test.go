package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCircuitBreakerStateMachine(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	cb := NewCircuitBreaker(3, 30*time.Second)
	cb.now = func() time.Time { return now }

	// 4xx 绝不触发熔断
	for i := 0; i < 10; i++ {
		if err := cb.Allow("openai"); err != nil {
			t.Fatalf("4xx 不应触发熔断: %v", err)
		}
		cb.RecordResult("openai", http.StatusBadRequest, nil)
	}
	if cb.State("openai") != CircuitClosed {
		t.Fatalf("400 后期望 Closed，实际 %s", cb.State("openai"))
	}

	// 连续 3 次 502/503/504 触发 Open
	for _, code := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		if err := cb.Allow("openai"); err != nil {
			t.Fatalf("达到阈值前应放行: %v", err)
		}
		cb.RecordResult("openai", code, nil)
	}
	if cb.State("openai") != CircuitOpen {
		t.Fatalf("连续 3 次 502/503/504 后期望 Open，实际 %s", cb.State("openai"))
	}
	if err := cb.Allow("openai"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Open 状态期望 ErrCircuitOpen，实际 %v", err)
	}
	// 其他 provider 互不影响
	if err := cb.Allow("deepseek"); err != nil {
		t.Fatalf("隔离 provider 不应受影响: %v", err)
	}

	// 冷却到期 -> Half-Open 仅放行 1 个探测请求
	now = now.Add(30 * time.Second)
	if err := cb.Allow("openai"); err != nil {
		t.Fatalf("冷却后首个探测请求应放行: %v", err)
	}
	if cb.State("openai") != CircuitHalfOpen {
		t.Fatalf("探测中期望 Half-Open，实际 %s", cb.State("openai"))
	}
	if err := cb.Allow("openai"); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("Half-Open 并发第二个请求应被拒: %v", err)
	}

	// 客户端主动取消探测只释放探测槽，不重新打开
	cb.RecordResult("openai", 0, context.Canceled)
	if err := cb.Allow("openai"); err != nil {
		t.Fatalf("释放探测槽后应允许新探测: %v", err)
	}

	// 探测失败 -> 重新 Open
	cb.RecordResult("openai", http.StatusBadGateway, nil)
	if cb.State("openai") != CircuitOpen {
		t.Fatalf("探测失败后期望重新 Open，实际 %s", cb.State("openai"))
	}

	// 再次冷却 -> 探测成功 -> 恢复 Closed
	now = now.Add(30 * time.Second)
	if err := cb.Allow("openai"); err != nil {
		t.Fatalf("二次冷却后应放行探测: %v", err)
	}
	cb.RecordResult("openai", http.StatusOK, nil)
	if cb.State("openai") != CircuitClosed {
		t.Fatalf("探测成功后期望 Closed，实际 %s", cb.State("openai"))
	}
}

func TestClientRetryBeforeFirstByteOnly(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			// 首字节前直接劫持并关闭连接，模拟瞬时传输层断开
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("不支持 Hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	client := NewClientWithOptions(ClientOptions{
		RetryMax:     1,
		RetryBackoff: 10 * time.Millisecond,
	})
	resp, err := client.Do(context.Background(), http.MethodPost, srv.URL, "sk-k", []byte(`{"hi":1}`))
	if err != nil {
		t.Fatalf("首字节前断连重试 1 次应成功: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", resp.StatusCode)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("期望上游收到 2 次请求（1 次失败 + 1 次重试），实际 %d", got)
	}

	// 已返回 HTTP 502 时绝不重试，避免重复扣费
	var statusHits atomic.Int32
	srv502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		statusHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		io.WriteString(w, `bad gateway`)
	}))
	defer srv502.Close()

	resp2, err := client.Do(context.Background(), http.MethodPost, srv502.URL, "sk-k", []byte(`{"hi":1}`))
	if err != nil {
		t.Fatalf("收到 502 不应返回 error: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusBadGateway || statusHits.Load() != 1 {
		t.Fatalf("已返回 502 绝不应重试: status=%d hits=%d", resp2.StatusCode, statusHits.Load())
	}
}
