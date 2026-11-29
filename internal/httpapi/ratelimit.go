package httpapi

import (
	"context"
	"fmt"
	"net/http"

	"github.com/Ciryanna/Veyra/internal/store"
)

// vkeyGovernance 在认证通过后对推理端点执行：
// 1. 提取已登记的 X-Veyra-<key> 统计维度标签并剥离全部 X-Veyra-* 请求头；
// 2. 单 Key 四维预算（每日/每周/每月/累计）与团队共享预算拦截。
func (s *Server) vkeyGovernance(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if tags := s.extractAndStripDimensions(r); len(tags) > 0 {
			r = r.WithContext(context.WithValue(r.Context(), tagsCtxKey, tags))
		}
		vk := CurrentVKey(r.Context())
		now := s.now()

		checks := []struct {
			period string
			label  string
			cap    int64
		}{
			{"daily", "每日", vk.Budgets.DailyNano},
			{"weekly", "每周", vk.Budgets.WeeklyNano},
			{"monthly", "每月", vk.Budgets.MonthlyNano},
			{"total", "累计", vk.Budgets.TotalNano},
		}
		for _, c := range checks {
			if c.cap <= 0 {
				continue
			}
			since := store.BudgetPeriodStart(c.period, now)
			spent, err := s.data.VKeyCostSince(r.Context(), vk.ID, since)
			if err != nil {
				s.log.Error("查询应用预算失败", "app", vk.AppName, "period", c.period, "err", err)
				s.writeAPIError(w, http.StatusInternalServerError, "budget_check_failed", "预算校验失败")
				return
			}
			if spent >= c.cap {
				s.writeAPIError(w, http.StatusPaymentRequired, "budget_exceeded",
					fmt.Sprintf("Key %s 已达%s预算上限（已用 $%.4f / 上限 $%.4f）",
						vk.AppName, c.label,
						store.NanoToUSD(spent), store.NanoToUSD(c.cap)))
				return
			}
		}

		if vk.TeamID > 0 {
			teamChecks := []struct {
				period string
				label  string
				cap    int64
			}{
				{"daily", "每日", vk.TeamBudgets.DailyNano},
				{"weekly", "每周", vk.TeamBudgets.WeeklyNano},
				{"monthly", "每月", vk.TeamBudgets.MonthlyNano},
				{"total", "累计", vk.TeamBudgets.TotalNano},
			}
			for _, tc := range teamChecks {
				if tc.cap <= 0 {
					continue
				}
				since := store.BudgetPeriodStart(tc.period, now)
				spent, err := s.data.TeamCostSince(r.Context(), vk.TeamID, since)
				if err != nil {
					s.log.Error("查询团队预算失败", "team", vk.TeamName, "app", vk.AppName, "period", tc.period, "err", err)
					s.writeAPIError(w, http.StatusInternalServerError, "team_budget_check_failed", "团队预算校验失败")
					return
				}
				if spent >= tc.cap {
					s.writeAPIError(w, http.StatusPaymentRequired, "team_budget_exceeded",
						fmt.Sprintf("团队 %s 已达%s总预算上限（已用 $%.4f / 上限 $%.4f）",
							vk.TeamName, tc.label,
							store.NanoToUSD(spent), store.NanoToUSD(tc.cap)))
					return
				}
			}
		}

		next(w, r)
	}
}
