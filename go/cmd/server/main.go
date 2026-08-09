//go:build !js

// Native server entrypoint.
package main

import (
	"log"
	"net/http"
	"os"

	"github.com/xeltra233/cf-worker-ai/internal/gateway"
)

func main() {
	address := listenAddress(os.Getenv)

	server := &http.Server{
		Addr:              address,
		Handler:           gateway.NewHandler(os.Getenv),
		ReadHeaderTimeout: gateway.DefaultReadHeaderTimeout,
		IdleTimeout:       2 * gateway.DefaultReadHeaderTimeout,
		MaxHeaderBytes:    1 << 20,
	}
	log.Printf("cf-worker-ai server listening on %s", address)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func listenAddress(getenv func(string) string) string {
	if address := getenv("LISTEN_ADDR"); address != "" {
		return address
	}
	if port := getenv("PORT"); port != "" {
		return ":" + port
	}
	return ":8080"
}
