// Command backend is ITMO.Widgets Backend: the configuration from the environment, JSON logs to stdout, and the app
// until SIGTERM or SIGINT. It exits 0 after a clean shutdown and 1 when the configuration is invalid, the port is
// taken, or the schema does not match this binary.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/app"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
)

func main() { os.Exit(run()) }

func run() int {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)

	// The error names the variables and the rule they break, never a value.
	cfg, err := config.FromEnv()
	if err != nil {
		log.Error("invalid configuration", "error", err.Error())
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		stop() // a second signal kills the process at once
	}()

	a, err := app.New(ctx, cfg, app.Options{Log: log})
	if err != nil {
		log.Error("startup failed", "error", err.Error())
		return 1
	}
	if err := a.Run(ctx); err != nil {
		log.Error("backend stopped with an error", "error", err.Error())
		return 1
	}
	return 0
}
