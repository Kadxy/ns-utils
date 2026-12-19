package ns

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"
)

func (a *App) SignedToday(ctx context.Context) (*bool, string) {
	return a.SignedTodayWithCookie(ctx, a.GetCookie())
}

func (a *App) SignedTodayWithCookie(ctx context.Context, cookie string) (*bool, string) {
	st, body, err := a.RequestWithCookie(ctx, "GET", BaseURL+"/api/account/credit/page-1", BaseURL+"/board", nil, cookie)
	if err != nil {
		return nil, err.Error()
	}
	if st == 403 && IsCF(body) {
		return nil, "403 Cloudflare 拦截"
	}
	if st == 401 {
		return nil, "401 Cookie 已失效"
	}
	var res struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    []any  `json:"data"`
	}
	if json.Unmarshal([]byte(body), &res) != nil || !res.Success {
		return nil, fmt.Sprintf("流水异常 HTTP %d %s", st, res.Message)
	}
	today := time.Now().In(Shanghai).Format("2006-01-02")
	for _, item := range res.Data {
		var amt float64
		var desc, ts string
		switch v := item.(type) {
		case []any:
			if len(v) >= 4 {
				amt, _ = v[0].(float64)
				desc, ts = fmt.Sprint(v[2]), fmt.Sprint(v[3])
			}
		case map[string]any:
			amt, _ = v["amount"].(float64)
			desc = fmt.Sprint(v["description"])
			ts = fmt.Sprint(v["timestamp"])
		}
		if strings.Contains(desc, "签到收益") && strings.Contains(desc, "鸡腿") {
			if dt, ok := parseTimeSH(ts); ok && dt.Format("2006-01-02") == today {
				b := true
				return &b, fmt.Sprintf("流水确认：%s 已得 %.0f 鸡腿", dt.Format("15:04"), amt)
			}
		}
	}
	b := false
	return &b, "今日未签"
}

func (a *App) Checkin(ctx context.Context) bool {
	pre, detail := a.SignedToday(ctx)
	if pre != nil && *pre {
		log.Printf("[checkin] already: %s", detail)
		_ = a.State.Update(func(s *State) { s.LastCheckinDate = time.Now().In(Shanghai).Format("2006-01-02") })
		_ = a.SendBark(ctx, "NodeSeek 今日已签到", detail, BaseURL+"/credit", "active")
		return true
	}
	if pre == nil {
		log.Printf("[checkin] precheck failed: %s", detail)
		_ = a.SendBark(ctx, "NodeSeek 签到失败", "流水预检失败："+detail, BaseURL+"/credit", "timeSensitive")
		return false
	}

	mode := "true"
	if !a.Cfg.Checkin.Random {
		mode = "false"
	}
	st, body, err := a.Request(ctx, "POST", BaseURL+"/api/attendance?random="+mode, BaseURL+"/board", map[string]any{}, true)
	ok, msg := false, ""
	if err != nil {
		msg = err.Error()
	} else if st == 403 && IsCF(body) {
		msg = "403 Cloudflare 拦截"
	} else {
		var p map[string]any
		if json.Unmarshal([]byte(body), &p) == nil {
			msg = strings.TrimSpace(fmt.Sprint(p["message"]))
			if msg == "<nil>" {
				msg = ""
			}
			succ, _ := p["success"].(bool)
			ok = succ || strings.Contains(msg, "鸡腿") || strings.Contains(msg, "已签到") || strings.Contains(msg, "已完成签到")
		} else {
			msg = fmt.Sprintf("HTTP %d 非 JSON", st)
		}
	}

	if !ok {
		time.Sleep(2 * time.Second)
		if post, d2 := a.SignedToday(ctx); post != nil && *post {
			ok, msg = true, d2
		}
	}

	if ok {
		if msg == "" {
			msg = "签到成功"
		}
		log.Printf("[checkin] ok: %s", msg)
		_ = a.State.Update(func(s *State) { s.LastCheckinDate = time.Now().In(Shanghai).Format("2006-01-02") })
		_ = a.SendBark(ctx, "NodeSeek 签到成功", msg, BaseURL+"/credit", "active")
		return true
	}
	log.Printf("[checkin] fail: %s", msg)
	_ = a.SendBark(ctx, "NodeSeek 签到失败", msg, BaseURL+"/credit", "timeSensitive")
	return false
}
