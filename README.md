# Stocky Trade Rewards API

A Go 1.21 service for recording fractional stock rewards, maintaining a double entry internal ledger, and valuing holdings in INR. Gin provides the REST API, Logrus emits structured JSON logs, and PostgreSQL stores events, ledger lines, quotes, and daily valuations.

## Run locally

```powershell
Copy-Item .env.example .env
docker compose up --build
```

The API listens on `http://localhost:8080`. PostgreSQL database name is `assignment`. Migrations run at startup. `GET /healthz` is a liveness check. `.env.example` selects `BROKER_MODE=demo`, which needs no credentials and returns hypothetical quotes and fee estimates. To use Upstox, set `BROKER_MODE=upstox` and configure an operator generated `UPSTOX_ACCESS_TOKEN`; the token is not committed or logged. Set `UPSTOX_API_BASE_URL` only when using an approved Upstox environment. Production startup rejects demo mode. For API-only checks, run `go test ./...`. For a live PostgreSQL integration run, use `go test -tags=e2e -count=1 ./cmd/api`; it downloads and starts a disposable PostgreSQL 16 server under `work/postgres-e2e`, runs the schema and endpoint checks, then stops it. This lets the test run without Docker.

## API

All timestamps are ISO 8601 and interpreted/stored in UTC. Quantities are decimal strings with at most six fractional digits. Monetary values are decimal INR strings. Reward events require an `Idempotency-Key` header.

### `POST /reward`

Request:

```json
{
  "user_id": "user-123",
  "symbol": "RELIANCE",
  "quantity": "1.250000",
  "rewarded_at": "2026-12-16T10:00:00Z"
}
```

Returns `201` with the reward, current quote, and estimated fee total. Repeating the exact request with the same key returns the original event without another ledger posting. Reusing the key with different request data returns `409`. In demo mode, prices vary around sample values and fee amounts use configurable example basis-point rates. In Upstox mode, quotes use Market Quote V3 and fee estimates use the brokerage details endpoint. The Upstox charge API accepts whole-share orders, so fractional rewards estimate fees using the next whole share; actual pooled execution charges must be reconciled from executed order batches before production ledgering.

### Read endpoints

| Method and path | Response |
| --- | --- |
| `GET /today-stocks/{userId}` | Today's UTC reward events, including fractional quantities. |
| `GET /historical-inr/{userId}` | Per-stock end-of-day quantity and INR value for completed UTC days. |
| `GET /stats/{userId}` | Today's shares grouped by symbol and total current portfolio INR value. |
| `GET /portfolio/{userId}` | Current quantity, latest price, and INR value per symbol. |
| `GET /prices/{symbol}` | Most recently stored quote and observation time. |
| `GET /healthz` | Process liveness. |

Errors use `{ "error": { "code": "...", "message": "..." } }`. Unsupported stock symbols and malformed input return `400`; an idempotency conflict returns `409`; a missing or stale quote returns `503`.

Import `postman/Stocky.postman_collection.json` into Postman for ready-to-run requests.

## Data model

`rewards` is the immutable reward event and unique idempotency key. `ledger_entries` stores debit and credit postings by journal and commodity: stock quantities balance in symbol units, and purchase and fee estimates balance separately in INR. Every reward is committed with its corresponding ledger entries in one database transaction. The service records full user share quantities; brokerage, STT, GST, stamp duty, transaction, clearing, IPFT, and SEBI turnover fee estimates are separate company expenses paid from company cash. Upstox's charge calculator is an estimate; an executed broker batch's contract note/final charges must be reconciled before calling the ledger values actual.

`price_snapshots` stores every quote. `daily_holding_snapshots` stores each user's cumulative per-stock quantity and closing quote for a UTC date. `daily_holdings` is an event-day aggregate useful for operational queries. Important indexes cover user reward history, recent prices, and ledger journals. PostgreSQL `NUMERIC(18,6)` quantities and exact decimal INR ledger amounts avoid binary floating point in storage. The quote valuation calculation uses integer paise.

## Edge cases and operations

- **Retries:** A required unique idempotency key and one database transaction prevent duplicate rewards and postings. The same key with changed payload is rejected.
- **Stock splits / mergers:** Store corporate actions as separate, auditable adjustment journals and update symbol mappings/effective dates. This demo does not implement an exchange corporate actions feed.
- **Delistings:** Preserve reward history and last known valuation; block new rewards for an inactive symbol through a production instrument master. The demo has a fixed supported-symbol list.
- **Rounding:** Quantities have six decimal places; prices and fee results are stored in integer paise. Demo fees use exact fractional notional with sample rates. Upstox fee estimates round fractional quantities up to the next whole share because NSE equity orders are integral. Reconcile pooled order execution and final charges before treating estimates as actual expenses.
- **Quote downtime:** A periodic worker refreshes supported prices hourly. Demo mode uses hypothetical randomized prices. Upstox mode uses its API and returns an error when the provider is unavailable; it does not silently fall back to demo values. Historical values use persisted daily snapshots.
- **Corrections / refunds:** Keep original reward and ledger rows immutable; append compensating reward-adjustment journals and an explicit correction event. Do not silently overwrite user entitlements.
- **Scale:** Run stateless API replicas behind a load balancer; use PostgreSQL connection pooling, partition large append-only event/ledger/price tables by time, retain indexes on user/time and symbol/time, and move quote refresh to a single scheduled worker/queue with provider rate limits. Idempotency uniqueness remains enforced by PostgreSQL across replicas.

## Broker integration status

The app supports a no-credential demo mode and an explicit Upstox mode. The Upstox client wires real quote and charge estimate calls; automated tests use API-shaped fixtures, not a user account. Configure `UPSTOX_ACCESS_TOKEN` locally to call Upstox. No token or live order is included or submitted.

Upstox currently documents its order sandbox as supporting place, modify, and cancel orders, while other APIs such as quotes and charges require the appropriate account token. Upstox's API usage policy says new Business API onboarding is paused. A personal API integration therefore does not authorize Stocky to route orders for end users. Confirm business API eligibility and broker terms before production. Real trade placement, whole-share pooling for fractional awards, fill reconciliation, and final fee reconciliation are not enabled by this service. Do not describe the ledger's fee values as actual exchange charges until that execution and reconciliation workflow is connected.

Authentication, authorization, secrets management, audit retention, and regulatory/business approvals are required before handling real users or funds.
