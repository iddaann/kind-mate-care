package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"kindmatecare/backend/internal/config"
	"kindmatecare/backend/internal/db"
	"kindmatecare/backend/internal/handlers"
	"kindmatecare/backend/internal/realtime"
)

func main() {
	cfg := config.Load()

	database, err := db.Open(cfg.DatabasePath)
	if err != nil {
		log.Fatalf("database init error: %v", err)
	}
	defer database.Close()

	if err := db.Seed(database, cfg.PHIEncryptionKey); err != nil {
		log.Fatalf("database seed error: %v", err)
	}

	hub := realtime.NewHub()
	srvHandler := handlers.NewServer(database, cfg, hub)

	httpServer := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srvHandler.Router(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Kind Mate Care backend listening on http://localhost:%s", cfg.Port)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("listen error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	log.Println("Kind Mate Care backend stopped cleanly.")
}
