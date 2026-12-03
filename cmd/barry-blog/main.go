package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"radio-tuba/internal/radio"
	"syscall"

	"github.com/joho/godotenv"
)

func main() {

	err := run()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {

	logger := slog.Default()
	// stop cleanly on Ctrl+C or when systemd sends SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := godotenv.Load(".env"); err != nil {
		logger.Error("couldn't load .env file", "error", err)
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	// The radio plays from now until ctx is cancelled.
	radioHandlers, err := radio.Start(ctx, radio.Config{
		DataDir:      cfg.radioData,
		MaxListeners: cfg.maxListeners,
		Logger:       logger,
	})
	if err != nil {
		return err
	}

	return serve(ctx, cfg, radioHandlers.Public, radioHandlers.Voice, logger)

}
