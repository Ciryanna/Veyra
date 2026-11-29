package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ErrCircuitOpen 表示对应 provider 的熔断器处于 Open（或 Half-Open 探测占用）状态，
// 请求被快速拒绝以避免堆积等待 60s ResponseHeaderTimeout。
var ErrCircuitOpen = errors.New("上游熔断器已打开")

// CircuitState 是单 provider 熔断器的三态。
type CircuitState int

const (
	CircuitClosed CircuitState = iota
	CircuitOpen
	CircuitHalfOpen
)

func (s CircuitState) String() string {
	switch s {
	case CircuitClosed:
		return "closed"
	case CircuitOpen:
		return "open"
	case CircuitHalfOpen:
		return "half-open"
	default:
		return "unknown"
	}
}

type providerCircuit struct {
	state      CircuitState
	failures   int
	openedAt   time.Time
	probeInFly bool
}

// CircuitBreaker 是按 provider 名隔离的零依赖进程内三态熔断器。
// 仅统计网络层错误与上游 502/503/504（绝不把 4xx 客户端错误计入熔断）。
type CircuitBreaker struct {
	threshold int
	cooldown  time.Duration
	now       func() time.Time

	mu     sync.Mutex
	states map[string]*providerCircuit
}

// NewCircuitBreaker 构造熔断器。threshold <= 0 表示关闭熔断（所有调用直接放行）。
func NewCircuitBreaker(threshold int, cooldown time.Duration) *CircuitBreaker {
	if cooldown <= 0 {
		cooldown = 30 * time.Second
	}
	return &CircuitBreaker{
		threshold: threshold,
		cooldown:  cooldown,
		now:       time.Now,
		states:    make(map[string]*providerCircuit),
	}
}

// Allow 判断本次调用是否允许发往指定 provider。
// 处于 Open 且未过冷却期时返回 ErrCircuitOpen；冷却到期进入 Half-Open，
// 仅放行 1 个探测请求，其余并发请求仍返回 ErrCircuitOpen。
func (cb *CircuitBreaker) Allow(provider string) error {
	if cb == nil || cb.threshold <= 0 || provider == "" {
		return nil
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()

	c, ok := cb.states[provider]
	if !ok {
		return nil
	}
	switch c.state {
	case CircuitClosed:
		return nil
	case CircuitOpen:
		if cb.now().Sub(c.openedAt) >= cb.cooldown {
			c.state = CircuitHalfOpen
			c.probeInFly = true
			return nil
		}
		return fmt.Errorf("%w: provider %s 暂时不可用", ErrCircuitOpen, provider)
	case CircuitHalfOpen:
		if c.probeInFly {
			return fmt.Errorf("%w: provider %s 正在半开探测", ErrCircuitOpen, provider)
		}
		c.probeInFly = true
		return nil
	default:
		return nil
	}
}

// RecordResult 按上游调用结果推进状态机。
// 仅网络层错误（不含客户端主动 context.Canceled）以及 HTTP 502/503/504 计为失败；
// 其余 HTTP 响应（包括 2xx 与 4xx）均证明上游可达，视为成功并恢复 Closed。
func (cb *CircuitBreaker) RecordResult(provider string, statusCode int, err error) {
	if cb == nil || cb.threshold <= 0 || provider == "" {
		return
	}
	if err != nil && errors.Is(err, context.Canceled) {
		cb.releaseProbe(provider)
		return
	}
	if isCircuitFailure(statusCode, err) {
		cb.recordFailure(provider)
		return
	}
	cb.recordSuccess(provider)
}

func isCircuitFailure(statusCode int, err error) bool {
	if err != nil {
		return true
	}
	switch statusCode {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func (cb *CircuitBreaker) recordFailure(provider string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	c, ok := cb.states[provider]
	if !ok {
		c = &providerCircuit{state: CircuitClosed}
		cb.states[provider] = c
	}
	if c.state == CircuitHalfOpen {
		c.state = CircuitOpen
		c.openedAt = cb.now()
		c.probeInFly = false
		c.failures = cb.threshold
		return
	}
	c.failures++
	if c.failures >= cb.threshold {
		c.state = CircuitOpen
		c.openedAt = cb.now()
		c.probeInFly = false
	}
}

func (cb *CircuitBreaker) recordSuccess(provider string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	c, ok := cb.states[provider]
	if !ok {
		return
	}
	c.state = CircuitClosed
	c.failures = 0
	c.probeInFly = false
	c.openedAt = time.Time{}
}

func (cb *CircuitBreaker) releaseProbe(provider string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if c, ok := cb.states[provider]; ok && c.state == CircuitHalfOpen {
		c.probeInFly = false
	}
}

// State 返回指定 provider 当前熔断状态（供测试与可观测诊断）。
func (cb *CircuitBreaker) State(provider string) CircuitState {
	if cb == nil || cb.threshold <= 0 || provider == "" {
		return CircuitClosed
	}
	cb.mu.Lock()
	defer cb.mu.Unlock()

	c, ok := cb.states[provider]
	if !ok {
		return CircuitClosed
	}
	return c.state
}
