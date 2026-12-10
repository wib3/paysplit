-- +goose Up
CREATE TABLE kyc_verification_attempts (
    provider text NOT NULL CHECK (provider = 'dojah'),
    environment text NOT NULL CHECK (environment IN ('sandbox', 'live')),
    provider_reference text NOT NULL CHECK (provider_reference <> ''),
    user_id text NOT NULL CHECK (user_id <> ''),
    status text NOT NULL CHECK (status IN ('in_progress', 'pending_review', 'approved', 'action_required', 'rejected', 'reverification_required')),
    provider_status text NOT NULL CHECK (provider_status <> ''),
    overall_passed boolean,
    identity_passed boolean,
    liveness_passed boolean,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    finalized_at timestamptz,
    PRIMARY KEY (provider, environment, provider_reference)
);

-- A compact durable inbox: deliberately no raw JSON, names, identity numbers,
-- document links, or biometric information. Dojah does not document a stable
-- event ID, so the exact-body digest is used for duplicate delivery handling.
CREATE TABLE kyc_webhook_events (
    provider text NOT NULL CHECK (provider = 'dojah'),
    environment text NOT NULL CHECK (environment IN ('sandbox', 'live')),
    event_fingerprint char(64) NOT NULL CHECK (event_fingerprint ~ '^[0-9a-f]{64}$'),
    provider_reference text NOT NULL CHECK (provider_reference <> ''),
    provider_status text NOT NULL CHECK (provider_status <> ''),
    overall_passed boolean,
    identity_passed boolean,
    liveness_passed boolean,
    received_at timestamptz NOT NULL DEFAULT now(),
    applied_at timestamptz,
    PRIMARY KEY (environment, event_fingerprint)
);

CREATE INDEX kyc_webhook_unmatched_reference
    ON kyc_webhook_events (provider, environment, provider_reference, received_at)
    WHERE applied_at IS NULL;

-- +goose Down
DROP TABLE kyc_webhook_events;
DROP TABLE kyc_verification_attempts;
