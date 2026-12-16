-- Stocky Assignment PostgreSQL Schema
-- Database: assignment

CREATE EXTENSION IF NOT EXISTS "pgcrypto";

-- 1. Stocks catalog & lifecycle state (ACTIVE, DELISTED, MERGED)
CREATE TABLE IF NOT EXISTS stocks (
    symbol VARCHAR(20) PRIMARY KEY,
    name VARCHAR(120) NOT NULL,
    exchange VARCHAR(10) NOT NULL DEFAULT 'NSE',
    status VARCHAR(20) NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE', 'DELISTED', 'MERGED')),
    merged_into_symbol VARCHAR(20) REFERENCES stocks(symbol),
    last_price_inr NUMERIC(18, 4) NOT NULL CHECK (last_price_inr > 0),
    last_price_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 2. Historical & hourly stock prices
CREATE TABLE IF NOT EXISTS stock_prices (
    id BIGSERIAL PRIMARY KEY,
    stock_symbol VARCHAR(20) NOT NULL REFERENCES stocks(symbol),
    price_inr NUMERIC(18, 4) NOT NULL CHECK (price_inr > 0),
    source VARCHAR(64) NOT NULL DEFAULT 'MOCK_NSE_FEED',
    is_stale_fallback BOOLEAN NOT NULL DEFAULT FALSE,
    recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_stock_prices_symbol_recorded_at
    ON stock_prices (stock_symbol, recorded_at DESC);

-- 3. Reward events (who, what stock, how many, when, idempotency)
CREATE TABLE IF NOT EXISTS reward_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id VARCHAR(64) NOT NULL,
    stock_symbol VARCHAR(20) NOT NULL REFERENCES stocks(symbol),
    quantity NUMERIC(18, 6) NOT NULL CHECK (quantity > 0),
    adjusted_quantity NUMERIC(18, 6) NOT NULL DEFAULT 0 CHECK (adjusted_quantity >= 0 AND adjusted_quantity <= quantity),
    reward_reason VARCHAR(64) NOT NULL DEFAULT 'MILESTONE',
    execution_price_inr NUMERIC(18, 4) NOT NULL CHECK (execution_price_inr > 0),
    gross_inr_value NUMERIC(18, 4) NOT NULL CHECK (gross_inr_value > 0),
    total_fees_inr NUMERIC(18, 4) NOT NULL CHECK (total_fees_inr >= 0),
    total_company_outflow_inr NUMERIC(18, 4) NOT NULL CHECK (total_company_outflow_inr > 0),
    idempotency_key VARCHAR(128) UNIQUE,
    payload_hash VARCHAR(64),
    status VARCHAR(32) NOT NULL DEFAULT 'COMPLETED' CHECK (status IN ('COMPLETED', 'PARTIALLY_ADJUSTED', 'REVERSED')),
    rewarded_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_reward_events_user_rewarded_at
    ON reward_events (user_id, rewarded_at DESC);

CREATE INDEX IF NOT EXISTS idx_reward_events_user_symbol
    ON reward_events (user_id, stock_symbol);

-- 4. User stock holdings (materialized net share balance, updated atomically with ledger)
CREATE TABLE IF NOT EXISTS user_holdings (
    user_id VARCHAR(64) NOT NULL,
    stock_symbol VARCHAR(20) NOT NULL REFERENCES stocks(symbol),
    quantity NUMERIC(18, 6) NOT NULL DEFAULT 0 CHECK (quantity >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, stock_symbol)
);

-- 5. Double-entry ledger accounts
CREATE TABLE IF NOT EXISTS ledger_accounts (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_code VARCHAR(128) UNIQUE NOT NULL,
    name VARCHAR(150) NOT NULL,
    account_type VARCHAR(20) NOT NULL CHECK (account_type IN ('ASSET', 'LIABILITY', 'EXPENSE', 'EQUITY', 'REVENUE')),
    asset_code VARCHAR(20) NOT NULL,
    owner_type VARCHAR(20) NOT NULL CHECK (owner_type IN ('COMPANY', 'EXCHANGE', 'USER')),
    owner_id VARCHAR(64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 6. Double-entry ledger transaction headers
CREATE TABLE IF NOT EXISTS ledger_transactions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    reference_type VARCHAR(32) NOT NULL CHECK (reference_type IN ('REWARD', 'REWARD_ADJUSTMENT', 'STOCK_SPLIT', 'STOCK_MERGER')),
    reference_id UUID NOT NULL,
    description TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_ledger_transactions_ref
    ON ledger_transactions (reference_type, reference_id);

-- 7. Double-entry ledger journal lines
-- Every ledger_transaction must balance to 0 per asset_code (SUM(DEBIT) == SUM(CREDIT)).
CREATE TABLE IF NOT EXISTS ledger_entries (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    transaction_id UUID NOT NULL REFERENCES ledger_transactions(id) ON DELETE CASCADE,
    account_id UUID NOT NULL REFERENCES ledger_accounts(id),
    asset_code VARCHAR(20) NOT NULL,
    entry_type VARCHAR(10) NOT NULL CHECK (entry_type IN ('DEBIT', 'CREDIT')),
    stock_quantity NUMERIC(18, 6),
    inr_amount NUMERIC(18, 4),
    fee_category VARCHAR(32),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_ledger_entry_amount CHECK (
        (asset_code = 'INR' AND inr_amount IS NOT NULL AND inr_amount > 0 AND stock_quantity IS NULL)
        OR
        (asset_code <> 'INR' AND stock_quantity IS NOT NULL AND stock_quantity > 0 AND inr_amount IS NULL)
    )
);

CREATE INDEX IF NOT EXISTS idx_ledger_entries_tx_id ON ledger_entries (transaction_id);
CREATE INDEX IF NOT EXISTS idx_ledger_entries_account_id ON ledger_entries (account_id);

-- 8. Reward adjustments / refunds / clawbacks
CREATE TABLE IF NOT EXISTS reward_adjustments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    reward_event_id UUID NOT NULL REFERENCES reward_events(id),
    user_id VARCHAR(64) NOT NULL,
    stock_symbol VARCHAR(20) NOT NULL REFERENCES stocks(symbol),
    quantity_reversed NUMERIC(18, 6) NOT NULL CHECK (quantity_reversed > 0),
    reason TEXT NOT NULL,
    idempotency_key VARCHAR(128) UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_reward_adjustments_reward_id
    ON reward_adjustments (reward_event_id);

-- 9. Corporate actions (splits, mergers, delistings)
CREATE TABLE IF NOT EXISTS corporate_actions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    action_type VARCHAR(20) NOT NULL CHECK (action_type IN ('SPLIT', 'MERGER', 'DELISTING')),
    source_symbol VARCHAR(20) NOT NULL REFERENCES stocks(symbol),
    target_symbol VARCHAR(20) REFERENCES stocks(symbol),
    ratio NUMERIC(18, 6) CHECK (ratio IS NULL OR ratio > 0),
    notes TEXT,
    executed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- Seed core company ledger accounts for INR cash and internal expenses
INSERT INTO ledger_accounts (account_code, name, account_type, asset_code, owner_type, owner_id)
VALUES
    ('COMPANY:CASH:INR', 'Stocky Operating Cash (INR)', 'ASSET', 'INR', 'COMPANY', NULL),
    ('COMPANY:EXPENSE:REWARD_COST:INR', 'Stocky Reward Share Cost (INR)', 'EXPENSE', 'INR', 'COMPANY', NULL),
    ('COMPANY:EXPENSE:BROKERAGE:INR', 'Brokerage Fees Paid (INR)', 'EXPENSE', 'INR', 'COMPANY', NULL),
    ('COMPANY:EXPENSE:STT:INR', 'Securities Transaction Tax Paid (INR)', 'EXPENSE', 'INR', 'COMPANY', NULL),
    ('COMPANY:EXPENSE:GST:INR', 'GST on Brokerage & Exchange Fees (INR)', 'EXPENSE', 'INR', 'COMPANY', NULL),
    ('COMPANY:EXPENSE:REGULATORY:INR', 'SEBI, Stamp Duty & Exchange Fees (INR)', 'EXPENSE', 'INR', 'COMPANY', NULL),
    ('COMPANY:RECOVERY:REWARD_ADJUSTMENT:INR', 'Clawed-Back Reward Cost Recovery (INR)', 'REVENUE', 'INR', 'COMPANY', NULL)
ON CONFLICT (account_code) DO NOTHING;

-- Seed popular Indian NSE/BSE stocks with initial baseline prices
INSERT INTO stocks (symbol, name, exchange, status, last_price_inr, last_price_at)
VALUES
    ('RELIANCE', 'Reliance Industries Limited', 'NSE', 'ACTIVE', 2950.0000, NOW()),
    ('TCS', 'Tata Consultancy Services Limited', 'NSE', 'ACTIVE', 4120.5000, NOW()),
    ('INFY', 'Infosys Limited', 'NSE', 'ACTIVE', 1845.7500, NOW()),
    ('HDFCBANK', 'HDFC Bank Limited', 'NSE', 'ACTIVE', 1680.2500, NOW()),
    ('ICICIBANK', 'ICICI Bank Limited', 'NSE', 'ACTIVE', 1295.0000, NOW()),
    ('SBIN', 'State Bank of India', 'NSE', 'ACTIVE', 835.4000, NOW()),
    ('WIPRO', 'Wipro Limited', 'NSE', 'ACTIVE', 565.8000, NOW()),
    ('BHARTIARTL', 'Bharti Airtel Limited', 'NSE', 'ACTIVE', 1580.6000, NOW()),
    ('ITC', 'ITC Limited', 'NSE', 'ACTIVE', 492.3000, NOW()),
    ('LT', 'Larsen & Toubro Limited', 'NSE', 'ACTIVE', 3640.0000, NOW())
ON CONFLICT (symbol) DO NOTHING;

-- Seed initial stock price history rows if empty
INSERT INTO stock_prices (stock_symbol, price_inr, source, is_stale_fallback, recorded_at)
SELECT s.symbol, s.last_price_inr, 'SEED_INITIAL', FALSE, s.last_price_at
FROM stocks s
WHERE NOT EXISTS (
    SELECT 1 FROM stock_prices sp WHERE sp.stock_symbol = s.symbol
);
