package app

import (
	"regexp"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// monk_errors.go classifies Monk API 401/402/429/503 generation errors into
// concise, actionable inline hints and 1-click recovery actions inside
// a1GenErrorBanner (no duplicate banners).

type monkErrorHint struct {
	Code             string
	Title            string
	Hint             string
	ActionLabel      string
	ActionURL        string
	SwitchModelID    string // e.g. "monk-coding" for 1-click fallback
	SwitchLabel      string
	OpenMonkSettings bool
	ProviderID       string
}

var monkSuggestedModelRe = regexp.MustCompile(`(?i)"?suggested_model"?\s*[:=]\s*"?([a-z0-9._-]+)"?`)

func monkSplitModelKey(key string) (provID, modelID string) {
	if i := strings.IndexByte(key, ':'); i >= 0 {
		return key[:i], key[i+1:]
	}
	return "", key
}

func isMonkModelKey(key string) bool {
	prov, mod := monkSplitModelKey(strings.ToLower(strings.TrimSpace(key)))
	return prov == "monk" || mod == "monk" || strings.HasPrefix(mod, "monk-")
}

func isMonkErrorRaw(raw, activeModelKey string) bool {
	if isMonkModelKey(activeModelKey) {
		return true
	}
	lo := strings.ToLower(raw)
	for _, marker := range []string{
		"provider monk",
		"model monk",
		"monk.party",
		"sk-monk-",
		"monk-opus",
		"monk-astra",
		"monk-neon",
		"monk-coding",
		"monk-fast",
		"monk-free",
	} {
		if strings.Contains(lo, marker) {
			return true
		}
	}
	return false
}

// parseMonkError inspects a formatted or raw generation error and returns a
// targeted Monk recovery hint when the error comes from Monk.
func parseMonkError(raw, activeModelKey string) *monkErrorHint {
	if strings.TrimSpace(raw) == "" || !isMonkErrorRaw(raw, activeModelKey) {
		return nil
	}
	lo := strings.ToLower(raw)
	provID, activeMod := monkSplitModelKey(activeModelKey)
	if provID == "" {
		provID = "monk"
	}

	switch {
	case strings.Contains(lo, "key_expired"):
		return &monkErrorHint{
			Code:             "key_expired",
			Title:            tempooPick("Monk 月卡已到期", "Monk subscription expired"),
			Hint:             tempooPick("续费后即可恢复使用，Monk Pro 钱包余额不受影响。", "Renew to resume; your Monk Pro wallet balance is preserved."),
			ActionLabel:      tempooPick("前往续费", "Renew plan"),
			ActionURL:        monkAccountURL,
			OpenMonkSettings: true,
			ProviderID:       provID,
		}

	case strings.Contains(lo, "invalid_api_key") || strings.Contains(lo, "http 401") || strings.Contains(lo, "status 401"):
		return &monkErrorHint{
			Code:             "invalid_api_key",
			Title:            tempooPick("Monk API Key 无效或未启用", "Invalid Monk API key"),
			Hint:             tempooPick("请确认已填写以 sk-monk- 开头的有效 Key。", "Verify your sk-monk-* API key in Monk settings."),
			OpenMonkSettings: true,
			ProviderID:       provID,
		}

	case strings.Contains(lo, "insufficient_balance") || strings.Contains(lo, "http 402") || strings.Contains(lo, "status 402"):
		return &monkErrorHint{
			Code:          "insufficient_balance",
			Title:         tempooPick("Monk Pro 钱包余额不足", "Insufficient Monk Pro balance"),
			Hint:          tempooPick("月卡模型（monk / monk-coding）不受影响，仍可继续使用。", "Monthly combos (monk / monk-coding) still work normally."),
			ActionLabel:   tempooPick("充值 Pro 钱包", "Top up Pro"),
			ActionURL:     monkProURL,
			SwitchModelID: "monk-coding",
			SwitchLabel:   tempooPick("切回 monk-coding", "Switch to monk-coding"),
			ProviderID:    provID,
		}

	case strings.Contains(lo, "daily_quota_exceeded"):
		return &monkErrorHint{
			Code:        "daily_quota_exceeded",
			Title:       tempooPick("今日 Monk 额度已达上限", "Daily Monk quota reached"),
			Hint:        tempooPick("每日配额将于 UTC 00:00（北京时间 08:00）自动重置。", "Daily quota resets at 00:00 UTC."),
			ActionLabel: tempooPick("查看用量", "View usage"),
			ActionURL:   monkAccountURL,
			ProviderID:  provID,
		}

	case strings.Contains(lo, "burst_limit") || strings.Contains(lo, "concurrency_limit"):
		return &monkErrorHint{
			Code:       "rate_limit",
			Title:      tempooPick("Monk 请求过于频繁", "Monk rate limit reached"),
			Hint:       tempooPick("请稍候几秒再试，避免连续重试触发限流。", "Wait briefly before retrying; rapid retries trigger burst limits."),
			ProviderID: provID,
		}

	case strings.Contains(lo, "model_not_available"):
		target := "monk-coding"
		if m := monkSuggestedModelRe.FindStringSubmatch(raw); len(m) == 2 && m[1] != "" {
			target = m[1]
		}
		return &monkErrorHint{
			Code:          "model_not_available",
			Title:         tempooPick("该 Monk 模型暂未开放", "Monk model not available"),
			Hint:          tempooPick("可一键切换到可用 Combo 继续当前对话。", "Switch to an available combo to continue."),
			SwitchModelID: target,
			SwitchLabel:   tempooPick("切换到 ", "Switch to ") + target,
			ProviderID:    provID,
		}

	case strings.Contains(lo, "upstream_busy") || strings.Contains(lo, "http 503") || strings.Contains(lo, "status 503"):
		target := "monk"
		if strings.EqualFold(activeMod, "monk") {
			target = "monk-coding"
		}
		return &monkErrorHint{
			Code:          "upstream_busy",
			Title:         tempooPick("Monk 上游节点繁忙", "Monk upstream busy"),
			Hint:          tempooPick("当前容灾链节点拥堵，可稍后重试或切换其他 Combo。", "Models in this group are busy; retry shortly or try another combo."),
			SwitchModelID: target,
			SwitchLabel:   tempooPick("切换到 ", "Switch to ") + target,
			ProviderID:    provID,
		}
	}
	return nil
}

func (a *App) monkErrFor(ts *threadState) *monkErrorHint {
	if ts == nil || ts.lastError == "" {
		return nil
	}
	active := a.pickModel()
	if provID := a.monkConfiguredProviderID(); provID != "" && !isMonkModelKey(active) && isMonkErrorRaw(ts.lastError, "") {
		active = provID + ":"
	}
	return parseMonkError(ts.lastError, active)
}

func (a *App) monkErrSwitchTarget(provID, modelID string) string {
	if provID == "" {
		provID = a.monkConfiguredProviderID()
	}
	if provID == "" {
		provID = "monk"
	}
	want := provID + ":" + modelID
	for i := range a.cmp.models {
		if m := &a.cmp.models[i]; isMonkCmpModel(m) && m.ID == modelID {
			return m.Key()
		}
	}
	return want
}

func (a *App) monkErrActions(c *ui.Context, p *theme.Palette, ts *threadState, mh *monkErrorHint) {
	if mh == nil {
		return
	}
	if mh.SwitchModelID != "" {
		canRetry := !a.generating[ts.id] && ts.data != nil && len(ts.data.Messages) > 0
		label := mh.SwitchLabel
		if canRetry {
			label = tempooPick("切到 "+mh.SwitchModelID+" 并重试", "Switch to "+mh.SwitchModelID+" & retry")
		}
		if a.a1ErrAction(c, p, "monk-switch", label) {
			target := a.monkErrSwitchTarget(mh.ProviderID, mh.SwitchModelID)
			a.setThreadModel(ts.id, target)
			ts.lastError, ts.lastErrKey, ts.errDetailOpen = "", "", false
			if canRetry {
				a.retryFailedTurn(ts)
				a.showToast(tempooPick("已切换到 "+mh.SwitchModelID+" 并重试", "Switched to "+mh.SwitchModelID+" and retrying"))
			} else {
				a.showToast(tempooPick("已切换到 ", "Switched to ") + mh.SwitchModelID)
			}
		}
	}
	if mh.ActionURL != "" && mh.ActionLabel != "" {
		if a.a1ErrAction(c, p, "monk-link", mh.ActionLabel) {
			openExternal(mh.ActionURL)
		}
	}
	if mh.OpenMonkSettings {
		if a.a1ErrAction(c, p, "monk-key", tempooPick("检查 Monk Key", "Check Monk key")) {
			a.monkOpenProviderSettings(mh.ProviderID)
		}
	}
}
