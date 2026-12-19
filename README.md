# Stocky — Indian Stock Rewards & Double-Entry Ledger Backend

Stocky is a Golang backend service built with **Gin**, **Logrus**, **PostgreSQL** (database: `assignment`), and **arbitrary-precision decimals** (`shopspring/decimal`). Users earn fractional or whole shares of Indian equities (e.g., `RELIANCE`, `TCS`, `INFY`) as rewards, receiving 100% of the granted shares while Stocky internally tracks NSE/BSE purchase costs, brokerage, STT, GST, and regulatory fees in a balanced double-entry ledger.

---

## Project Structure

```text
Stocky/
├── cmd/server/main.go                 # Application entrypoint, DI wiring, price worker, graceful shutdown
├── internal/
│   ├── config/config.go               # .env & environment configuration loader
│   ├── db/
│   │   ├── postgres.go                # PostgreSQL connection pool & embedded migration runner
│   │   └── migrations/001_init.sql    # Schema, constraints, indexes, and initial NSE stock/ledger seeds
│   ├── logger/logger.go               # Logrus structured JSON logger setup
│   ├── models/models.go               # Domain entities, DTOs, and sentinel errors
│   ├── repository/
│   │   ├── repository.go              # Double-entry ledger validator & transactional journal writer
│   │   ├── reward_repo.go             # Atomic reward creation, adjustments, and date-range queries
│   │   ├── price_repo.go              # Stock catalog, hourly price history, and holding queries
│   │   └── corporate_action_repo.go   # Atomic splits, mergers, and delistings
│   ├── service/
│   │   ├── fee_calculator.go          # Indian equity delivery brokerage, STT, GST & regulatory fee engine
│   │   ├── price_service.go           # Mock NSE price feed with retries & stale fallback
│   │   ├── reward_service.go          # Reward validation, idempotency hashing, and adjustment logic
│   │   ├── portfolio_service.go       # Today's rewards, historical INR, stats, and portfolio valuation
│   │   └── corporate_action_service.go# Corporate action validation & execution
│   ├── handler/
│   │   ├── router.go                  # Gin engine, logrus middleware, error mapping, route wiring
│   │   ├── reward_handler.go          # POST /reward, POST /rewards/:rewardId/adjust
│   │   ├── portfolio_handler.go       # GET /today-stocks, /historical-inr, /stats, /portfolio
│   │   └── admin_handler.go           # GET /health, /stocks, /internal/ledger/summary, POST /prices/refresh, /corporate-actions
│   └── worker/price_updater.go        # Hourly background ticker updating stock INR prices
├── postman/Stocky_API.postman_collection.json
├── docker-compose.yml
├── .env
├── .env.example
└── go.mod
```

---

## Quick Start

### 1. Start PostgreSQL (`assignment` database)
Using Docker Compose:
```bash
docker compose up -d
```
Or point `.env` to an existing PostgreSQL instance with database `assignment` created.

### 2. Review `.env`
The included `.env` file configures:
- `PORT=8080`
- `DB_NAME=assignment`
- `APP_TIMEZONE=Asia/Kolkata`
- `PRICE_UPDATE_INTERVAL_MINUTES=60`
- `PRICE_STALE_THRESHOLD_MINUTES=120`

### 3. Run the Server
```bash
go run ./cmd/server
```
On startup, embedded migrations (`001_init.sql`) automatically initialize all tables, core company ledger accounts, and 10 seeded NSE stocks (`RELIANCE`, `TCS`, `INFY`, `HDFCBANK`, `ICICIBANK`, `SBIN`, `WIPRO`, `BHARTIARTL`, `ITC`, `LT`).

---

## Database Schema & Relationships

```mermaid
erDiagram
    stocks ||--o{ stock_prices : "has price ticks"
    stocks ||--o{ reward_events : "rewarded in"
    stocks ||--o{ user_holdings : "held as"
    stocks ||--o{ corporate_actions : "affected by"
    reward_events ||--o{ reward_adjustments : "clawed back via"
    ledger_transactions ||--|{ ledger_entries : "contains balanced lines"
    ledger_accounts ||--o{ ledger_entries : "records debits/credits"
```

### Precision & Data Types
- **Stock quantities**: `NUMERIC(18, 6)` — supports fractional shares down to `0.000001` units.
- **INR monetary amounts**: `NUMERIC(18, 4)` — avoids floating-point drift in valuations, cash outflows, and fee breakdowns.

### Double-Entry Ledger Model
Every reward event posts an atomic, balanced `ledger_transactions` record where `SUM(DEBIT) == SUM(CREDIT)` for **each `asset_code`**:
1. **Stock Units (`asset_code = <SYMBOL>`, e.g., `RELIANCE`)**:
   - `DEBIT` `USER:HOLDING:<userId>:<symbol>` (`quantity`)
   - `CREDIT` `EXCHANGE:SETTLEMENT:<symbol>` (`quantity`)
2. **INR Cash & Internal Fees (`asset_code = INR`)**:
   - `DEBIT` `COMPANY:EXPENSE:REWARD_COST:INR` (`quantity * execution_price`)
   - `DEBIT` `COMPANY:EXPENSE:BROKERAGE:INR` (`0.03%`, capped at ₹20)
   - `DEBIT` `COMPANY:EXPENSE:STT:INR` (`0.10%` delivery STT)
   - `DEBIT` `COMPANY:EXPENSE:GST:INR` (`18%` on brokerage + exchange txn charges)
   - `DEBIT` `COMPANY:EXPENSE:REGULATORY:INR` (NSE txn `0.00325%` + SEBI `0.0001%` + stamp duty `0.015%`)
   - `CREDIT` `COMPANY:CASH:INR` (`gross_inr_value + total_fees_inr`)

Internal fees are never exposed in user-facing API responses (`POST /reward`, `GET /today-stocks/{userId}`, `GET /stats/{userId}`, `GET /portfolio/{userId}`), and can be audited internally via `GET /internal/ledger/summary`.

---

## API Specifications

Import [`postman/Stocky_API.postman_collection.json`](postman/Stocky_API.postman_collection.json) into Postman for ready-to-run requests.

### 1. `POST /reward`
Records a stock reward for a user at a given timestamp (defaults to `now()` if `rewarded_at` is omitted). Supports `Idempotency-Key` header or `idempotency_key` body field.

**Request:**
```json
{
  "user_id": "user_101",
  "stock_symbol": "RELIANCE",
  "quantity": "1.250000",
  "reward_reason": "ONBOARDING",
  "rewarded_at": "2026-12-16T10:15:00Z"
}
```

**Response (`201 Created`, or `200 OK` on idempotent replay):**
```json
{
  "reward_id": "a3f1c2e4-8b9a-4f1e-9d2a-1234567890ab",
  "user_id": "user_101",
  "stock_symbol": "RELIANCE",
  "quantity": "1.25",
  "reward_reason": "ONBOARDING",
  "execution_price_inr": "2950",
  "inr_value_at_grant": "3687.5",
  "status": "COMPLETED",
  "rewarded_at": "2026-12-16T10:15:00Z",
  "idempotent_replay": false
}
```

### 2. `GET /today-stocks/{userId}`
Returns all stock rewards granted to the user today (evaluated in `APP_TIMEZONE`, default `Asia/Kolkata`).

**Response (`200 OK`):**
```json
{
  "user_id": "user_101",
  "date": "2026-12-16",
  "timezone": "Asia/Kolkata",
  "total_rewards_count": 1,
  "rewards": [
    {
      "reward_id": "a3f1c2e4-8b9a-4f1e-9d2a-1234567890ab",
      "stock_symbol": "RELIANCE",
      "quantity": "1.25",
      "original_quantity": "1.25",
      "adjusted_quantity": "0",
      "reward_reason": "ONBOARDING",
      "execution_price_inr": "2950",
      "current_price_inr": "2985.4",
      "current_inr_value": "3731.75",
      "status": "COMPLETED",
      "rewarded_at": "2026-12-16T10:15:00Z"
    }
  ]
}
```

### 3. `GET /historical-inr/{userId}`
Returns the INR value of the user's stock rewards for all past days (up to yesterday), valued using each past day's closing/latest recorded price.

**Response (`200 OK`):**
```json
{
  "user_id": "user_101",
  "timezone": "Asia/Kolkata",
  "total_historical_reward_inr_value": "2060.25",
  "days": [
    {
      "date": "2026-12-15",
      "daily_reward_inr_value": "2060.25",
      "cumulative_portfolio_inr_value": "2060.25",
      "daily_rewards": [
        {
          "stock_symbol": "TCS",
          "net_quantity": "0.5",
          "valuation_price_inr": "4120.5",
          "inr_value": "2060.25"
        }
      ]
    }
  ]
}
```

### 4. `GET /stats/{userId}`
Returns total shares rewarded today (grouped by symbol) and current portfolio INR valuation.

**Response (`200 OK`):**
```json
{
  "user_id": "user_101",
  "date": "2026-12-16",
  "timezone": "Asia/Kolkata",
  "today_shares_by_symbol": [
    {
      "stock_symbol": "RELIANCE",
      "total_shares": "1.25"
    }
  ],
  "current_portfolio_inr_value": "5792",
  "has_stale_prices": false,
  "last_price_updated_at": "2026-12-16T14:00:00Z"
}
```

### 5. `GET /portfolio/{userId}` *(Bonus)*
Returns per-symbol holdings with live/stale price metadata and INR valuations.

### 6. Edge-Case & Operational Endpoints
- `POST /rewards/{rewardId}/adjust` — Partial or full refund/clawback of a reward event.
- `POST /corporate-actions` — Execute `SPLIT`, `MERGER`, or `DELISTING`.
- `POST /prices/refresh` — Manually trigger the hourly stock price feed refresh.
- `GET /stocks` — List all supported stocks and their lifecycle status (`ACTIVE`, `DELISTED`, `MERGED`).
- `GET /internal/ledger/summary` — Inspect internal company double-entry ledger account totals.
- `GET /health` — Service and PostgreSQL health check.

---

## Edge Cases & Scaling

### How Edge Cases Are Handled
1. **Duplicate reward events & replay attacks**:
   - `idempotency_key` has a `UNIQUE` index in `reward_events`.
   - The service computes a SHA-256 `payload_hash` of canonical request parameters. Replaying the exact same request returns the original reward (`200 OK`, `idempotent_replay: true`); reusing the same key with altered fields returns `409 Conflict`.
2. **Stock splits, mergers, and delistings**:
   - `SPLIT`: Scales all `user_holdings` by `ratio` and price by `1 / ratio` inside a single DB transaction, posting balanced corporate-action ledger entries.
   - `MERGER`: Marks `source_symbol` as `MERGED`, converts holdings to `target_symbol` at `ratio` (`NUMERIC(18,6)`), and closes/reissues ledger positions.
   - `DELISTING`: Marks the stock `DELISTED`, rejecting future `POST /reward` calls (`422 Unprocessable Entity`) while preserving existing portfolio valuation at the last known price (`is_stale: true`).
3. **Rounding errors in INR valuation**:
   - All arithmetic uses `github.com/shopspring/decimal` instead of IEEE-754 `float64`.
   - `postBalancedLedgerTransaction` asserts `SUM(DEBIT) == SUM(CREDIT)` per asset before committing any journal transaction.
4. **Price API downtime or stale data**:
   - `PriceService` retries transient failures 3 times with backoff. If all retries fail, it records a `STALE_FALLBACK` tick and preserves `stocks.last_price_inr` so portfolio endpoints continue serving valuations while surfacing `has_stale_prices: true` when prices exceed `PRICE_STALE_THRESHOLD_MINUTES`.
5. **Adjustments / refunds of previously given rewards**:
   - `POST /rewards/{rewardId}/adjust` locks both `reward_events` and `user_holdings` (`FOR UPDATE`), verifies remaining reward quantity and user balance, records `reward_adjustments`, and posts reversing ledger entries while keeping already-incurred brokerage/STT/GST as sunk operating expenses.

### Scaling Considerations
- **Read/Write Separation & Materialized Balances**: `user_holdings` provides `O(1)` lookup per `(user_id, stock_symbol)` for `/stats` and `/portfolio`, while `ledger_entries` acts as the immutable audit trail.
- **Time-Series Partitioning**: For millions of hourly ticks, `stock_prices` can be range-partitioned by month on `recorded_at` and backed by Redis for latest spot prices.
- **Distributed Price Worker**: In multi-replica deployments, wrap the hourly `PriceUpdater` tick in a PostgreSQL advisory lock (`pg_try_advisory_lock`) or leader election so only one pod fetches upstream market prices per hour.
- **Event-Driven Ingestion**: `POST /reward` can be fronted by Kafka/SQS consumers using the same `idempotency_key` guarantees for high-throughput referral/milestone bursts.
