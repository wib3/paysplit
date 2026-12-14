-- +goose Up
-- One immutable payout instruction per beneficiary allocation. The provider
-- reference is persisted before submission so a retry or reconciliation never
-- pays twice.

CREATE TABLE payout_attempts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    allocation_id bigint NOT NULL UNIQUE REFERENCES split_allocations (id),
    environment text NOT NULL CHECK (environment IN ('sandbox', 'live')),
    provider text NOT NULL CHECK (provider <> ''),
    provider_reference text NOT NULL CHECK (provider_reference <> ''),
    recipient_name text NOT NULL CHECK (recipient_name <> ''),
    recipient_bank_code text NOT NULL CHECK (recipient_bank_code <> ''),
    recipient_account_number text NOT NULL CHECK (recipient_account_number ~ '^[0-9]{10}$'),
    recipient_account_name text NOT NULL CHECK (recipient_account_name <> ''),
    amount_kobo bigint NOT NULL CHECK (amount_kobo > 0),
    currency text NOT NULL CHECK (currency = 'NGN'),
    status text NOT NULL CHECK (status IN
        ('created', 'pending', 'settled', 'failed', 'reversed', 'unknown')),
    provider_status text NOT NULL DEFAULT '',
    provider_transaction_id text NOT NULL DEFAULT '',
    attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    last_error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (provider, environment, provider_reference)
);

CREATE INDEX payout_attempts_status ON payout_attempts (environment, status, updated_at);

-- +goose Down
DROP TABLE payout_attempts;
