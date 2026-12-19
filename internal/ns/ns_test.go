package ns

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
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

	items, total, err := db.QueryPosts(PostFilter{Query: "dmit|瓦工 -求", Board: "trade", Limit: 10})
	if err != nil || total != 1 || len(items) != 1 || items[0].ID != 1001 {
		t.Fatalf("unexpected query result: total=%d items=%+v err=%v", total, items, err)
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
