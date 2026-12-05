// Command nexo-attendance registra entradas, salidas y descansos de cada
// persona y expone reportes para administradores y Recursos Humanos.
//
// No tiene login propio: reutiliza la sesión firmada nexo_voip que emite el
// SSO de Nexo o, como respaldo, la sesión de Nextcloud por OCS. Todas las
// consultas se filtran por la empresa de la sesión.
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
			runHealthcheck()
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
	defer app.store.Close()

	server := &http.Server{
		Addr:              ":" + config.Port,
		Handler:           app.routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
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
	<-stop.Done()
	shutdown, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	if err := server.Shutdown(shutdown); err != nil {
		log.Print("apagado forzado")
	}
}

func runHealthcheck() {
	config, err := loadConfig()
	if err != nil {
		log.Print("healthcheck: configuración inválida")
		os.Exit(1)
	}
	store, err := newStore(config)
	if err != nil {
		log.Print("healthcheck: base de datos no disponible")
		os.Exit(1)
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := store.Ping(ctx); err != nil {
		log.Print("healthcheck: la base de datos no responde")
		os.Exit(1)
	}
}
