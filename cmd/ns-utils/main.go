package main

import (
	"context"
	"fmt"
	"log"
	mrand "math/rand/v2"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ns-utils/internal/ns"
)

func runDaemon(ctx context.Context, app *ns.App) {
	var wg sync.WaitGroup

	if app.Cfg.Checkin.Enabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parts := strings.Split(app.Cfg.Checkin.Time, ":")
			hh, _ := strconv.Atoi(parts[0])
			mm, _ := strconv.Atoi(parts[1])
			for {
				now := time.Now().In(ns.Shanghai)
				target := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, ns.Shanghai)
				if app.State.LastCheckinDate == now.Format("2006-01-02") {
					target = target.AddDate(0, 0, 1)
				}
				if app.Cfg.Checkin.JitterMinutes > 0 {
					target = target.Add(time.Duration(mrand.IntN(app.Cfg.Checkin.JitterMinutes*60)) * time.Second)
				}
				if w := time.Until(target); w > 0 {
					log.Printf("[checkin] next: %s", target.Format("2006-01-02 15:04:05 MST"))
					select {
					case <-time.After(w):
					case <-ctx.Done():
						return
					}
				}
				if !app.Checkin(ctx) {
					select {
					case <-time.After(30 * time.Minute):
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}

	if app.Cfg.DM.Enabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("[dm] started every %ds", app.Cfg.DM.IntervalSeconds)
			_ = app.PollDM(ctx)
			tk := time.NewTicker(time.Duration(app.Cfg.DM.IntervalSeconds) * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-tk.C:
					_ = app.PollDM(ctx)
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	if app.Cfg.RSS.Enabled && (app.Cfg.RSS.Archive || len(app.Cfg.RSS.Rules) > 0) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			log.Printf("[rss] started every %ds (archive=%v, rules=%d)", app.Cfg.RSS.IntervalSeconds, app.Cfg.RSS.Archive, len(app.Cfg.RSS.Rules))
			if err := app.PollRSS(ctx); err != nil {
				log.Printf("[rss] %v", err)
			}
			tk := time.NewTicker(time.Duration(app.Cfg.RSS.IntervalSeconds) * time.Second)
			defer tk.Stop()
			for {
				select {
				case <-tk.C:
					if err := app.PollRSS(ctx); err != nil {
						log.Printf("[rss] %v", err)
					}
				case <-ctx.Done():
					return
				}
			}
		}()
	}

	if app.Cfg.API.Enabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := app.ServeAPI(ctx); err != nil {
				log.Printf("[api] error: %v", err)
			}
		}()
	}

	<-ctx.Done()
	wg.Wait()
}

func main() {
	cfgPath := os.Getenv("NS_CONFIG")
	if cfgPath == "" {
		cfgPath = "config.yaml"
	}
	cfg, err := ns.LoadConfig(cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	statePath := os.Getenv("NS_STATE")
	if statePath == "" {
		statePath = "data/state.json"
	}
	st, err := ns.LoadState(statePath)
	if err != nil {
		log.Fatalf("load state: %v", err)
	}
	dbPath := os.Getenv("NS_DB")
	if dbPath == "" {
		dbPath = "data/posts.db"
	}
	db, err := ns.OpenPostDB(dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()

	app := ns.NewApp(cfg, st, db)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cmd := "run"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "run":
		runDaemon(ctx, app)
	case "checkin":
		if !app.Checkin(ctx) {
			os.Exit(1)
		}
	case "test-bark":
		if err := app.SendBark(ctx, "ns-utils 测试", "Bark 推送与加密配置正常", ns.BaseURL, "active"); err != nil {
			log.Fatal(err)
		}
		log.Println("Bark 测试推送成功")
	case "test-cookie":
		signed, detail := app.SignedToday(ctx)
		fmt.Printf("流水: signed=%v (%s)\n", signed != nil && *signed, detail)
		code, body, err := app.Request(ctx, "GET", ns.BaseURL+"/api/notification/message/list", ns.BaseURL+"/notification", nil, true)
		fmt.Printf("私信: HTTP %d cf=%v err=%v\n", code, ns.IsCF(body), err)
		code, body, err = app.Request(ctx, "GET", ns.RSSURL, ns.BaseURL, nil, false)
		fmt.Printf("RSS : HTTP %d cf=%v err=%v\n", code, ns.IsCF(body), err)
	default:
		log.Fatalf("unknown cmd: %s (use: run | checkin | test-bark | test-cookie)", cmd)
	}
}
