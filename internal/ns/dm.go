package ns

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
)

var (
	rePostID = regexp.MustCompile(`post-(\d+)`)
	reImgMD  = regexp.MustCompile(`!\[[^\]]*\]\((https?://[^\s)]+)\)`)
)

type dmListItem struct {
	SenderID     int    `json:"sender_id"`
	ReceiverID   int    `json:"receiver_id"`
	SenderName   string `json:"sender_name"`
	ReceiverName string `json:"receiver_name"`
	MaxID        int64  `json:"max_id"`
}

func inferUID(items []dmListItem) int {
	for _, c := range items {
		if c.SenderName == "系统通知" && c.ReceiverID > 0 {
			return c.ReceiverID
		}
		if c.ReceiverName == "系统通知" && c.SenderID > 0 {
			return c.SenderID
		}
	}
	return 0
}

func (a *App) dmFail(ctx context.Context, reason string) error {
	log.Printf("[dm] fail: %s", reason)
	alert := false
	_ = a.State.Update(func(s *State) {
		s.DMFailCount++
		if s.DMFailCount >= 3 && !s.DMAlerted {
			s.DMAlerted = true
			alert = true
		}
	})
	if alert {
		_ = a.SendBark(ctx, "NodeSeek 私信监控告警", "连续 3 次失败："+reason, BaseURL+"/notification", "timeSensitive")
	}
	return fmt.Errorf("%s", reason)
}

func (a *App) PollDM(ctx context.Context) error {
	st, body, err := a.Request(ctx, "GET", BaseURL+"/api/notification/message/list", BaseURL+"/notification", nil, true)
	if err != nil {
		return a.dmFail(ctx, err.Error())
	}
	if st == 403 && IsCF(body) {
		return a.dmFail(ctx, "403 Cloudflare 拦截")
	}
	var list struct {
		Success  bool         `json:"success"`
		MsgArray []dmListItem `json:"msgArray"`
	}
	if st != 200 || json.Unmarshal([]byte(body), &list) != nil || !list.Success {
		return a.dmFail(ctx, fmt.Sprintf("HTTP %d（Cookie 可能失效）", st))
	}

	myUID := a.Cfg.MyUID
	if myUID == 0 {
		myUID = a.State.MyUID
	}
	if myUID == 0 {
		if u := inferUID(list.MsgArray); u > 0 {
			myUID = u
			_ = a.State.Update(func(s *State) { s.MyUID = u })
		}
	}

	if !a.State.DMInitialized {
		var base int64
		for _, c := range list.MsgArray {
			if c.MaxID > base {
				base = c.MaxID
			}
		}
		_ = a.State.Update(func(s *State) {
			s.DMInitialized, s.DMCursor, s.DMFailCount = true, base, 0
		})
		log.Printf("[dm] baseline cursor=%d my_uid=%d", base, myUID)
		return nil
	}

	sort.Slice(list.MsgArray, func(i, j int) bool { return list.MsgArray[i].MaxID < list.MsgArray[j].MaxID })
	cursor := a.State.DMCursor
	newCursor := cursor

	for _, c := range list.MsgArray {
		if c.MaxID <= cursor {
			continue
		}
		peer := c.SenderID
		if myUID > 0 && c.SenderID == myUID {
			peer = c.ReceiverID
		}
		cst, cbody, err := a.Request(ctx, "GET", fmt.Sprintf("%s/api/notification/message/with/%d", BaseURL, peer), BaseURL+"/notification", nil, true)
		var conv struct {
			Success bool `json:"success"`
			TalkTo  struct {
				MemberName string `json:"member_name"`
			} `json:"talkTo"`
			MsgArray []struct {
				ID       int64  `json:"id"`
				SenderID int    `json:"sender_id"`
				Content  string `json:"content"`
			} `json:"msgArray"`
		}
		if err != nil || cst != 200 || json.Unmarshal([]byte(cbody), &conv) != nil || !conv.Success {
			_ = a.State.Update(func(s *State) {
				if newCursor > s.DMCursor {
					s.DMCursor = newCursor
				}
			})
			return a.dmFail(ctx, fmt.Sprintf("拉取私信详情失败 HTTP %d", cst))
		}
		name := strings.TrimSpace(conv.TalkTo.MemberName)
		if name == "" {
			name = fmt.Sprintf("UID %d", peer)
		}
		isSys := name == "系统通知"
		sort.Slice(conv.MsgArray, func(i, j int) bool { return conv.MsgArray[i].ID < conv.MsgArray[j].ID })
		for _, m := range conv.MsgArray {
			if m.ID <= cursor {
				continue
			}
			if (m.SenderID == peer || (myUID > 0 && m.SenderID != myUID)) && (a.Cfg.DM.IncludeSystem || !isSys) {
				title := "NodeSeek 私信 · " + name
				link := BaseURL + "/notification"
				if isSys {
					title = "NodeSeek 系统通知"
					if pm := rePostID.FindStringSubmatch(m.Content); len(pm) == 2 {
						link = fmt.Sprintf("%s/post-%s-1", BaseURL, pm[1])
					}
				}
				text := trunc(strings.TrimSpace(reImgMD.ReplaceAllString(m.Content, "[图片]")), 500)
				if err := a.SendBark(ctx, title, text, link, "timeSensitive"); err != nil {
					_ = a.State.Update(func(s *State) {
						if newCursor > s.DMCursor {
							s.DMCursor = newCursor
						}
					})
					return err
				}
				log.Printf("[dm] pushed id=%d from=%s", m.ID, name)
			}
			if m.ID > newCursor {
				newCursor = m.ID
			}
		}
		if c.MaxID > newCursor {
			newCursor = c.MaxID
		}
	}

	wasAlerted := a.State.DMAlerted
	_ = a.State.Update(func(s *State) {
		if newCursor > s.DMCursor {
			s.DMCursor = newCursor
		}
		s.DMFailCount, s.DMAlerted = 0, false
	})
	if wasAlerted {
		_ = a.SendBark(ctx, "NodeSeek 私信监控已恢复", "私信轮询已恢复正常", BaseURL+"/notification", "active")
	}
	return nil
}
