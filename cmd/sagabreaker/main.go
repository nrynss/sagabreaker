package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/nrynss/sagabreaker/internal/app"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	settings, err := app.LoadSettings(os.Getenv)
	if err != nil {
		return err
	}
	service, err := app.New(settings)
	if err != nil {
		return err
	}
	defer service.Close()
	ln, err := net.Listen("tcp", settings.Addr)
	if err != nil {
		return err
	}
	log.Printf("Sagabreaker listening on %s", ln.Addr())
	return service.Serve(ctx, ln)
}
