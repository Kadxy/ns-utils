package ns

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEncryptBarkGCM(t *testing.T) {
	key := []byte("0123456789abcdef0123456789abcdef")
	iv := []byte("6138412ca480")
	plain := []byte(`{"body":"test","group":"NodeSeek"}`)

	ct, err := EncryptBarkGCM(plain, key, iv)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(ct)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	got, err := gcm.Open(nil, iv, raw, nil)
	if err != nil || string(got) != string(plain) {
		t.Fatalf("decrypt mismatch: got=%q err=%v", got, err)
	}
}

func TestMatchRSS(t *testing.T) {
	rules := []string{`(?i)(dmit|瓦工).*(特价|补货)`}
	blocked := []string{`收|求|抽奖`}
	boards := []string{"trade"}

	if hits := MatchRSS("出 DMIT 美西特价小鸡", []string{"trade"}, rules, blocked, boards); len(hits) != 1 {
		t.Fatalf("expected 1 hit, got %v", hits)
	}
	if hits := MatchRSS("求收 DMIT 特价", []string{"trade"}, rules, blocked, boards); len(hits) != 0 {
		t.Fatalf("expected blocked, got %v", hits)
	}
	if hits := MatchRSS("DMIT 特价抽奖", []string{"trade"}, rules, blocked, boards); len(hits) != 0 {
		t.Fatalf("expected blocked, got %v", hits)
	}
	if hits := MatchRSS("DMIT 美西特价", []string{"daily"}, rules, blocked, boards); len(hits) != 0 {
		t.Fatalf("expected board filtered, got %v", hits)
	}
}

func TestPostDBAndSearch(t *testing.T) {
	db, err := OpenPostDB(filepath.Join(t.TempDir(), "posts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	now := time.Now().Unix()
	ins, err := db.InsertPost(Post{
		ID: 1001, Title: "出 DMIT 美西特价小鸡", Desc: "明盘 200", Link: BaseURL + "/post-1001-1",
		Board: "trade", Author: "alice", PubUnix: now, FetchedAt: now,
	})
	if err != nil || !ins {
		t.Fatalf("insert 1001 failed: ins=%v err=%v", ins, err)
	}
	// Duplicate insert must be ignored
	ins2, err := db.InsertPost(Post{ID: 1001, Title: "dup", Link: BaseURL + "/post-1001-1"})
	if err != nil || ins2 {
		t.Fatalf("expected duplicate ignored: ins=%v err=%v", ins2, err)
	}
	_, _ = db.InsertPost(Post{
		ID: 1002, Title: "求收 DMIT 小鸡", Desc: "预算 150", Link: BaseURL + "/post-1002-1",
		Board: "trade", Author: "bob", PubUnix: now - 60, FetchedAt: now,
	})
	_, _ = db.InsertPost(Post{
		ID: 1003, Title: "日常水一贴", Desc: "测试多版块", Link: BaseURL + "/post-1003-1",
		Board: "daily", Author: "carol", PubUnix: now - 120, FetchedAt: now,
	})

	items, total, err := db.QueryPosts(PostFilter{Query: "dmit|瓦工 -求", Board: "trade", Limit: 10})
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != 1001 {
		t.Fatalf("unexpected query result: total=%d items=%+v err=%v", total, items, err)
	}

	// Comma-separated boards
	multi, mTotal, err := db.QueryPosts(PostFilter{Board: "trade, daily", Limit: 10})
	if err != nil || mTotal != 3 || len(multi) != 3 {
		t.Fatalf("unexpected multi-board result: total=%d len=%d err=%v", mTotal, len(multi), err)
	}

	if err := db.SaveContent(1001, "出 DMIT 美西特价小鸡", "alice", "trade", now, "完整正文内容在这里", []string{"https://cdn.example.com/1.png"}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetPost(1001)
	if err != nil || got == nil || !got.HasContent || got.Content != "完整正文内容在这里" || len(got.Images) != 1 {
		t.Fatalf("unexpected GetPost: %+v err=%v", got, err)
	}
}

func TestParsePostPage(t *testing.T) {
	sample := `<html><body>
	<div class="nsk-post">
	  <div class="post-title"><h1><a class="post-title-link" href="#">测试帖子标题</a></h1></div>
	  <div id="0" data-comment-id="100" class="content-item">
	    <a class="author-name">alice</a>
	    <span class="date-created"><time datetime="2026-12-19T14:00:00.000Z"></time></span>
	    <span class="content-category"><a href="/categories/daily">日常</a></span>
	    <article class="post-content">
	      <p>第一段内容 <img class="sticker" src="/static/image/sticker/xhj/013.gif" /></p>
	      <p>第二段带图<img src="https://cdn.nodeimage.com/i/abc.png" /></p>
	    </article>
	  </div>
	  <div class="nsk-pager"><a class="pager-pos">1</a><a class="pager-pos">3</a></div>
	</div>
	<ul class="comments">
	  <li id="1" class="content-item" data-comment-id="101">
	    <a class="author-name">bob</a>
	    <span class="date-created"><time datetime="2026-12-19T14:05:00.000Z"></time></span>
	    <article class="post-content"><p>这是一楼回复</p></article>
	  </li>
	</ul>
	</body></html>`

	p := ParsePostPage(sample)
	if p.Title != "测试帖子标题" || p.Author != "alice" || p.Board != "daily" || p.TotalPages != 3 {
		t.Fatalf("unexpected metadata: %+v", p)
	}
	if !strings.Contains(p.Body, "第一段内容") || !strings.Contains(p.Body, "第二段带图") || strings.Contains(p.Body, "一楼回复") {
		t.Fatalf("unexpected body: %q", p.Body)
	}
	if len(p.Images) != 1 || p.Images[0] != "https://cdn.nodeimage.com/i/abc.png" {
		t.Fatalf("unexpected imgs: %v", p.Images)
	}
	if len(p.Comments) != 1 || p.Comments[0].ID != 101 || p.Comments[0].Floor != 1 || p.Comments[0].Author != "bob" || p.Comments[0].Content != "这是一楼回复" {
		t.Fatalf("unexpected comments: %+v", p.Comments)
	}

	// Title with badge sibling inside h1 should exclude badge and normalize whitespace
	withBadge := `<html><body><div class="post-title"><h1><a class="post-title-link" href="#">隐私协议和服务条款</a>
                    <span class="nsk-badge">只读</span></h1></div></body></html>`
	if got := ParsePostPage(withBadge).Title; got != "隐私协议和服务条款" {
		t.Fatalf("expected clean title without badge, got %q", got)
	}
	noLinkBadge := `<html><body><div class="post-title"><h1>  隐私协议  
                    <span class="badge-readonly">只读</span></h1></div></body></html>`
	if got := ParsePostPage(noLinkBadge).Title; got != "隐私协议" {
		t.Fatalf("expected clean h1 title without badge, got %q", got)
	}
}

func TestAPIEndpointsAndEdgeCases(t *testing.T) {
	db, err := OpenPostDB(filepath.Join(t.TempDir(), "posts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := LoadState(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	_, _ = db.InsertPost(Post{
		ID: 42, Title: "Test <script>&", Desc: "desc", Link: BaseURL + "/post-42-1",
		Board: "trade", Author: "alice", PubUnix: now, FetchedAt: now,
	})

	fetchCalls := 0
	app := NewApp(Config{}, st, db)
	app.fetchPage = func(ctx context.Context, id int64, page int) (ParsedPage, error) {
		fetchCalls++
		if id == 999999 || page > 2 {
			return ParsedPage{}, ErrPostNotFound
		}
		return ParsedPage{
			Title:      "Test <script>&",
			Author:     "alice",
			Board:      "trade",
			PubUnix:    now,
			Body:       "bash <(curl -sL https://example.com) && echo ok",
			TotalPages: 2,
			Comments: []Comment{
				{ID: 1, Floor: 1, Author: "bob", Content: "first!"},
			},
		}, nil
	}

	h := app.apiHandler("secret")
	do := func(method, target string, auth bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, nil)
		if auth {
			req.Header.Set("Authorization", "Bearer secret")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// API index requires auth
	if rec := do("GET", "/", false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on / without auth, got %d", rec.Code)
	}
	for _, p := range []string{"/", "/api"} {
		rec := do("GET", p, true)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "/api/posts/{id}") {
			t.Fatalf("unexpected %s response: %d %s", p, rec.Code, rec.Body.String())
		}
	}

	// Strict query validation
	for _, bad := range []string{
		"/api/posts?since=not-a-date",
		"/api/posts?days=abc",
		"/api/posts?days=0",
		"/api/posts?limit=0",
		"/api/posts?offset=-1",
		"/api/posts/42/comments?page=0",
	} {
		if rec := do("GET", bad, true); rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d: %s", bad, rec.Code, rec.Body.String())
		}
	}
	if rec := do("GET", "/api/posts?since=2026-12-19T00:00:00Z", true); rec.Code != http.StatusOK {
		t.Fatalf("expected RFC3339 since to succeed, got %d: %s", rec.Code, rec.Body.String())
	}

	// 404 propagation (must be 404 JSON, not 502)
	if rec := do("GET", "/api/posts/999999", true); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for nonexistent post, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := do("GET", "/api/posts/42/comments?page=99", true); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for out-of-range comment page, got %d: %s", rec.Code, rec.Body.String())
	}

	// Single fetch with include_comments=1 + unescaped HTML in JSON
	fetchCalls = 0
	rec := do("GET", "/api/posts/42?include_comments=1", true)
	if rec.Code != http.StatusOK || fetchCalls != 1 {
		t.Fatalf("expected 200 and 1 fetch, got %d calls=%d body=%s", rec.Code, fetchCalls, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `\u003c`) || !strings.Contains(rec.Body.String(), "bash <(curl") {
		t.Fatalf("expected unescaped HTML in JSON, got %s", rec.Body.String())
	}
	var payload struct {
		Cached             bool      `json:"cached"`
		Comments           []Comment `json:"comments"`
		CommentsCount      int       `json:"comments_count"`
		CommentsTotalPages int       `json:"comments_total_pages"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Cached || payload.CommentsCount != 1 || payload.CommentsTotalPages != 2 || len(payload.Comments) != 1 {
		t.Fatalf("unexpected include_comments payload: %+v", payload)
	}

	// Cached post + include_comments=1 still returns comments (1 fetch)
	fetchCalls = 0
	rec2 := do("GET", "/api/posts/42?include_comments=1", true)
	if rec2.Code != http.StatusOK || fetchCalls != 1 {
		t.Fatalf("expected 200 and 1 fetch for cached+comments, got %d calls=%d", rec2.Code, fetchCalls)
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &payload); err != nil || !payload.Cached || payload.CommentsCount != 1 {
		t.Fatalf("unexpected cached+comments payload: %+v err=%v", payload, err)
	}
}

func TestUpdateCookieAPI(t *testing.T) {
	st, err := LoadState(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cfg Config
	cfg.Cookie = "session=old"
	app := NewApp(cfg, st, nil)
	if app.GetCookie() != "session=old" {
		t.Fatalf("expected fallback cookie, got %q", app.GetCookie())
	}

	req := httptest.NewRequest(http.MethodPost, "/api/cookie", bytes.NewBufferString(`{"cookie":"session=new","verify":false}`))
	rec := httptest.NewRecorder()
	app.handleUpdateCookie(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if app.GetCookie() != "session=new" {
		t.Fatalf("expected updated cookie, got %q", app.GetCookie())
	}
}
