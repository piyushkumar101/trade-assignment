package main

import (
	"context"
	"testing"
)

func TestDemoModeNeedsNoCredentials(t *testing.T) {
	t.Setenv("BROKER_MODE", "demo")
	t.Setenv("UPSTOX_ACCESS_TOKEN", "")
	priceProvider, feeProvider, err := selectProvider()
	if err != nil {
		t.Fatal(err)
	}
	price, err := priceProvider.Price(context.Background(), "RELIANCE")
	if err != nil {
		t.Fatal(err)
	}
	base := demoBasePrices["RELIANCE"]
	if price < base-base/100 || price > base+base/100 {
		t.Fatalf("demo price %d outside expected range around %d", price, base)
	}
	fees, err := feeProvider.EstimateFees(context.Background(), "RELIANCE", "1.250000", price)
	if err != nil || fees.Total() <= 0 {
		t.Fatalf("demo fees=%+v err=%v", fees, err)
	}
}

func TestUpstoxModeRequiresToken(t *testing.T) {
	t.Setenv("BROKER_MODE", "upstox")
	t.Setenv("UPSTOX_ACCESS_TOKEN", "")
	if _, _, err := selectProvider(); err != ErrProviderNotConfigured {
		t.Fatalf("got %v", err)
	}
}
