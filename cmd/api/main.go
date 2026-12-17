package main

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/sirupsen/logrus"
)

func main() {
	logger := logrus.New()
	logger.SetFormatter(&logrus.JSONFormatter{})
	dsn := env("DATABASE_URL", "postgres://stocky:stocky@localhost:5432/assignment?sslmode=disable")
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("database unavailable: %v", err)
	}
	if err := Migrate(ctx, db); err != nil {
		log.Fatalf("migration failed: %v", err)
	}
	if strings.EqualFold(env("APP_ENV", "development"), "production") && !strings.EqualFold(env("BROKER_MODE", "demo"), "upstox") {
		log.Fatal("BROKER_MODE=upstox is required in production; demo quotes and fee estimates are not production data")
	}
	store := &Store{DB: db}
	prices, feeProvider, err := selectProvider()
	if err != nil {
		log.Fatalf("provider configuration: %v", err)
	}
	interval, _ := time.ParseDuration(env("PRICE_REFRESH_INTERVAL", "1h"))
	if interval <= 0 {
		interval = time.Hour
	}
	go runPriceWorker(ctx, store, prices, interval, logger)
	if strings.EqualFold(env("APP_ENV", "development"), "production") {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery(), requestLogger(logger))
	r.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	r.POST("/reward", rewardHandler(store, prices, feeProvider))
	r.GET("/today-stocks/:userId", todayHandler(store))
	r.GET("/historical-inr/:userId", historicalHandler(store))
	r.GET("/stats/:userId", statsHandler(store, prices))
	r.GET("/portfolio/:userId", portfolioHandler(store, prices))
	r.GET("/prices/:symbol", priceHandler(store))
	server := &http.Server{Addr: env("HTTP_ADDR", ":8080"), Handler: r, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		logger.Infof("http server listening on %s", server.Addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Fatal(err)
		}
	}()
	<-ctx.Done()
	shutdown, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := server.Shutdown(shutdown); err != nil {
		logger.Errorf("server shutdown: %v", err)
	}
}
