// Command nexo-workspace sirve el "Nexo Workspace Shell": un shell propio
// con pestanas persistentes y vista dividida que incrusta las aplicaciones de
// la plataforma (Nextcloud, AIRI, Office/Collabora, Element, Grafana,
// Telefonia) en iframes del mismo origen HTTPS.
//
// El shell no implementa un login propio: reutiliza la sesion que ya existe
// en el navegador (Keycloak/Nextcloud) y, cuando no la hay, redirige al
// acceso unico. Por eso todas las aplicaciones incrustadas comparten cookies
// y no hay problemas de CORS ni de cookies de terceros.
package main

import (
	"context"
	"errors"
	"io"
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

// newInternalHTTPClient es el cliente para hablar con servicios internos de
// la red de Docker. No usa proxy del entorno ni hereda tiempos de espera
// largos: cada llamada saliente tiene su propio limite.
func newInternalHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			MaxIdleConns:          10,
			MaxIdleConnsPerHost:   2,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: timeout,
			ExpectContinueTimeout: time.Second,
		},
	}
}

func runHealthcheck() {
	config, err := loadConfig()
	if err != nil {
		log.Print("healthcheck: configuracion invalida")
		os.Exit(1)
	}
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get("http://127.0.0.1:" + config.Port + "/healthz")
	if err != nil {
		log.Print("healthcheck: el servicio no responde")
		os.Exit(1)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1024))
	if response.StatusCode != http.StatusOK {
		log.Printf("healthcheck: healthz respondio HTTP %d", response.StatusCode)
		os.Exit(1)
	}
}
