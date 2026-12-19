package ns

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Post struct {
	ID         int64    `json:"id"`
	Title      string   `json:"title"`
	Desc       string   `json:"desc"`
	Link       string   `json:"link"`
	Board      string   `json:"board"`
	Author     string   `json:"author"`
	PubDate    string   `json:"pub_date"`
	PubUnix    int64    `json:"-"`
	FetchedAt  int64    `json:"-"`
	HasContent bool     `json:"has_content"`
	Content    string   `json:"content,omitempty"`
	Images     []string `json:"images,omitempty"`
	ContentAt  string   `json:"content_at,omitempty"`
}

type PostFilter struct {
	Query  string
	Board  string
	Author string
	Since  int64
	Limit  int
	Offset int
}

type DBStats struct {
	TotalPosts     int64  `json:"total_posts"`
	CachedContents int64  `json:"cached_contents"`
	LatestPostAt   string `json:"latest_post_at,omitempty"`
	OldestPostAt   string `json:"oldest_post_at,omitempty"`
}

type PostDB struct {
	db *sql.DB
}

func OpenPostDB(path string) (*PostDB, error) {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	pragmas := []string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA busy_timeout=5000;",
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	schema := `
CREATE TABLE IF NOT EXISTS posts (
	id         INTEGER PRIMARY KEY,
	title      TEXT NOT NULL,
	desc       TEXT NOT NULL DEFAULT '',
	link       TEXT NOT NULL,
	board      TEXT NOT NULL DEFAULT '',
	board_name TEXT NOT NULL DEFAULT '',
	author     TEXT NOT NULL DEFAULT '',
	pub_date   INTEGER NOT NULL DEFAULT 0,
	fetched_at INTEGER NOT NULL DEFAULT 0,
	content    TEXT NOT NULL DEFAULT '',
	images     TEXT NOT NULL DEFAULT '[]',
	content_at INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_posts_pub_date ON posts(pub_date DESC);
CREATE INDEX IF NOT EXISTS idx_posts_board_pub ON posts(board, pub_date DESC);
CREATE INDEX IF NOT EXISTS idx_posts_author_pub ON posts(author, pub_date DESC);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &PostDB{db: db}, nil
}

func (p *PostDB) Close() error {
	if p == nil || p.db == nil {
		return nil
	}
	return p.db.Close()
}

func (p *PostDB) InsertPost(post Post) (bool, error) {
	res, err := p.db.Exec(
		`INSERT OR IGNORE INTO posts (id, title, desc, link, board, author, pub_date, fetched_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		post.ID, post.Title, post.Desc, post.Link, post.Board, post.Author, post.PubUnix, post.FetchedAt,
	)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (p *PostDB) SaveContent(id int64, title, author, board string, pubUnix int64, content string, images []string) error {
	if images == nil {
		images = []string{}
	}
	imgJSON, _ := json.Marshal(images)
	now := time.Now().Unix()

	res, err := p.db.Exec(
		`UPDATE posts
		 SET title    = CASE WHEN ? != '' AND title = '' THEN ? ELSE title END,
		     author   = CASE WHEN ? != '' AND author = '' THEN ? ELSE author END,
		     board    = CASE WHEN ? != '' AND board = '' THEN ? ELSE board END,
		     pub_date = CASE WHEN ? > 0 AND pub_date = 0 THEN ? ELSE pub_date END,
		     content  = ?, images = ?, content_at = ?
		 WHERE id = ?`,
		title, title, author, author, board, board, pubUnix, pubUnix, content, string(imgJSON), now, id,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return nil
	}
	link := fmt.Sprintf("%s/post-%d-1", BaseURL, id)
	_, err = p.db.Exec(
		`INSERT OR REPLACE INTO posts (id, title, link, board, author, pub_date, fetched_at, content, images, content_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, title, link, board, author, pubUnix, now, content, string(imgJSON), now,
	)
	return err
}

func (p *PostDB) GetPost(id int64) (*Post, error) {
	row := p.db.QueryRow(
		`SELECT id, title, desc, link, board, author, pub_date, fetched_at, content, images, content_at
		 FROM posts WHERE id = ?`, id,
	)
	var item Post
	var imgRaw string
	var contentAt int64
	if err := row.Scan(&item.ID, &item.Title, &item.Desc, &item.Link, &item.Board,
		&item.Author, &item.PubUnix, &item.FetchedAt, &item.Content, &imgRaw, &contentAt); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	item.PubDate = formatUnixSH(item.PubUnix)
	item.HasContent = contentAt > 0
	if contentAt > 0 {
		item.ContentAt = formatUnixSH(contentAt)
	}
	if imgRaw != "" {
		_ = json.Unmarshal([]byte(imgRaw), &item.Images)
	}
	return &item, nil
}

func (p *PostDB) QueryPosts(f PostFilter) ([]Post, int64, error) {
	var conds []string
	var args []any

	if f.Board != "" {
		var boards []string
		for _, b := range strings.Split(f.Board, ",") {
			if b = strings.ToLower(strings.TrimSpace(b)); b != "" {
				boards = append(boards, b)
			}
		}
		if len(boards) == 1 {
			conds = append(conds, "lower(board) = ?")
			args = append(args, boards[0])
		} else if len(boards) > 1 {
			ph := strings.Repeat("?,", len(boards))
			conds = append(conds, "lower(board) IN ("+ph[:len(ph)-1]+")")
			for _, b := range boards {
				args = append(args, b)
			}
		}
	}
	if f.Author != "" {
		conds = append(conds, "lower(author) LIKE ?")
		args = append(args, "%"+strings.ToLower(strings.TrimSpace(f.Author))+"%")
	}
	if f.Since > 0 {
		conds = append(conds, "pub_date >= ?")
		args = append(args, f.Since)
	}
	for _, tok := range strings.Fields(f.Query) {
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			kw := "%" + strings.ToLower(tok[1:]) + "%"
			conds = append(conds, "NOT (lower(title) LIKE ? OR lower(desc) LIKE ? OR lower(content) LIKE ?)")
			args = append(args, kw, kw, kw)
			continue
		}
		parts := strings.Split(tok, "|")
		var orConds []string
		for _, part := range parts {
			if part = strings.TrimSpace(part); part == "" {
				continue
			}
			kw := "%" + strings.ToLower(part) + "%"
			orConds = append(orConds, "(lower(title) LIKE ? OR lower(desc) LIKE ? OR lower(content) LIKE ?)")
			args = append(args, kw, kw, kw)
		}
		if len(orConds) > 0 {
			conds = append(conds, "("+strings.Join(orConds, " OR ")+")")
		}
	}

	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}

	var total int64
	if err := p.db.QueryRow("SELECT COUNT(*) FROM posts"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}

	qArgs := append(append([]any(nil), args...), limit, offset)
	rows, err := p.db.Query(
		`SELECT id, title, desc, link, board, author, pub_date, content_at
		 FROM posts`+where+` ORDER BY pub_date DESC, id DESC LIMIT ? OFFSET ?`,
		qArgs...,
	)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	items := make([]Post, 0, limit)
	for rows.Next() {
		var item Post
		var contentAt int64
		if err := rows.Scan(&item.ID, &item.Title, &item.Desc, &item.Link, &item.Board,
			&item.Author, &item.PubUnix, &contentAt); err != nil {
			return nil, 0, err
		}
		item.PubDate = formatUnixSH(item.PubUnix)
		item.HasContent = contentAt > 0
		items = append(items, item)
	}
	return items, total, rows.Err()
}

func (p *PostDB) Stats() (DBStats, error) {
	var st DBStats
	var minPub, maxPub sql.NullInt64
	err := p.db.QueryRow(
		`SELECT COUNT(*),
		        COALESCE(SUM(CASE WHEN content_at > 0 THEN 1 ELSE 0 END), 0),
		        MIN(NULLIF(pub_date, 0)),
		        MAX(NULLIF(pub_date, 0))
		 FROM posts`,
	).Scan(&st.TotalPosts, &st.CachedContents, &minPub, &maxPub)
	if err != nil {
		return st, err
	}
	if maxPub.Valid {
		st.LatestPostAt = formatUnixSH(maxPub.Int64)
	}
	if minPub.Valid {
		st.OldestPostAt = formatUnixSH(minPub.Int64)
	}
	return st, nil
}

func formatUnixSH(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).In(Shanghai).Format("2006-01-02 15:04:05")
}
