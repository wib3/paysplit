-- +goose Up
CREATE TABLE ledger_accounts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    environment text NOT NULL CHECK (environment IN ('sandbox', 'live')),
    kind text NOT NULL CHECK (kind IN ('provider_funds', 'salary_available', 'wallet_available', 'payout_reserved')),
    owner_id text NOT NULL CHECK (owner_id <> ''),
    reference text NOT NULL DEFAULT '',
    CHECK ((reference <> '') = (kind IN ('wallet_available', 'payout_reserved'))),
    UNIQUE (environment, kind, owner_id, reference)
);

CREATE TABLE salary_receipts (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    provider text NOT NULL CHECK (provider <> ''),
    environment text NOT NULL CHECK (environment IN ('sandbox', 'live')),
    provider_reference text NOT NULL CHECK (provider_reference <> ''),
    user_id text NOT NULL CHECK (user_id <> ''),
    currency text NOT NULL CHECK (currency = 'NGN'),
    amount_kobo bigint NOT NULL CHECK (amount_kobo > 0),
    confirmed_at timestamptz NOT NULL,
    UNIQUE (provider, environment, provider_reference),
    UNIQUE (id, environment, user_id)
);

CREATE TABLE split_executions (
    receipt_id bigint PRIMARY KEY,
    environment text NOT NULL,
    user_id text NOT NULL,
    cycle_key text NOT NULL CHECK (cycle_key ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    trigger_kind text NOT NULL CHECK (trigger_kind IN ('automatic', 'manual')),
    remainder_kobo bigint NOT NULL CHECK (remainder_kobo >= 0),
    FOREIGN KEY (receipt_id, environment, user_id) REFERENCES salary_receipts (id, environment, user_id),
    UNIQUE (environment, user_id, cycle_key)
);

CREATE TABLE split_allocations (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    receipt_id bigint NOT NULL REFERENCES split_executions (receipt_id),
    position integer NOT NULL CHECK (position > 0),
    rule_id text NOT NULL CHECK (rule_id <> ''),
    destination_kind text NOT NULL CHECK (destination_kind IN ('wallet', 'beneficiary')),
    destination_id text NOT NULL CHECK (destination_id <> ''),
    priority integer NOT NULL CHECK (priority BETWEEN 1 AND 10),
    rule_created_at timestamptz NOT NULL,
    fixed_kobo bigint NOT NULL CHECK (fixed_kobo >= 0),
    basis_points bigint NOT NULL CHECK (basis_points BETWEEN 0 AND 10000),
    requested_kobo bigint NOT NULL CHECK (requested_kobo >= 0),
    available_kobo bigint NOT NULL CHECK (available_kobo >= 0),
    allocated_kobo bigint NOT NULL CHECK (allocated_kobo IN (0, requested_kobo) AND allocated_kobo <= available_kobo),
    status text NOT NULL,
    skip_reason text,
    CHECK ((fixed_kobo > 0) <> (basis_points > 0)),
    CHECK (
        (status = 'skipped' AND allocated_kobo = 0 AND skip_reason IS NOT NULL
            AND skip_reason IN ('rounded_to_zero', 'insufficient_funds'))
        OR (status = 'wallet_posted' AND destination_kind = 'wallet' AND allocated_kobo > 0 AND skip_reason IS NULL)
        OR (status IN ('payout_reserved', 'payout_settled', 'payout_released') AND destination_kind = 'beneficiary'
            AND allocated_kobo > 0 AND skip_reason IS NULL)
    ),
    UNIQUE (receipt_id, position),
    UNIQUE (receipt_id, rule_id),
    UNIQUE (receipt_id, destination_kind, destination_id),
    UNIQUE (id, receipt_id)
);

-- Each operation in this milestone has two equal legs. Storing them together makes the journal balanced by construction.
CREATE TABLE ledger_journals (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    receipt_id bigint NOT NULL REFERENCES salary_receipts (id),
    allocation_id bigint,
    phase text NOT NULL CHECK (phase IN ('salary_received', 'wallet_allocation', 'payout_reserved', 'payout_settled', 'payout_released')),
    currency text NOT NULL CHECK (currency = 'NGN'),
    debit_account_id bigint NOT NULL REFERENCES ledger_accounts (id),
    credit_account_id bigint NOT NULL REFERENCES ledger_accounts (id),
    amount_kobo bigint NOT NULL CHECK (amount_kobo > 0),
    posted_at timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (allocation_id, receipt_id) REFERENCES split_allocations (id, receipt_id),
    CHECK (debit_account_id <> credit_account_id),
    CHECK ((allocation_id IS NULL) = (phase = 'salary_received'))
);

CREATE UNIQUE INDEX ledger_one_salary_credit ON ledger_journals (receipt_id) WHERE phase = 'salary_received';
CREATE UNIQUE INDEX ledger_one_allocation_phase ON ledger_journals (allocation_id, phase) WHERE allocation_id IS NOT NULL;
CREATE UNIQUE INDEX ledger_one_payout_resolution ON ledger_journals (allocation_id) WHERE phase IN ('payout_settled', 'payout_released');
CREATE INDEX ledger_debit_account ON ledger_journals (debit_account_id);
CREATE INDEX ledger_credit_account ON ledger_journals (credit_account_id);

-- +goose StatementBegin
CREATE FUNCTION reject_ledger_journal_rewrite() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'ledger journals are append-only' USING ERRCODE = '55000';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER ledger_journals_append_only
BEFORE UPDATE OR DELETE OR TRUNCATE ON ledger_journals
FOR EACH STATEMENT EXECUTE FUNCTION reject_ledger_journal_rewrite();

CREATE VIEW ledger_entries AS
SELECT id AS journal_id, debit_account_id AS account_id, currency, 'debit'::text AS side, amount_kobo
FROM ledger_journals
UNION ALL
SELECT id AS journal_id, credit_account_id AS account_id, currency, 'credit'::text AS side, amount_kobo
FROM ledger_journals;

-- +goose Down
DROP VIEW ledger_entries;
DROP TABLE ledger_journals;
DROP FUNCTION reject_ledger_journal_rewrite();
DROP TABLE split_allocations;
DROP TABLE split_executions;
DROP TABLE salary_receipts;
DROP TABLE ledger_accounts;
