package main

import (
	"log"
	"time"

	"github.com/gin-gonic/gin"

	"tg_aggregator/internal/auth"
	"tg_aggregator/internal/collector"
	"tg_aggregator/internal/config"
	"tg_aggregator/internal/db"
	"tg_aggregator/internal/handlers"
	"tg_aggregator/internal/publisher"
)

type stdLogger struct{}

func (stdLogger) Printf(format string, v ...interface{}) { log.Printf(format, v...) }

func main() {
	cfg := config.Load()

	d, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatal(err)
	}

	// seed admin
	if n, _ := d.CountUsers(); n == 0 {
		hash, err := auth.HashPassword(cfg.AdminPass)
		if err != nil {
			log.Printf("hash failed: %v", err)
		} else {
			_, err := d.CreateUser(cfg.AdminUser, hash, true)
			if err != nil {
				log.Printf("seed admin failed: %v", err)
			} else {
				log.Printf("seeded admin user %s", cfg.AdminUser)
			}
		}
	}

	h := handlers.New(d, stdLogger{})

	// background jobs
	go func() {
		for {
			collector.CollectAll(d, stdLogger{})
			time.Sleep(cfg.CollectEvery)
		}
	}()
	go func() {
		for {
			publisher.PublishPending(d, stdLogger{})
			time.Sleep(cfg.PublishEvery)
		}
	}()

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	h.Register(r)

	log.Printf("listening on %s", cfg.Addr)
	if err := r.Run(cfg.Addr); err != nil {
		log.Fatal(err)
	}
}
