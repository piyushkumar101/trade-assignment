package main

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

func rewardHandler(s *Store, p PriceProvider, f FeeProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req RewardRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			writeError(c, ErrInvalid)
			return
		}
		key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
		if key == "" {
			writeError(c, ErrInvalid)
			return
		}
		sym := strings.ToUpper(strings.TrimSpace(req.Symbol))
		price, observedAt, err := s.LatestPrice(c, sym)
		if err != nil || time.Since(observedAt) > 2*time.Hour {
			price, err = p.Price(c, sym)
		}
		if err != nil {
			writeError(c, err)
			return
		}
		fees, err := f.EstimateFees(c, sym, req.Quantity, price)
		if err != nil {
			writeError(c, err)
			return
		}
		r, err := s.Reward(c, req, key, price, fees)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(http.StatusCreated, gin.H{"data": r})
	}
}
func todayHandler(s *Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		out, err := s.Today(c, c.Param("userId"), time.Now().UTC().Format("2006-01-02"))
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(200, gin.H{"data": out, "date": time.Now().UTC().Format("2006-01-02")})
	}
}
func historicalHandler(s *Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		out, err := s.Historical(c, c.Param("userId"))
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(200, gin.H{"data": out, "currency": "INR"})
	}
}
func quoteMap(ctx context.Context, s *Store, p PriceProvider) (map[string]int64, error) {
	m := map[string]int64{}
	for symbol := range upstoxInstruments {
		price, at, err := s.LatestPrice(ctx, symbol)
		if err != nil || time.Since(at) > 2*time.Hour {
			price, err = p.Price(ctx, symbol)
			if err != nil {
				return nil, err
			}
			if e := s.SavePrice(ctx, symbol, price, time.Now().UTC()); e != nil {
				return nil, e
			}
		}
		m[symbol] = price
	}
	return m, nil
}
func statsHandler(s *Store, p PriceProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		day := time.Now().UTC().Format("2006-01-02")
		totals, err := s.TodayTotals(c, c.Param("userId"), day)
		if err != nil {
			writeError(c, err)
			return
		}
		quotes, err := quoteMap(c, s, p)
		if err != nil {
			writeError(c, err)
			return
		}
		portfolio, err := s.Portfolio(c, c.Param("userId"), quotes)
		if err != nil {
			writeError(c, err)
			return
		}
		value := int64(0)
		for _, item := range portfolio {
			q, _ := parseQuantity(item.Quantity)
			value += quotes[item.Symbol] * q / 1e6
		}
		c.JSON(200, gin.H{"data": gin.H{"date": day, "shares_rewarded_today": totals, "current_portfolio_value_inr": paiseINR(value)}})
	}
}
func portfolioHandler(s *Store, p PriceProvider) gin.HandlerFunc {
	return func(c *gin.Context) {
		quotes, err := quoteMap(c, s, p)
		if err != nil {
			writeError(c, err)
			return
		}
		items, err := s.Portfolio(c, c.Param("userId"), quotes)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(200, gin.H{"data": items, "currency": "INR", "as_of": time.Now().UTC()})
	}
}
func priceHandler(s *Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		sym := strings.ToUpper(c.Param("symbol"))
		price, at, err := s.LatestPrice(c, sym)
		if err != nil {
			writeError(c, err)
			return
		}
		c.JSON(200, gin.H{"symbol": sym, "price_inr": paiseINR(price), "observed_at": at})
	}
}
