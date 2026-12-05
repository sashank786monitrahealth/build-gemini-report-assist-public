// upBeat Report Assist: one Go service that serves the web interface, API and voice socket.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/evidence"
	"upbeat-report-assist/internal/server"
	"upbeat-report-assist/internal/store"
	"upbeat-report-assist/internal/web"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("configuration: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var st store.Store = store.NewLocal(cfg.LogDir)
	if cfg.LogStore == "gcs" {
		if st, err = store.NewGCS(ctx, cfg.LogBucket, cfg.LogPrefix); err != nil {
			log.Fatalf("log storage: %v", err)
		}
	}
	var repo *evidence.Repo
	if cfg.EvidenceSource == "gcs" {
		repo, err = evidence.NewGCS(ctx, cfg.EvidenceBucket, cfg.EvidencePrefix, cfg.EvidenceIndexKey)
	} else {
		repo, err = evidence.NewFixtures()
	}
	if err != nil {
		log.Fatalf("evidence: %v", err)
	}
	files, err := web.Files()
	if err != nil {
		log.Fatal(err)
	}
	app, err := server.New(ctx, cfg, repo, st, files)
	if err != nil {
		log.Fatalf("start: %v", err)
	}
	srv := &http.Server{Addr: "127.0.0.1:" + cfg.Port, Handler: app.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		app.Shutdown()
		c, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(c)
	}()
	log.Printf("listening on :%s (mode=%s, logs=%s, evidence=%s, app limit $%.2f, call limit $%.2f)", cfg.Port, cfg.Mode, cfg.LogStore, cfg.EvidenceSource, cfg.AppBudgetUSD, cfg.CallBudgetUSD)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
