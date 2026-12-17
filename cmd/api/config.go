package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sirupsen/logrus"
)

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
func envInt(key string, fallback int64) int64 {
	v, err := strconv.ParseInt(os.Getenv(key), 10, 64)
	if err != nil || v < 0 {
		return fallback
	}
	return v
}

type PriceProvider interface {
	Price(context.Context, string) (int64, error)
}
type FeeProvider interface {
	EstimateFees(context.Context, string, string, int64) (FeeBreakdown, error)
}
type FeeRates struct{ Brokerage, STT, GST, StampDuty int64 }

type DemoProvider struct{ Fees FeeRates }

var demoBasePrices = map[string]int64{
	"RELIANCE": 1450000, "TCS": 3850000, "INFY": 1650000,
	"HDFCBANK": 1720000, "ICICIBANK": 1250000, "ITC": 440000,
}

func (p DemoProvider) Price(_ context.Context, symbol string) (int64, error) {
	base, ok := demoBasePrices[strings.ToUpper(strings.TrimSpace(symbol))]
	if !ok {
		return 0, ErrUnknownSymbol
	}
	// Demo quotes vary by up to 1% around a hypothetical base price.
	return base + int64(rand.Int63n(base/50+1)) - base/100, nil
}

func (p DemoProvider) EstimateFees(_ context.Context, _ string, quantity string, pricePaise int64) (FeeBreakdown, error) {
	qty, err := parseQuantity(quantity)
	if err != nil || qty <= 0 || pricePaise <= 0 {
		return FeeBreakdown{}, ErrInvalid
	}
	if qty > math.MaxInt64/pricePaise {
		return FeeBreakdown{}, ErrInvalid
	}
	tradeValue := pricePaise * qty / 1_000_000
	brokerage := tradeValue * p.Fees.Brokerage / 10_000
	return FeeBreakdown{
		Brokerage: brokerage,
		STT:       tradeValue * p.Fees.STT / 10_000,
		GST:       brokerage * p.Fees.GST / 10_000,
		StampDuty: tradeValue * p.Fees.StampDuty / 10_000,
	}, nil
}

func selectProvider() (PriceProvider, FeeProvider, error) {
	switch strings.ToLower(strings.TrimSpace(env("BROKER_MODE", "demo"))) {
	case "demo":
		fees := FeeRates{Brokerage: envInt("BROKERAGE_BPS", 3), STT: envInt("STT_BPS", 10), GST: envInt("GST_BPS", 1800), StampDuty: envInt("STAMP_DUTY_BPS", 15)}
		p := DemoProvider{Fees: fees}
		return p, p, nil
	case "upstox":
		token := strings.TrimSpace(os.Getenv("UPSTOX_ACCESS_TOKEN"))
		if token == "" {
			return nil, nil, ErrProviderNotConfigured
		}
		p := NewUpstoxClient(token, env("UPSTOX_API_BASE_URL", "https://api.upstox.com"))
		return p, p, nil
	default:
		return nil, nil, fmt.Errorf("BROKER_MODE must be demo or upstox")
	}
}

func runPriceWorker(ctx context.Context, s *Store, p PriceProvider, every time.Duration, l *logrus.Logger) {
	refresh := func() {
		now := time.Now().UTC()
		for symbol := range upstoxInstruments {
			price, err := p.Price(ctx, symbol)
			if err != nil {
				l.WithError(err).WithField("symbol", symbol).Error("price refresh failed")
				continue
			}
			if err := s.SavePrice(ctx, symbol, price, now); err != nil {
				l.WithError(err).WithField("symbol", symbol).Error("price save failed")
			}
		}
		if err := s.Snapshot(ctx, now); err != nil {
			l.WithError(err).Error("daily valuation snapshot failed")
		}
	}
	refresh()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			refresh()
		}
	}
}
func requestLogger(l *logrus.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		l.WithFields(logrus.Fields{"method": c.Request.Method, "path": c.FullPath(), "status": c.Writer.Status(), "duration_ms": time.Since(start).Milliseconds()}).Info("http request")
	}
}
func writeError(c *gin.Context, err error) {
	status, code := http.StatusInternalServerError, "internal_error"
	switch err {
	case ErrInvalid:
		status, code = 400, "invalid_request"
	case ErrUnknownSymbol:
		status, code = 400, "unknown_symbol"
	case ErrNotFound:
		status, code = 404, "not_found"
	case ErrStalePrice:
		status, code = 503, "price_unavailable"
	case ErrProviderNotConfigured:
		status, code = 503, "provider_not_configured"
	}
	if errors.Is(err, ErrProviderUnavailable) {
		status, code = http.StatusServiceUnavailable, "provider_unavailable"
	}
	if strings.Contains(err.Error(), "idempotency_conflict") {
		status, code = 409, "idempotency_conflict"
	}
	c.JSON(status, gin.H{"error": gin.H{"code": code, "message": err.Error()}})
}
