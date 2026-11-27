// Command workorder-web 启动面向客户的网站：宣传页、下单、查进度、在线客服。
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"workorder/internal/ai"
	"workorder/internal/config"
	"workorder/internal/sitecfg"
	"workorder/internal/store"
	"workorder/internal/web"
)

func main() {
	check := flag.Bool("check", false, "只做配置/数据库自检后退出")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	tz, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		log.Fatalf("时区错误: %v", err)
	}
	st, err := store.Open(cfg.DataDir+"/workorder.db", tz)
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	site := sitecfg.Load(cfg.SiteJSON)
	engine := ai.New(nil, cfg.AIBaseURL, cfg.AIModel, cfg.AIKey, cfg.AITimeout, site)
	if err := engine.LoadKB(cfg.DataDir + "/kb"); err != nil {
		log.Printf("加载知识库失败: %v", err)
	}

	if *check {
		log.Printf("数据目录: %s", cfg.DataDir)
		log.Printf("站点: %s（%d 个服务项）", site.Name, len(site.Services))
		log.Printf("AI: %s", aiMode(cfg))
		log.Printf("知识库: %d 段", len(engine.KB))
		log.Println("自检通过")
		return
	}

	srv, err := web.New(cfg, st, site, engine)
	if err != nil {
		log.Fatalf("初始化网站失败: %v", err)
	}
	httpServer := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       90 * time.Second,
	}

	go func() {
		log.Printf("网站已启动: http://%s （站点：%s）", cfg.Addr(), site.Name)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("监听失败: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("关闭失败: %v", err)
	}
	log.Println("已退出")
}

func aiMode(cfg config.Config) string {
	if cfg.AIBaseURL == "" || cfg.AIModel == "" {
		return "未配置，使用规则 + 知识库"
	}
	return cfg.AIModel + " @ " + cfg.AIBaseURL
}
