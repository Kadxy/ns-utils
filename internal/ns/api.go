package ns

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	xhtml "golang.org/x/net/html"
)

type Comment struct {
	ID        int64    `json:"id"`
	Floor     int      `json:"floor"`
	Author    string   `json:"author"`
	CreatedAt string   `json:"created_at,omitempty"`
	Content   string   `json:"content"`
	Images    []string `json:"images,omitempty"`
}

type ParsedPage struct {
	Title      string
	Author     string
	Board      string
	PubUnix    int64
	Body       string
	Images     []string
	Comments   []Comment
	TotalPages int
}

func (a *App) ServeAPI(ctx context.Context) error {
	if !a.Cfg.API.Enabled {
		return nil
	}
	key := strings.TrimSpace(a.Cfg.API.APIKey)
	if key == "" {
		log.Printf("[api] 未配置 api.api_key，出于安全考虑不启动 HTTP API")
		return nil
	}
	listen := strings.TrimSpace(a.Cfg.API.Listen)
	if listen == "" {
		listen = ":8792"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.Handle("GET /api/posts", a.withAPIKey(key, http.HandlerFunc(a.handleListPosts)))
	mux.Handle("GET /api/posts/{id}", a.withAPIKey(key, http.HandlerFunc(a.handleGetPost)))
	mux.Handle("GET /api/posts/{id}/comments", a.withAPIKey(key, http.HandlerFunc(a.handleGetComments)))
	mux.Handle("GET /api/stats", a.withAPIKey(key, http.HandlerFunc(a.handleStats)))
	mux.Handle("POST /api/cookie", a.withAPIKey(key, http.HandlerFunc(a.handleUpdateCookie)))
	mux.Handle("PUT /api/cookie", a.withAPIKey(key, http.HandlerFunc(a.handleUpdateCookie)))

	srv := &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	log.Printf("[api] listening on %s", listen)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

func (a *App) withAPIKey(want string, next http.Handler) http.Handler {
	wantBytes := []byte(want)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		got := strings.TrimSpace(auth[len(prefix):])
		if len(got) != len(wantBytes) || subtle.ConstantTimeCompare([]byte(got), wantBytes) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) handleListPosts(w http.ResponseWriter, r *http.Request) {
	if a.DB == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "db not initialized"})
		return
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))

	var since int64
	if days, err := strconv.Atoi(q.Get("days")); err == nil && days > 0 {
		since = time.Now().AddDate(0, 0, -days).Unix()
	} else if s := strings.TrimSpace(q.Get("since")); s != "" {
		if ts, err := strconv.ParseInt(s, 10, 64); err == nil {
			since = ts
		} else if t, err := time.ParseInLocation("2006-01-02", s, Shanghai); err == nil {
			since = t.Unix()
		}
	}

	items, total, err := a.DB.QueryPosts(PostFilter{
		Query:  q.Get("q"),
		Board:  q.Get("board"),
		Author: q.Get("author"),
		Since:  since,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total": total,
		"count": len(items),
		"items": items,
	})
}

func (a *App) handleGetPost(w http.ResponseWriter, r *http.Request) {
	if a.DB == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "db not initialized"})
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid post id"})
		return
	}

	q := r.URL.Query()
	refresh := q.Get("refresh") == "1" || q.Get("refresh") == "true"
	noFetch := q.Get("no_fetch") == "1" || q.Get("no_fetch") == "true"

	post, err := a.DB.GetPost(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}

	if post != nil && post.HasContent && !refresh {
		writeJSON(w, http.StatusOK, map[string]any{"cached": true, "post": post})
		return
	}
	if noFetch {
		if post == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "post not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"cached": false, "post": post})
		return
	}

	page, err := a.FetchPostPage(r.Context(), id, 1)
	if err != nil {
		resp := map[string]any{"error": err.Error()}
		if post != nil {
			resp["post"] = post
		}
		writeJSON(w, http.StatusBadGateway, resp)
		return
	}
	if page.Body == "" {
		resp := map[string]any{"error": "failed to extract post content (may require higher permission or login)"}
		if post != nil {
			resp["post"] = post
		}
		writeJSON(w, http.StatusBadGateway, resp)
		return
	}

	if err := a.DB.SaveContent(id, page.Title, page.Author, page.Board, page.PubUnix, page.Body, page.Images); err != nil {
		log.Printf("[api] save post-%d content failed: %v", id, err)
	}
	post, _ = a.DB.GetPost(id)
	writeJSON(w, http.StatusOK, map[string]any{"cached": false, "post": post})
}

func (a *App) handleGetComments(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid post id"})
		return
	}
	pageNum := 1
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		pageNum = p
	}

	page, err := a.FetchPostPage(r.Context(), id, pageNum)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	comments := page.Comments
	if comments == nil {
		comments = []Comment{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"post_id":     id,
		"page":        pageNum,
		"total_pages": page.TotalPages,
		"count":       len(comments),
		"comments":    comments,
	})
}

func (a *App) handleStats(w http.ResponseWriter, r *http.Request) {
	var dbStats DBStats
	if a.DB != nil {
		dbStats, _ = a.DB.Stats()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"posts":             dbStats,
		"last_checkin_date": a.State.LastCheckinDate,
		"dm_cursor":         a.State.DMCursor,
		"cookie_updated_at": a.State.CookieUpdatedAt,
	})
}

func (a *App) handleUpdateCookie(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cookie string `json:"cookie"`
		MyUID  int    `json:"my_uid"`
		Verify *bool  `json:"verify"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json: " + err.Error()})
		return
	}
	cookie := strings.TrimSpace(req.Cookie)
	if cookie == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cookie is required"})
		return
	}

	verify := true
	if req.Verify != nil {
		verify = *req.Verify
	}
	detail := ""
	if verify {
		signed, d := a.SignedTodayWithCookie(r.Context(), cookie)
		if signed == nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "cookie verification failed: " + d})
			return
		}
		detail = d
	}

	nowStr := time.Now().In(Shanghai).Format("2006-01-02 15:04:05")
	if err := a.State.Update(func(s *State) {
		s.Cookie = cookie
		s.CookieUpdatedAt = nowStr
		s.DMFailCount = 0
		s.DMAlerted = false
		if req.MyUID > 0 {
			s.MyUID = req.MyUID
		}
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "save state failed: " + err.Error()})
		return
	}

	log.Printf("[api] cookie updated via API (verified=%v)", verify)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"verified":          verify,
		"detail":            detail,
		"cookie_updated_at": nowStr,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (a *App) FetchPostPage(ctx context.Context, id int64, page int) (ParsedPage, error) {
	if page <= 0 {
		page = 1
	}
	url := fmt.Sprintf("%s/post-%d-%d", BaseURL, id, page)
	withCookie := a.GetCookie() != ""
	st, body, err := a.Request(ctx, "GET", url, BaseURL+"/", nil, withCookie)
	if err != nil {
		return ParsedPage{}, err
	}
	if st == 403 && IsCF(body) {
		return ParsedPage{}, fmt.Errorf("cloudflare challenge (HTTP 403)")
	}
	if st == 404 {
		return ParsedPage{}, fmt.Errorf("post not found (HTTP 404)")
	}
	if st != 200 {
		return ParsedPage{}, fmt.Errorf("upstream HTTP %d", st)
	}
	return ParsePostPage(body), nil
}

func ParsePostPage(page string) ParsedPage {
	res := ParsedPage{TotalPages: 1}
	doc, err := xhtml.Parse(strings.NewReader(page))
	if err != nil {
		return res
	}

	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			if res.Title == "" && hasClass(n, "post-title-link") {
				res.Title = strings.TrimSpace(extractText(n))
			} else if res.Title == "" && n.Data == "h1" && n.Parent != nil && hasClass(n.Parent, "post-title") {
				res.Title = strings.TrimSpace(extractText(n))
			}

			if hasClass(n, "pager-pos") {
				if p, err := strconv.Atoi(strings.TrimSpace(extractText(n))); err == nil && p > res.TotalPages {
					res.TotalPages = p
				}
			}

			// OP post body (#0)
			if res.Body == "" && ((hasClass(n, "content-item") && getAttr(n, "id") == "0") || (n.Data == "div" && hasClass(n, "nsk-post"))) {
				if art := findArticle(n); art != nil {
					res.Body = normalizeLines(extractText(art))
					res.Images = extractImages(art)
					if res.Author == "" {
						res.Author = findAuthor(n)
					}
					if res.Board == "" {
						res.Board = findBoard(n)
					}
					if res.PubUnix == 0 {
						if t, ok := parseTimeSH(findDateTime(n)); ok {
							res.PubUnix = t.Unix()
						}
					}
				}
			}

			// Comment items (<li data-comment-id="..." id="N" class="content-item">)
			if n.Data == "li" && hasClass(n, "content-item") && getAttr(n, "id") != "0" {
				if art := findArticle(n); art != nil {
					cid, _ := strconv.ParseInt(getAttr(n, "data-comment-id"), 10, 64)
					floor, _ := strconv.Atoi(getAttr(n, "id"))
					created := ""
					if t, ok := parseTimeSH(findDateTime(n)); ok {
						created = t.Format("2006-01-02 15:04:05")
					}
					res.Comments = append(res.Comments, Comment{
						ID:        cid,
						Floor:     floor,
						Author:    findAuthor(n),
						CreatedAt: created,
						Content:   normalizeLines(extractText(art)),
						Images:    extractImages(art),
					})
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return res
}

func findFirst(root *xhtml.Node, pred func(*xhtml.Node) bool) *xhtml.Node {
	var found *xhtml.Node
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if found != nil {
			return
		}
		if n.Type == xhtml.ElementNode && pred(n) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func findArticle(root *xhtml.Node) *xhtml.Node {
	return findFirst(root, func(n *xhtml.Node) bool {
		return n.Data == "article" && hasClass(n, "post-content")
	})
}

func findAuthor(root *xhtml.Node) string {
	n := findFirst(root, func(n *xhtml.Node) bool { return hasClass(n, "author-name") })
	if n == nil {
		return ""
	}
	return strings.TrimSpace(extractText(n))
}

func findBoard(root *xhtml.Node) string {
	cat := findFirst(root, func(n *xhtml.Node) bool { return hasClass(n, "content-category") })
	if cat == nil {
		return ""
	}
	a := findFirst(cat, func(n *xhtml.Node) bool { return n.Data == "a" })
	if a == nil {
		return ""
	}
	href := strings.Trim(getAttr(a, "href"), "/")
	if strings.HasPrefix(href, "categories/") {
		return strings.TrimPrefix(href, "categories/")
	}
	return ""
}

func findDateTime(root *xhtml.Node) string {
	dc := findFirst(root, func(n *xhtml.Node) bool { return hasClass(n, "date-created") })
	if dc == nil {
		return ""
	}
	t := findFirst(dc, func(n *xhtml.Node) bool { return n.Data == "time" })
	if t == nil {
		return ""
	}
	if dt := getAttr(t, "datetime"); dt != "" {
		return dt
	}
	return getAttr(t, "title")
}

func hasClass(n *xhtml.Node, cls string) bool {
	for _, c := range strings.Fields(getAttr(n, "class")) {
		if c == cls {
			return true
		}
	}
	return false
}

func getAttr(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func extractText(root *xhtml.Node) string {
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.TextNode {
			b.WriteString(n.Data)
			return
		}
		if n.Type != xhtml.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
			return
		}
		switch n.Data {
		case "script", "style":
			return
		case "br":
			b.WriteByte('\n')
			return
		case "p", "div", "li", "blockquote", "pre", "h1", "h2", "h3", "h4", "h5", "h6", "tr":
			b.WriteByte('\n')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		switch n.Data {
		case "p", "div", "li", "blockquote", "pre", "h1", "h2", "h3", "h4", "h5", "h6", "tr":
			b.WriteByte('\n')
		}
	}
	walk(root)
	return b.String()
}

func extractImages(root *xhtml.Node) []string {
	var imgs []string
	seen := map[string]bool{}
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode && n.Data == "img" && !hasClass(n, "sticker") {
			src := strings.TrimSpace(getAttr(n, "src"))
			if strings.HasPrefix(src, "/") {
				src = BaseURL + src
			}
			if src != "" && !seen[src] {
				seen[src] = true
				imgs = append(imgs, src)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return imgs
}

func normalizeLines(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	var out []string
	blank := false
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if ln == "" {
			if !blank && len(out) > 0 {
				out = append(out, "")
				blank = true
			}
			continue
		}
		out = append(out, ln)
		blank = false
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
