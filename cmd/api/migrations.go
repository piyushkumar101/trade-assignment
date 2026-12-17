package main

import (
	"context"
	"database/sql"
)

const schema = `
CREATE TABLE IF NOT EXISTS rewards (
 id BIGSERIAL PRIMARY KEY, user_id TEXT NOT NULL, symbol TEXT NOT NULL,
 quantity NUMERIC(18,6) NOT NULL CHECK(quantity > 0), rewarded_at TIMESTAMPTZ NOT NULL,
 idempotency_key TEXT NOT NULL UNIQUE, purchase_price_paise BIGINT NOT NULL CHECK(purchase_price_paise > 0),
 brokerage_paise BIGINT NOT NULL, stt_paise BIGINT NOT NULL, gst_paise BIGINT NOT NULL, stamp_duty_paise BIGINT NOT NULL, other_charges_paise BIGINT NOT NULL DEFAULT 0,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS rewards_user_time_idx ON rewards(user_id,rewarded_at);
ALTER TABLE rewards ADD COLUMN IF NOT EXISTS other_charges_paise BIGINT NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS ledger_entries (
 id BIGSERIAL PRIMARY KEY, journal_id BIGINT NOT NULL REFERENCES rewards(id), account TEXT NOT NULL,
 commodity TEXT NOT NULL, side TEXT NOT NULL CHECK(side IN ('debit','credit')), amount NUMERIC(24,6) NOT NULL CHECK(amount >= 0),
 occurred_at TIMESTAMPTZ NOT NULL, description TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ledger_journal_idx ON ledger_entries(journal_id);
CREATE TABLE IF NOT EXISTS price_snapshots (
 id BIGSERIAL PRIMARY KEY, symbol TEXT NOT NULL, price_paise BIGINT NOT NULL CHECK(price_paise > 0), observed_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS price_latest_idx ON price_snapshots(symbol,observed_at DESC);
CREATE TABLE IF NOT EXISTS daily_holdings (
 user_id TEXT NOT NULL, symbol TEXT NOT NULL, as_of_date DATE NOT NULL, quantity NUMERIC(24,6) NOT NULL CHECK(quantity >= 0),
 PRIMARY KEY(user_id,symbol,as_of_date)
);
CREATE TABLE IF NOT EXISTS daily_holding_snapshots (
 user_id TEXT NOT NULL, symbol TEXT NOT NULL, as_of_date DATE NOT NULL, quantity NUMERIC(24,6) NOT NULL CHECK(quantity >= 0),
 closing_price_paise BIGINT NOT NULL CHECK(closing_price_paise > 0),
 PRIMARY KEY(user_id,symbol,as_of_date)
);
CREATE TABLE IF NOT EXISTS schema_migrations (version INTEGER PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT now());
`

func Migrate(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, schema); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `INSERT INTO schema_migrations(version) VALUES(1) ON CONFLICT DO NOTHING`)
	return err
}
