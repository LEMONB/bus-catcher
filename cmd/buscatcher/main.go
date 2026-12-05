package main

import (
	"buscatcher/internal/app"
	"context"
	webpush "github.com/SherClockHolmes/webpush-go"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "vapid" {
		private, public, err := webpush.GenerateVAPIDKeys()
		if err != nil {
			log.Fatal(err)
		}
		os.Stdout.WriteString("VAPID_PRIVATE_KEY=" + private + "\nVAPID_PUBLIC_KEY=" + public + "\n")
		return
	}
	dir := env("DATA_DIR", "./var")
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Fatal(err)
	}
	a, err := app.New(filepath.Join(dir, "buscatcher.db"), env("CATALOGUE_PATH", "data/catalogue.json"), env("PUBLIC_ORIGIN", "http://localhost:3000"), os.Getenv("VAPID_PUBLIC_KEY"), os.Getenv("VAPID_PRIVATE_KEY"), os.Getenv("VAPID_CONTACT"))
	if err != nil {
		log.Fatal(err)
	}
	defer a.DB.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); a.Run(ctx) }()
	srv := &http.Server{Addr: net.JoinHostPort(env("LISTEN_HOST", "127.0.0.1"), env("PORT", "3001")), Handler: a.Handler(env("DIST_DIR", "dist")), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 << 10}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}()
	log.Printf("BusCatcher listening on %s", srv.Addr)
	if err = srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		stop()
		log.Print(err)
	}
	<-done
}
