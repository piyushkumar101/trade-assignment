//go:build e2e

package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/fergusstrange/embedded-postgres"
	"github.com/gin-gonic/gin"
)

type e2ePrices struct{}

func (e2ePrices) Price(_ context.Context, symbol string) (int64, error) {
	if _, ok := upstoxInstruments[symbol]; !ok {
		return 0, ErrUnknownSymbol
	}
	return 1500000, nil // INR 15,000, in paise.
}
func (e2ePrices) EstimateFees(context.Context, string, string, int64) (FeeBreakdown, error) {
	return FeeBreakdown{Brokerage: 3, STT: 10, GST: 1, StampDuty: 2, Other: 4}, nil
}

func TestPostgresAPIEndToEnd(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..", "..", "work", "postgres-e2e"))
	if err != nil {
		t.Fatal(err)
	}
	port := freeTCPPort(t)
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(embeddedpostgres.V16).
		Username("stocky").Password("stocky").Database("assignment").
		Port(uint32(port)).RuntimePath(filepath.Join(root, "runtime")).
		CachePath(filepath.Join(root, "cache")).StartTimeout(90 * time.Second))
	if err := pg.Start(); err != nil {
		t.Fatalf("start PostgreSQL: %v", err)
	}
	t.Cleanup(func() {
		if err := pg.Stop(); err != nil {
			t.Errorf("stop PostgreSQL: %v", err)
		}
	})
	db, err := sql.Open("pgx", fmt.Sprintf("postgres://stocky:stocky@localhost:%d/assignment?sslmode=disable", port))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		t.Fatalf("connect PostgreSQL: %v", err)
	}
	if err := Migrate(ctx, db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := &Store{DB: db}
	prices := e2ePrices{}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/healthz", func(c *gin.Context) { c.JSON(200, gin.H{"status": "ok"}) })
	router.POST("/reward", rewardHandler(store, prices, prices))
	router.GET("/today-stocks/:userId", todayHandler(store))
	router.GET("/historical-inr/:userId", historicalHandler(store))
	router.GET("/stats/:userId", statsHandler(store, prices))
	router.GET("/portfolio/:userId", portfolioHandler(store, prices))
	router.GET("/prices/:symbol", priceHandler(store))

	now := time.Now().UTC().Truncate(time.Second)
	todayReq := RewardRequest{UserID: "e2e-user", Symbol: "RELIANCE", Quantity: "1.250000", RewardedAt: now}
	postReward := func(req RewardRequest, key string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(req)
		request := httptest.NewRequest(http.MethodPost, "/reward", bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}
	created := postReward(todayReq, "e2e-today-1")
	if created.Code != http.StatusCreated {
		t.Fatalf("POST /reward status=%d body=%s", created.Code, created.Body.String())
	}
	if replay := postReward(todayReq, "e2e-today-1"); replay.Code != http.StatusCreated {
		t.Fatalf("idempotent replay status=%d body=%s", replay.Code, replay.Body.String())
	}
	conflictReq := todayReq
	conflictReq.Quantity = "2.000000"
	if conflict := postReward(conflictReq, "e2e-today-1"); conflict.Code != http.StatusConflict {
		t.Fatalf("idempotency conflict status=%d body=%s", conflict.Code, conflict.Body.String())
	}
	var rewardCount, ledgerCount int
	if err := db.QueryRow(`SELECT count(*) FROM rewards WHERE user_id='e2e-user'`).Scan(&rewardCount); err != nil || rewardCount != 1 {
		t.Fatalf("rewards count=%d err=%v", rewardCount, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM ledger_entries WHERE journal_id=(SELECT id FROM rewards WHERE idempotency_key='e2e-today-1')`).Scan(&ledgerCount); err != nil || ledgerCount != 6 {
		t.Fatalf("ledger lines=%d err=%v", ledgerCount, err)
	}
	var unbalanced int
	if err := db.QueryRow(`SELECT count(*) FROM (SELECT commodity FROM ledger_entries GROUP BY commodity HAVING sum(CASE side WHEN 'debit' THEN amount ELSE -amount END)<>0) q`).Scan(&unbalanced); err != nil || unbalanced != 0 {
		t.Fatalf("unbalanced commodities=%d err=%v", unbalanced, err)
	}
	for _, path := range []string{"/healthz", "/today-stocks/e2e-user", "/stats/e2e-user", "/portfolio/e2e-user", "/prices/RELIANCE"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Errorf("GET %s status=%d body=%s", path, response.Code, response.Body.String())
		}
		if path == "/today-stocks/e2e-user" && !bytes.Contains(response.Body.Bytes(), []byte(`"quantity":"1.250000"`)) {
			t.Errorf("today rewards response missing fractional quantity: %s", response.Body.String())
		}
		if path == "/stats/e2e-user" && !bytes.Contains(response.Body.Bytes(), []byte(`"current_portfolio_value_inr":"18750.00"`)) {
			t.Errorf("stats response has wrong portfolio value: %s", response.Body.String())
		}
	}
	yesterday := now.Add(-24 * time.Hour)
	yesterdayReward := RewardRequest{UserID: "e2e-user", Symbol: "RELIANCE", Quantity: "0.500000", RewardedAt: yesterday}
	if _, err := store.Reward(ctx, yesterdayReward, "e2e-yesterday-1", 1500000, FeeBreakdown{}); err != nil {
		t.Fatalf("yesterday reward: %v", err)
	}
	closeAt := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 23, 50, 0, 0, time.UTC)
	if err := store.SavePrice(ctx, "RELIANCE", 1500000, closeAt); err != nil {
		t.Fatal(err)
	}
	if err := store.Snapshot(ctx, closeAt); err != nil {
		t.Fatalf("daily snapshot: %v", err)
	}
	history := httptest.NewRecorder()
	router.ServeHTTP(history, httptest.NewRequest(http.MethodGet, "/historical-inr/e2e-user", nil))
	if history.Code != http.StatusOK || !bytes.Contains(history.Body.Bytes(), []byte("7500")) {
		t.Fatalf("historical valuation status=%d body=%s", history.Code, history.Body.String())
	}
}

func freeTCPPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port
}
