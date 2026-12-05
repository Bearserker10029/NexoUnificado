package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	for _, argument := range os.Args[1:] {
		if argument == "--healthcheck" {
			config, err := loadConfig()
			if err != nil {
				log.Print("healthcheck: configuración inválida")
				os.Exit(1)
			}
			app, err := newApp(config)
			if err != nil {
				log.Print("healthcheck: no se pudo inicializar")
				os.Exit(1)
			}
			if err := app.healthcheck(); err != nil {
				log.Print("healthcheck: el servicio no responde")
				os.Exit(1)
			}
			return
		}
	}

	config, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	app, err := newApp(config)
	if err != nil {
		log.Fatal(err)
	}
	server := &http.Server{
		Addr:              ":" + config.Port,
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	stop, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	go app.seedProviderAccount(stop)
	<-stop.Done()
	shutdown, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdown); err != nil {
		log.Print("apagado forzado")
	}
}
