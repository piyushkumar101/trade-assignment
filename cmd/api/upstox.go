package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var upstoxInstruments = map[string]string{
	"RELIANCE":  "NSE_EQ|INE002A01018",
	"TCS":       "NSE_EQ|INE467B01029",
	"INFY":      "NSE_EQ|INE009A01021",
	"HDFCBANK":  "NSE_EQ|INE040A01034",
	"ICICIBANK": "NSE_EQ|INE090A01021",
	"ITC":       "NSE_EQ|INE154A01025",
}

// UpstoxClient reads live NSE quotes and estimates delivery-order charges.
// Access tokens are supplied by the operator and are never persisted.
type UpstoxClient struct {
	AccessToken string
	BaseURL     string
	HTTPClient  *http.Client
}

func NewUpstoxClient(token, baseURL string) *UpstoxClient {
	if baseURL == "" {
		baseURL = "https://api.upstox.com"
	}
	return &UpstoxClient{AccessToken: token, BaseURL: strings.TrimRight(baseURL, "/"), HTTPClient: &http.Client{Timeout: 8 * time.Second}}
}

func (u *UpstoxClient) Price(ctx context.Context, symbol string) (int64, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	key, ok := upstoxInstruments[symbol]
	if !ok {
		return 0, ErrUnknownSymbol
	}
	if u.AccessToken == "" {
		return 0, ErrProviderNotConfigured
	}
	endpoint := u.BaseURL + "/v3/market-quote/quotes?instrument_key=" + url.QueryEscape(key)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, err
	}
	resp, err := u.do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, apiStatusError(resp)
	}
	var payload struct {
		Status string `json:"status"`
		Data   map[string]struct {
			LastPrice json.Number `json:"last_price"`
		} `json:"data"`
	}
	dec := json.NewDecoder(resp.Body)
	dec.UseNumber()
	if err := dec.Decode(&payload); err != nil {
		return 0, err
	}
	quote, ok := payload.Data[key]
	if !ok || quote.LastPrice == "" {
		return 0, fmt.Errorf("%w: quote missing for %s", ErrProviderUnavailable, symbol)
	}
	price, err := strconv.ParseFloat(quote.LastPrice.String(), 64)
	if err != nil || price <= 0 || math.IsInf(price, 0) || math.IsNaN(price) {
		return 0, fmt.Errorf("%w: invalid price for %s", ErrProviderUnavailable, symbol)
	}
	return int64(math.Round(price * 100)), nil
}

func (u *UpstoxClient) EstimateFees(ctx context.Context, symbol, quantity string, pricePaise int64) (FeeBreakdown, error) {
	symbol = strings.ToUpper(strings.TrimSpace(symbol))
	key, ok := upstoxInstruments[symbol]
	if !ok {
		return FeeBreakdown{}, ErrUnknownSymbol
	}
	if u.AccessToken == "" {
		return FeeBreakdown{}, ErrProviderNotConfigured
	}
	qty, err := parseQuantity(quantity)
	if err != nil || qty <= 0 || pricePaise <= 0 {
		return FeeBreakdown{}, ErrInvalid
	}
	// NSE equity order quantity is integral. Fractional rewards are internal
	// allocations; until a pooled execution batch is reconciled, quote the next
	// whole share as a conservative estimate.
	wholeShares := (qty + 999999) / 1000000
	query := url.Values{}
	query.Set("instrument_token", key)
	query.Set("quantity", strconv.FormatInt(wholeShares, 10))
	query.Set("product", "D")
	query.Set("transaction_type", "BUY")
	query.Set("price", paiseINR(pricePaise))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.BaseURL+"/v2/charges/brokerage?"+query.Encode(), nil)
	if err != nil {
		return FeeBreakdown{}, err
	}
	resp, err := u.do(req)
	if err != nil {
		return FeeBreakdown{}, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return FeeBreakdown{}, apiStatusError(resp)
	}
	var payload struct {
		Status string `json:"status"`
		Data   struct {
			Charges struct {
				Brokerage float64 `json:"brokerage"`
				Taxes     struct {
					GST       float64 `json:"gst"`
					STT       float64 `json:"stt"`
					StampDuty float64 `json:"stamp_duty"`
				} `json:"taxes"`
				Other struct {
					Transaction  float64 `json:"transaction"`
					Clearing     float64 `json:"clearing"`
					IPFT         float64 `json:"ipft"`
					SEBITurnover float64 `json:"sebi_turnover"`
				} `json:"other_charges"`
			} `json:"charges"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return FeeBreakdown{}, err
	}
	if payload.Status != "success" {
		return FeeBreakdown{}, fmt.Errorf("%w: charges response status %q", ErrProviderUnavailable, payload.Status)
	}
	charges := payload.Data.Charges
	return FeeBreakdown{
		Brokerage: inrToPaise(charges.Brokerage),
		GST:       inrToPaise(charges.Taxes.GST),
		STT:       inrToPaise(charges.Taxes.STT),
		StampDuty: inrToPaise(charges.Taxes.StampDuty),
		Other:     inrToPaise(charges.Other.Transaction + charges.Other.Clearing + charges.Other.IPFT + charges.Other.SEBITurnover),
	}, nil
}

func (u *UpstoxClient) do(req *http.Request) (*http.Response, error) {
	if u.AccessToken == "" {
		return nil, ErrProviderNotConfigured
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+u.AccessToken)
	client := u.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	return client.Do(req)
}

func apiStatusError(resp *http.Response) error {
	return fmt.Errorf("%w: API returned HTTP %d", ErrProviderUnavailable, resp.StatusCode)
}

func inrToPaise(inr float64) int64 {
	return int64(math.Round(inr * 100))
}
