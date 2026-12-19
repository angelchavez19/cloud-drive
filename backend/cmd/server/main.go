package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"cloud-drive/backend/internal/auth"
	"cloud-drive/backend/internal/config"
)

func main() {
	cfg := config.Load()

	httpClient := &http.Client{Timeout: 10 * time.Second}
	cognitoClient := auth.NewCognitoClient(cfg, httpClient)
	jwksVerifier := auth.NewJWKSVerifier(cfg, httpClient)
	authHandler := auth.NewHandler(cfg, cognitoClient, jwksVerifier)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	authHandler.RegisterRoutes(mux)

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           withCORS(cfg.FrontendURL, mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	if missing := cfg.MissingCognitoVars(); len(missing) > 0 {
		log.Printf("Warning: Cognito env vars not set yet: %v (copy backend/.env.example to backend/.env)", missing)
	}

	go func() {
		log.Printf("CloudDrive Go backend listening on http://localhost:%s (frontend: %s)", cfg.Port, cfg.FrontendURL)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server failed: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("graceful shutdown failed: %v", err)
	}
}

func withCORS(allowedOrigin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin == allowedOrigin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
