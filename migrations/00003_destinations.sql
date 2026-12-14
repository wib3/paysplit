-- +goose Up
-- User configuration: Wallets, Beneficiaries and one split rule per destination.
-- Money state stays in the ledger; these tables hold instructions only.

CREATE TABLE wallets (
    id text PRIMARY KEY CHECK (id ~ '^wal_[0-9a-f]{32}$'),
    user_id text NOT NULL CHECK (user_id <> ''),
    name text NOT NULL CHECK (name <> ''),
    category text NOT NULL CHECK (category IN
        ('savings', 'emergency', 'rent', 'bills', 'education', 'travel', 'investment', 'other')),
    target_kobo bigint CHECK (target_kobo IS NULL OR target_kobo > 0),
    description text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX wallets_owner ON wallets (user_id, created_at, id);

CREATE TABLE beneficiaries (
    id text PRIMARY KEY CHECK (id ~ '^ben_[0-9a-f]{32}$'),
    user_id text NOT NULL CHECK (user_id <> ''),
    name text NOT NULL CHECK (name <> ''),
    category text NOT NULL CHECK (category IN
        ('family', 'personal', 'rent', 'utilities', 'education', 'bills', 'other')),
    bank_name text NOT NULL CHECK (bank_name <> ''),
    bank_code text NOT NULL CHECK (bank_code <> ''),
    account_number text NOT NULL CHECK (account_number ~ '^[0-9]{10}$'),
    account_name text NOT NULL DEFAULT '',
    narration text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (user_id, bank_code, account_number)
);

CREATE INDEX beneficiaries_owner ON beneficiaries (user_id, created_at, id);

CREATE TABLE split_rules (
    id text PRIMARY KEY CHECK (id ~ '^rule_[0-9a-f]{32}$'),
    user_id text NOT NULL CHECK (user_id <> ''),
    destination_kind text NOT NULL CHECK (destination_kind IN ('wallet', 'beneficiary')),
    destination_id text NOT NULL CHECK (destination_id <> ''),
    priority integer NOT NULL CHECK (priority BETWEEN 1 AND 10),
    fixed_kobo bigint NOT NULL DEFAULT 0 CHECK (fixed_kobo >= 0),
    basis_points bigint NOT NULL DEFAULT 0 CHECK (basis_points BETWEEN 0 AND 10000),
    active boolean NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    -- One rule per destination.
    UNIQUE (user_id, destination_kind, destination_id),
    CHECK ((fixed_kobo > 0) <> (basis_points > 0))
);

CREATE INDEX split_rules_owner ON split_rules (user_id, priority, created_at, id);

-- Executions are listed in reverse chronological order.
ALTER TABLE split_executions ADD COLUMN created_at timestamptz NOT NULL DEFAULT now();

-- +goose Down
ALTER TABLE split_executions DROP COLUMN created_at;
DROP TABLE split_rules;
DROP TABLE beneficiaries;
DROP TABLE wallets;
