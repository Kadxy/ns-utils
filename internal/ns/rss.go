package ns

import (
	"context"
	"fmt"
	"html"
	"log"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	reRSSItem  = regexp.MustCompile(`(?is)<item\b[^>]*>([\s\S]*?)</item>`)
	reRSSCat   = regexp.MustCompile(`(?is)<category\b[^>]*>([\s\S]*?)</category>`)
	reCDATA    = regexp.MustCompile(`(?s)<!\[CDATA\[([\s\S]*?)\]\]>`)
	reHTMLTags = regexp.MustCompile(`<[^>]+>`)
	reSpaces   = regexp.MustCompile(`\s+`)
)

func cleanXML(s string) string {
	s = reCDATA.ReplaceAllString(s, "$1")
	s = html.UnescapeString(reHTMLTags.ReplaceAllString(html.UnescapeString(s), " "))
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func xmlTag(block, tag string) string {
	m := regexp.MustCompile(`(?is)<` + tag + `\b[^>]*>([\s\S]*?)</` + tag + `>`).FindStringSubmatch(block)
	if len(m) < 2 {
		return ""
	}
	return cleanXML(m[1])
}

func parsePubDate(s string) int64 {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC1123, time.RFC1123Z, time.RFC822, time.RFC822Z, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return time.Now().Unix()
}

func compilePattern(pat string) (*regexp.Regexp, error) {
	pat = strings.TrimSpace(pat)
	if pat == "" {
		return nil, fmt.Errorf("empty pattern")
	}
	return regexp.Compile(pat)
}

// MatchRSS matches a post against board slugs, blocked regexes, and rule regexes.
func MatchRSS(title string, cats []string, rules, blocked, boards []string) []string {
	if len(boards) > 0 {
		ok := false
		for _, want := range boards {
			want = strings.ToLower(strings.TrimSpace(want))
			for _, c := range cats {
				if strings.ToLower(strings.TrimSpace(c)) == want {
					ok = true
					break
				}
			}
			if ok {
				break
			}
		}
		if !ok {
			return nil
		}
	}

	for _, pat := range blocked {
		re, err := compilePattern(pat)
		if err != nil {
			continue
		}
		if re.MatchString(title) {
			return nil
		}
	}

	var hits []string
	seen := map[string]bool{}
	for _, pat := range rules {
		re, err := compilePattern(pat)
		if err != nil {
			continue
		}
		if m := re.FindString(title); m != "" && !seen[m] {
			seen[m] = true
			hits = append(hits, m)
		}
	}
	return hits
}

func (a *App) PollRSS(ctx context.Context) error {
	if !a.Cfg.RSS.Archive && len(a.Cfg.RSS.Rules) == 0 {
		return nil
	}
	st, body, err := a.Request(ctx, "GET", RSSURL, BaseURL, nil, false)
	if err != nil || st != 200 || IsCF(body) {
		return fmt.Errorf("rss HTTP %d err=%v", st, err)
	}
	type rssItem struct {
		idStr, title, link, desc, author, board string
		idNum, pubUnix                          int64
		cats                                    []string
	}
	var posts []rssItem
	nowUnix := time.Now().Unix()
	for _, m := range reRSSItem.FindAllStringSubmatch(body, -1) {
		it := m[1]
		link := xmlTag(it, "link")
		pm := rePostID.FindStringSubmatch(link)
		if len(pm) < 2 {
			pm = rePostID.FindStringSubmatch(xmlTag(it, "guid"))
		}
		if len(pm) < 2 {
			continue
		}
		idNum, _ := strconv.ParseInt(pm[1], 10, 64)
		var cats []string
		for _, cm := range reRSSCat.FindAllStringSubmatch(it, -1) {
			if c := strings.ToLower(cleanXML(cm[1])); c != "" {
				cats = append(cats, c)
			}
		}
		board := ""
		if len(cats) > 0 {
			board = cats[0]
		}
		posts = append(posts, rssItem{
			idStr:   pm[1],
			idNum:   idNum,
			title:   xmlTag(it, "title"),
			link:    link,
			desc:    trunc(xmlTag(it, "description"), 500),
			author:  xmlTag(it, "dc:creator"),
			board:   board,
			pubUnix: parsePubDate(xmlTag(it, "pubDate")),
			cats:    cats,
		})
	}
	if len(posts) == 0 {
		return nil
	}

	if a.Cfg.RSS.Archive && a.DB != nil {
		inserted := 0
		for i := len(posts) - 1; i >= 0; i-- {
			p := posts[i]
			ok, err := a.DB.InsertPost(Post{
				ID:        p.idNum,
				Title:     p.title,
				Desc:      p.desc,
				Link:      p.link,
				Board:     p.board,
				Author:    p.author,
				PubUnix:   p.pubUnix,
				FetchedAt: nowUnix,
			})
			if err != nil {
				log.Printf("[rss] archive post-%d error: %v", p.idNum, err)
			} else if ok {
				inserted++
			}
		}
		if inserted > 0 {
			log.Printf("[rss] archived %d new posts", inserted)
		}
	}

	if len(a.Cfg.RSS.Rules) == 0 {
		return nil
	}

	if !a.State.RSSInitialized {
		ids := make([]string, len(posts))
		for i, p := range posts {
			ids[i] = p.idStr
		}
		_ = a.State.Update(func(s *State) { s.RSSInitialized, s.RSSSeen = true, ids })
		log.Printf("[rss] push baseline=%d posts", len(ids))
		return nil
	}
	seenSet := map[string]bool{}
	for _, id := range a.State.RSSSeen {
		seenSet[id] = true
	}
	seen := append([]string(nil), a.State.RSSSeen...)
	for i := len(posts) - 1; i >= 0; i-- {
		p := posts[i]
		if seenSet[p.idStr] {
			continue
		}
		if hits := MatchRSS(p.title, p.cats, a.Cfg.RSS.Rules, a.Cfg.RSS.Blocked, a.Cfg.RSS.Boards); len(hits) > 0 {
			title := p.title
			if p.board != "" {
				title = fmt.Sprintf("[%s] %s", p.board, p.title)
			}
			msg := "命中：" + strings.Join(hits, "、")
			if p.desc != "" {
				msg += "\n" + trunc(p.desc, 280)
			}
			if err := a.SendBark(ctx, title, msg, p.link, "active"); err != nil {
				_ = a.State.Update(func(s *State) { s.RSSSeen = seen })
				return err
			}
			log.Printf("[rss] pushed post-%s hits=%v", p.idStr, hits)
		}
		seen = append([]string{p.idStr}, seen...)
		seenSet[p.idStr] = true
	}
	return a.State.Update(func(s *State) { s.RSSSeen = seen })
}
