package ns

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/imroc/req/v3"
)

var Shanghai = mustShanghai()

func mustShanghai() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}

type App struct {
	Cfg       Config
	State     *State
	DB        *PostDB
	http      *req.Client
	bark      *http.Client
	fetchPage func(ctx context.Context, id int64, page int) (ParsedPage, error)
}

func NewApp(cfg Config, st *State, db *PostDB) *App {
	hc := req.C().ImpersonateChrome().SetTimeout(25 * time.Second)
	if cfg.Proxy != "" {
		hc.SetProxyURL(cfg.Proxy)
	}
	return &App{
		Cfg:   cfg,
		State: st,
		DB:    db,
		http:  hc,
		bark:  &http.Client{Timeout: 15 * time.Second},
	}
}

func (a *App) GetCookie() string {
	if a.State != nil {
		a.State.mu.Lock()
		c := strings.TrimSpace(a.State.Cookie)
		a.State.mu.Unlock()
		if c != "" {
			return c
		}
	}
	return strings.TrimSpace(a.Cfg.Cookie)
}

func (a *App) Request(ctx context.Context, method, target, referer string, body any, withCookie bool) (int, string, error) {
	return a.RequestWithCookie(ctx, method, target, referer, body, func() string {
		if withCookie {
			return a.GetCookie()
		}
		return ""
	}())
}

func (a *App) RequestWithCookie(ctx context.Context, method, target, referer string, body any, cookie string) (int, string, error) {
	r := a.http.R().SetContext(ctx).SetHeader("Origin", BaseURL).SetHeader("Referer", referer)
	if strings.HasPrefix(target, RSSURL) {
		r.SetHeader("Accept", "application/rss+xml, application/xml, text/xml;q=0.9, */*;q=0.8")
	} else if strings.Contains(target, "/post-") {
		r.SetHeader("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	} else {
		r.SetHeader("Accept", "application/json, text/plain, */*")
	}
	if cookie != "" {
		r.SetHeader("Cookie", strings.TrimSpace(cookie))
	}
	if body != nil {
		r.SetHeader("Content-Type", "application/json").SetBodyJsonMarshal(body)
	}
	resp, err := r.Send(method, target)
	if err != nil {
		return 0, "", err
	}
	return resp.StatusCode, resp.String(), nil
}

func IsCF(body string) bool {
	t := strings.ToLower(body)
	return strings.Contains(t, "just a moment") || strings.Contains(t, "cf-chl") ||
		(strings.Contains(t, "challenge") && strings.Contains(t, "cloudflare"))
}

func parseTimeSH(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			if strings.HasSuffix(s, "Z") || (len(s) > 10 && strings.ContainsAny(s[10:], "+-")) {
				return t.In(Shanghai), true
			}
			return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), Shanghai), true
		}
	}
	return time.Time{}, false
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
