package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUpstoxPrice(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/market-quote/quotes" || r.URL.Query().Get("instrument_key") != "NSE_EQ|INE002A01018" {
			t.Errorf("unexpected quote request: %s", r.URL.String())
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("missing bearer auth")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"NSE_EQ|INE002A01018":{"last_price":123.45}}}`))
	}))
	defer server.Close()
	client := NewUpstoxClient("secret", server.URL)
	got, err := client.Price(context.Background(), "reliance")
	if err != nil || got != 12345 {
		t.Fatalf("Price()=(%d,%v), want 12345,nil", got, err)
	}
}

func TestUpstoxEstimateFees(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/charges/brokerage" || r.URL.Query().Get("instrument_token") != "NSE_EQ|INE002A01018" || r.URL.Query().Get("quantity") != "2" || r.URL.Query().Get("product") != "D" || r.URL.Query().Get("transaction_type") != "BUY" {
			t.Errorf("unexpected fee request: %s", r.URL.String())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"charges":{"brokerage":1.25,"taxes":{"gst":0.23,"stt":2.1,"stamp_duty":0.31},"other_charges":{"transaction":0.11,"clearing":0,"ipft":0.01,"sebi_turnover":0.01}}}}`))
	}))
	defer server.Close()
	client := NewUpstoxClient("secret", server.URL)
	got, err := client.EstimateFees(context.Background(), "RELIANCE", "1.250000", 12345)
	if err != nil {
		t.Fatal(err)
	}
	if got.Brokerage != 125 || got.GST != 23 || got.STT != 210 || got.StampDuty != 31 || got.Other != 13 || got.Total() != 402 {
		t.Fatalf("unexpected fee breakdown: %+v total=%d", got, got.Total())
	}
}

func TestUpstoxRequiresToken(t *testing.T) {
	client := NewUpstoxClient("", "http://127.0.0.1")
	if _, err := client.Price(context.Background(), "RELIANCE"); err != ErrProviderNotConfigured {
		t.Fatalf("got %v", err)
	}
	if _, err := client.EstimateFees(context.Background(), "RELIANCE", "1", 10000); err != ErrProviderNotConfigured {
		t.Fatalf("got %v", err)
	}
}
