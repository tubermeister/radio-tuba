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

	err := Run()
	if err != nil {
		fmt.Print(err)
		os.Exit(1)
	}
}

func Run() error {
	// 1. logger, then godotenv.Load(".env") (a missing file is only logged, as now)
	// 2. cfg, err := loadConfig(os.Getenv)
	// 3. ctx, stop := signal.NotifyContext(...); defer stop()
	// 4. radioHandlers, err := radio.Start(ctx, radio.Config{...})
	// 5. public, err := site.New(site.Config{...}, radioHandlers.Public)
	// 6. return serve(ctx, cfg, public, radioHandlers.Voice, logger)

	logger := slog.Default()
	// Stop cleanly on Ctrl+C or when systemd sends SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := godotenv.Load(".env"); err != nil {
		logger.Error("couldn't load .env file", "error", err)
	}
	config, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	fmt.Println(config)

	// The radio plays from now until ctx is cancelled.
	radioHandlers, err := radio.Start(ctx, radio.Config{
		DataDir:      config.radioData,
		MaxListeners: config.maxListeners,
		Logger:       logger,
	})
	if err != nil {
		return err
	}

	err = serve(ctx, config, radioHandlers.Public, radioHandlers.Voice, logger)
	if err != nil {
		return err
	}

	return nil

}
