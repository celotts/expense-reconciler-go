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

	_ "time/tzdata"

	"expense-reconciler-go/configs"
	httpx "expense-reconciler-go/internal/infrastructure/http"
	"expense-reconciler-go/internal/infrastructure/postgres"
)

func main() {
	cfg := configs.Load()
	if err := cfg.Validate(); err != nil {
		log.Fatalf("configuración insegura: %v", err)
	}
	if cfg.JWTSecret == configs.DefaultJWTSecret {
		log.Println("AVISO: JWT_SECRET es el conocido de desarrollo. Solo para local; cámbialo antes de exponer el sistema.")
	}
	ctx := context.Background()
	if len(os.Args) > 1 && os.Args[1] == "limpiar-tickets-demo" {
		dryRun := len(os.Args) == 3 && os.Args[2] == "--dry-run"
		if len(os.Args) > 3 || (len(os.Args) == 3 && !dryRun) {
			log.Fatal("uso: api limpiar-tickets-demo [--dry-run]")
		}
		if err := runDemoTicketCleanup(ctx, cfg, dryRun); err != nil {
			log.Fatalf("limpieza de tickets demo: %v", err)
		}
		return
	}
	pool, err := postgres.NewPool(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("no se pudo conectar a la base de datos: %v", err)
	}
	defer pool.Close()
	if err := os.MkdirAll(cfg.FileStorageDir, 0o750); err != nil {
		log.Fatalf("no se pudo crear el directorio de archivos: %v", err)
	}
	app := httpx.NewApp(cfg, pool)
	if err := app.Migrate(ctx); err != nil {
		log.Fatalf("migraciones: %v", err)
	}
	if cfg.SeedDemo && cfg.DemoAllowed() {
		if err := app.SeedDemo(ctx); err != nil {
			log.Fatalf("seed demo: %v", err)
		}
		log.Println("demo sembrada (SEED_DEMO=true en local/test): acceso demo disponible en el login")
	} else {
		// Sin demo no debe quedar la puerta trasera sembrada de antes:
		// se desactivan las cuentas demo y se revocan sus sesiones.
		if n, err := app.DisableDemo(ctx); err != nil {
			log.Printf("no se pudieron desactivar las cuentas demo: %v", err)
		} else if n > 0 {
			log.Printf("demo desactivada: %d cuenta(s) demo desactivadas y sesiones revocadas", n)
		} else {
			log.Println("demo desactivada: el login no anuncia credenciales demo")
		}
	}
	srv := app.Server()
	go func() {
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			log.Printf("expense-reconciler-go escuchando en https://localhost:%s", cfg.Port)
			if err := srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Fatalf("servidor TLS: %v", err)
			}
			return
		}
		log.Printf("expense-reconciler-go escuchando en http://localhost:%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("servidor: %v", err)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Println("servidor detenido")
}
