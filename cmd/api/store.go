package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

var (
	ErrInvalid               = errors.New("invalid request")
	ErrUnknownSymbol         = errors.New("unsupported stock symbol")
	ErrNotFound              = errors.New("not found")
	ErrStalePrice            = errors.New("no recent price is available")
	ErrProviderNotConfigured = errors.New("Upstox access token is not configured")
	ErrProviderUnavailable   = errors.New("Upstox provider is unavailable")
)

type FeeBreakdown struct{ Brokerage, STT, GST, StampDuty, Other int64 }

func (f FeeBreakdown) Total() int64 { return f.Brokerage + f.STT + f.GST + f.StampDuty + f.Other }

type Store struct{ DB *sql.DB }
type RewardRequest struct {
	UserID     string    `json:"user_id" binding:"required"`
	Symbol     string    `json:"symbol" binding:"required"`
	Quantity   string    `json:"quantity" binding:"required"`
	RewardedAt time.Time `json:"rewarded_at" binding:"required"`
}
type Reward struct {
	ID               int64     `json:"id"`
	UserID           string    `json:"user_id"`
	Symbol           string    `json:"symbol"`
	Quantity         string    `json:"quantity"`
	RewardedAt       time.Time `json:"rewarded_at"`
	PurchasePriceINR string    `json:"purchase_price_inr"`
	FeesINR          string    `json:"company_fees_inr"`
	IdempotencyKey   string    `json:"idempotency_key"`
}
type DailyHolding struct {
	Date     string `json:"date"`
	Symbol   string `json:"symbol"`
	Quantity string `json:"quantity"`
	PriceINR string `json:"price_inr"`
	ValueINR string `json:"value_inr"`
}
type SymbolTotal struct {
	Symbol   string `json:"symbol"`
	Quantity string `json:"quantity"`
}
type PortfolioItem struct {
	Symbol   string `json:"symbol"`
	Quantity string `json:"quantity"`
	PriceINR string `json:"price_inr"`
	ValueINR string `json:"value_inr"`
}

func (s *Store) Reward(ctx context.Context, req RewardRequest, key string, price int64, charges FeeBreakdown) (Reward, error) {
	if strings.TrimSpace(req.UserID) == "" || key == "" || len(key) > 128 {
		return Reward{}, ErrInvalid
	}
	sym := strings.ToUpper(strings.TrimSpace(req.Symbol))
	if _, ok := upstoxInstruments[sym]; !ok {
		return Reward{}, ErrUnknownSymbol
	}
	if req.RewardedAt.IsZero() || req.RewardedAt.After(time.Now().Add(5*time.Minute)) {
		return Reward{}, ErrInvalid
	}
	qty, err := parseQuantity(req.Quantity)
	if err != nil || qty <= 0 {
		return Reward{}, ErrInvalid
	}
	base := price * qty / 1e6 // quantity micros, price paise, result paise
	fees := charges.Total()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return Reward{}, err
	}
	defer tx.Rollback()
	var r Reward
	err = tx.QueryRowContext(ctx, `INSERT INTO rewards(user_id,symbol,quantity,rewarded_at,idempotency_key,purchase_price_paise,brokerage_paise,stt_paise,gst_paise,stamp_duty_paise,other_charges_paise) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT(idempotency_key) DO NOTHING RETURNING id`, req.UserID, sym, req.Quantity, req.RewardedAt.UTC(), key, price, charges.Brokerage, charges.STT, charges.GST, charges.StampDuty, charges.Other).Scan(&r.ID)
	if err == sql.ErrNoRows {
		if err = tx.QueryRowContext(ctx, `SELECT id,user_id,symbol,quantity::text,rewarded_at,purchase_price_paise,brokerage_paise+stt_paise+gst_paise+stamp_duty_paise+other_charges_paise FROM rewards WHERE idempotency_key=$1`, key).Scan(&r.ID, &r.UserID, &r.Symbol, &r.Quantity, &r.RewardedAt, &base, &fees); err != nil {
			return r, err
		}
		if r.UserID != req.UserID || r.Symbol != sym || r.Quantity != req.Quantity || !r.RewardedAt.Equal(req.RewardedAt.UTC()) {
			return r, fmt.Errorf("idempotency_conflict: key was used for a different reward")
		}
		r.PurchasePriceINR = paiseINR(base)
		r.FeesINR = paiseINR(fees)
		r.IdempotencyKey = key
		return r, tx.Commit()
	}
	if err != nil {
		return r, err
	}
	day := req.RewardedAt.UTC().Format("2006-01-02")
	_, err = tx.ExecContext(ctx, `INSERT INTO ledger_entries(journal_id,account,commodity,side,amount,occurred_at,description) VALUES
	($1,'user_stock_custody',$2,'debit',$3,$4,'Reward shares credited to user'),($1,'reward_distributed',$2,'credit',$3,$4,'Reward shares issued'),
	($1,'stock_purchase_expense','INR','debit',$5,$4,'Exchange stock purchase'),($1,'company_cash','INR','credit',$5,$4,'Exchange stock purchase'),
	($1,'company_fee_expense','INR','debit',$6,$4,'Brokerage, taxes, and regulatory fees'),($1,'company_cash','INR','credit',$6,$4,'Brokerage, taxes, and regulatory fees')`, r.ID, sym, req.Quantity, req.RewardedAt.UTC(), paiseINR(base), paiseINR(fees))
	if err != nil {
		return r, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO daily_holdings(user_id,symbol,as_of_date,quantity) VALUES($1,$2,$3,$4) ON CONFLICT(user_id,symbol,as_of_date) DO UPDATE SET quantity=daily_holdings.quantity+EXCLUDED.quantity`, req.UserID, sym, day, req.Quantity)
	if err != nil {
		return r, err
	}
	if err = tx.Commit(); err != nil {
		return r, err
	}
	r.UserID = req.UserID
	r.Symbol = sym
	r.Quantity = req.Quantity
	r.RewardedAt = req.RewardedAt.UTC()
	r.PurchasePriceINR = paiseINR(base)
	r.FeesINR = paiseINR(fees)
	r.IdempotencyKey = key
	return r, nil
}
func (s *Store) SavePrice(ctx context.Context, sym string, price int64, at time.Time) error {
	_, e := s.DB.ExecContext(ctx, `INSERT INTO price_snapshots(symbol,price_paise,observed_at) VALUES($1,$2,$3)`, sym, price, at)
	return e
}
func (s *Store) LatestPrice(ctx context.Context, sym string) (int64, time.Time, error) {
	var p int64
	var t time.Time
	e := s.DB.QueryRowContext(ctx, `SELECT price_paise,observed_at FROM price_snapshots WHERE symbol=$1 ORDER BY observed_at DESC LIMIT 1`, sym).Scan(&p, &t)
	if e == sql.ErrNoRows {
		return 0, t, ErrStalePrice
	}
	return p, t, e
}
func (s *Store) Snapshot(ctx context.Context, at time.Time) error {
	tx, e := s.DB.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, e = tx.ExecContext(ctx, `INSERT INTO daily_holding_snapshots(user_id,symbol,as_of_date,quantity,closing_price_paise)
	SELECT r.user_id,r.symbol,$1,sum(r.quantity),p.price_paise FROM rewards r JOIN LATERAL (SELECT price_paise FROM price_snapshots p WHERE p.symbol=r.symbol AND p.observed_at <= $2 ORDER BY observed_at DESC LIMIT 1) p ON true WHERE r.rewarded_at < (($1::date+interval '1 day')::timestamp AT TIME ZONE 'UTC') GROUP BY r.user_id,r.symbol,p.price_paise ON CONFLICT(user_id,symbol,as_of_date) DO UPDATE SET quantity=EXCLUDED.quantity,closing_price_paise=EXCLUDED.closing_price_paise`, at.UTC().Format("2006-01-02"), at)
	if e != nil {
		return e
	}
	return tx.Commit()
}
func (s *Store) Today(ctx context.Context, user, day string) ([]Reward, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT id,user_id,symbol,quantity::text,rewarded_at,idempotency_key,(purchase_price_paise::numeric/100)::text,((brokerage_paise+stt_paise+gst_paise+stamp_duty_paise+other_charges_paise)::numeric/100)::text FROM rewards WHERE user_id=$1 AND rewarded_at >= ($2::date::timestamp AT TIME ZONE 'UTC') AND rewarded_at < (($2::date+interval '1 day')::timestamp AT TIME ZONE 'UTC') ORDER BY rewarded_at`, user, day)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []Reward{}
	for rows.Next() {
		var r Reward
		if e = rows.Scan(&r.ID, &r.UserID, &r.Symbol, &r.Quantity, &r.RewardedAt, &r.IdempotencyKey, &r.PurchasePriceINR, &r.FeesINR); e != nil {
			return nil, e
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s *Store) TodayTotals(ctx context.Context, user, day string) ([]SymbolTotal, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT symbol,sum(quantity)::text FROM rewards WHERE user_id=$1 AND rewarded_at >= ($2::date::timestamp AT TIME ZONE 'UTC') AND rewarded_at < (($2::date+interval '1 day')::timestamp AT TIME ZONE 'UTC') GROUP BY symbol ORDER BY symbol`, user, day)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []SymbolTotal{}
	for rows.Next() {
		var x SymbolTotal
		if e = rows.Scan(&x.Symbol, &x.Quantity); e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *Store) Portfolio(ctx context.Context, user string, quotes map[string]int64) ([]PortfolioItem, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT symbol,sum(quantity)::text FROM rewards WHERE user_id=$1 GROUP BY symbol ORDER BY symbol`, user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []PortfolioItem{}
	for rows.Next() {
		var x PortfolioItem
		if e = rows.Scan(&x.Symbol, &x.Quantity); e != nil {
			return nil, e
		}
		q, _ := parseQuantity(x.Quantity)
		x.PriceINR = paiseINR(quotes[x.Symbol])
		x.ValueINR = paiseINR(quotes[x.Symbol] * q / 1e6)
		out = append(out, x)
	}
	return out, rows.Err()
}
func (s *Store) Historical(ctx context.Context, user string) ([]DailyHolding, error) {
	rows, e := s.DB.QueryContext(ctx, `SELECT as_of_date::text,symbol,quantity::text,(closing_price_paise::numeric/100)::text,((closing_price_paise*quantity/1000000)::numeric/100)::text FROM daily_holding_snapshots WHERE user_id=$1 AND as_of_date < (now() AT TIME ZONE 'UTC')::date ORDER BY as_of_date,symbol`, user)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []DailyHolding{}
	for rows.Next() {
		var x DailyHolding
		if e = rows.Scan(&x.Date, &x.Symbol, &x.Quantity, &x.PriceINR, &x.ValueINR); e != nil {
			return nil, e
		}
		out = append(out, x)
	}
	return out, rows.Err()
}
func parseQuantity(s string) (int64, error) {
	var whole, frac int64
	parts := strings.Split(s, ".")
	if len(parts) > 2 || parts[0] == "" {
		return 0, ErrInvalid
	}
	for _, r := range parts[0] {
		if r < '0' || r > '9' {
			return 0, ErrInvalid
		}
	}
	n, e := strconv.ParseInt(parts[0], 10, 64)
	if e != nil || n > math.MaxInt64/1000000 {
		return 0, ErrInvalid
	}
	whole = n
	if len(parts) == 2 {
		f := parts[1]
		if f == "" || len(f) > 6 {
			return 0, ErrInvalid
		}
		for _, r := range f {
			if r < '0' || r > '9' {
				return 0, ErrInvalid
			}
		}
		f += strings.Repeat("0", 6-len(f))
		frac, e = strconv.ParseInt(f, 10, 64)
		if e != nil {
			return 0, ErrInvalid
		}
	}
	return whole*1e6 + frac, nil
}
func paiseINR(paise int64) string    { return fmt.Sprintf("%d.%02d", paise/100, paise%100) }
func paiseString(paise int64) string { return fmt.Sprintf("%d", paise) }
