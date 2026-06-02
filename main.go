package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/dashchunggk/Discord-Webhook/pkg/monitor"
)

func main() {
	logFilePath := os.Getenv("LOG_FILE_PATH")
	if logFilePath == "" {
		logFilePath = "access.log"
	}

	webhookURL := os.Getenv("DISCORD_WEBHOOK_URL")
	if webhookURL == "" {
		log.Println("Warning: DISCORD_WEBHOOK_URL is not set. Alerts will fail to send.")
	}

	rateLimitStr := os.Getenv("RATE_LIMIT")
	rateLimit := 1.0
	if rateLimitStr != "" {
		if val, err := strconv.ParseFloat(rateLimitStr, 64); err == nil {
			rateLimit = val
		}
	}

	burstLimitStr := os.Getenv("BURST_LIMIT")
	burstLimit := 5.0
	if burstLimitStr != "" {
		if val, err := strconv.ParseFloat(burstLimitStr, 64); err == nil {
			burstLimit = val
		}
	}

	log.Printf("Starting Nginx Monitor...\nLog File: %s\nRate Limit: %.2f/sec\nBurst Limit: %.2f\n", logFilePath, rateLimit, burstLimit)

	m := monitor.NewNginxMonitor(logFilePath, webhookURL, rateLimit, burstLimit)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigChan
		log.Println("Shutting down...")
		cancel()
	}()

	if err := m.StartTailing(ctx); err != nil && err != context.Canceled {
		log.Fatalf("Monitor error: %v", err)
	}
}
