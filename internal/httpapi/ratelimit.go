package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/Ciryanna/Veyra/internal/store"
)

// rpmLimiter 是零依赖的进程内滑动窗口限流器（60 秒窗口，按 vkey_id 隔离）。
// 自用单节点网关无需引入 Redis；重启清零窗口对 RPM 限流可接受。
type rpmLimiter struct {
	mu      sync.Mutex
	buckets map[int64][]time.Time
}

func newRPMLimiter() *rpmLimiter {
	return &rpmLimiter{buckets: make(map[int64][]time.Time)}
}

// Allow 判断 vkeyID 在当前 60 秒滑动窗口内是否未超过 limit 次请求。
// 超限时返回 (false, retryAfterSeconds)。
func (l *rpmLimiter) Allow(vkeyID int64, limit int, now time.Time) (bool, int) {
	if limit <= 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-time.Minute)
	ts := l.buckets[vkeyID]
	keep := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	if len(keep) >= limit {
		l.buckets[vkeyID] = keep
		wait := int(keep[0].Add(time.Minute).Sub(now).Seconds()) + 1
		if wait < 1 {
			wait = 1
		}
		return false, wait
	}
	l.buckets[vkeyID] = append(keep, now)
	return true, 0
}

// vkeyGovernance 在认证通过后对推理端点执行按应用的速率限制与预算拦截。
// 0 = 不限制（零额外开销，直接放行）。
func (s *Server) vkeyGovernance(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		vk := CurrentVKey(r.Context())
		now := time.Now()

		if vk.RPMLimit > 0 {
			if ok, retryAfter := s.limiter.Allow(vk.ID, vk.RPMLimit, now); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
				s.writeAPIError(w, http.StatusTooManyRequests, "rate_limit_exceeded",
					fmt.Sprintf("应用 %s 已触发速率限制（%d RPM），请 %d 秒后重试",
						vk.AppName, vk.RPMLimit, retryAfter))
				return
			}
		}

		if vk.BudgetNano > 0 {
			since := store.BudgetPeriodStart(vk.BudgetPeriod, now)
			spent, err := s.st.VKeyCostSince(r.Context(), vk.ID, since)
			if err != nil {
				s.log.Error("查询应用预算失败", "app", vk.AppName, "err", err)
				s.writeAPIError(w, http.StatusInternalServerError, "budget_check_failed", "预算校验失败")
				return
			}
			if spent >= vk.BudgetNano {
				s.writeAPIError(w, http.StatusPaymentRequired, "budget_exceeded",
					fmt.Sprintf("应用 %s 已达 %s 预算上限（已用 $%.4f / 上限 $%.4f）",
						vk.AppName, vk.BudgetPeriod,
						store.NanoToUSD(spent), store.NanoToUSD(vk.BudgetNano)))
				return
			}
		}

		if vk.TeamID > 0 && vk.TeamBudgetNano > 0 {
			since := store.BudgetPeriodStart(vk.TeamBudgetPeriod, now)
			spent, err := s.st.TeamCostSince(r.Context(), vk.TeamID, since)
			if err != nil {
				s.log.Error("查询团队预算失败", "team", vk.TeamName, "app", vk.AppName, "err", err)
				s.writeAPIError(w, http.StatusInternalServerError, "team_budget_check_failed", "团队预算校验失败")
				return
			}
			if spent >= vk.TeamBudgetNano {
				s.writeAPIError(w, http.StatusPaymentRequired, "team_budget_exceeded",
					fmt.Sprintf("团队 %s 已达 %s 总预算上限（已用 $%.4f / 上限 $%.4f）",
						vk.TeamName, vk.TeamBudgetPeriod,
						store.NanoToUSD(spent), store.NanoToUSD(vk.TeamBudgetNano)))
				return
			}
		}

		next(w, r)
	}
}
