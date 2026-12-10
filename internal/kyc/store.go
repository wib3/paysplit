// Package kyc stores the minimum verification state and Dojah webhook summary
// needed by PaySplit. It never stores raw provider payloads or identity data.
package kyc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wib3/paysplit/internal/dojah"
)

var ErrAttemptExists = errors.New("verification attempt already exists")
var ErrInvalidAttempt = errors.New("invalid verification attempt")

const (
	EnvironmentSandbox = "sandbox"
	EnvironmentLive    = "live"
)

type RecordResult struct {
	Duplicate bool
	Matched   bool
	Status    string
}

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// RegisterAttempt records a trusted server-side association between a provider
// reference and a PaySplit user before the hosted flow is launched. References
// received before registration remain in the minimal inbox and are reconciled
// here without retaining their raw payloads.
func (s *PostgresStore) RegisterAttempt(ctx context.Context, environment, reference, userID string) error {
	if s == nil || s.pool == nil || !validEnvironment(environment) ||
		strings.TrimSpace(reference) == "" || len(reference) > 256 ||
		strings.TrimSpace(userID) == "" || len(userID) > 256 {
		return ErrInvalidAttempt
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin KYC attempt registration")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO kyc_verification_attempts
			(provider, environment, provider_reference, user_id, status, provider_status)
		VALUES ('dojah', $1, $2, $3, $4, $5)
		ON CONFLICT (provider, environment, provider_reference) DO NOTHING`,
		environment, strings.TrimSpace(reference), strings.TrimSpace(userID), dojah.KYCInProgress, dojah.StatusOngoing)
	if err != nil {
		return fmt.Errorf("insert KYC attempt")
	}
	if tag.RowsAffected() == 0 {
		return ErrAttemptExists
	}

	rows, err := tx.Query(ctx, `
		SELECT event_fingerprint, provider_status, overall_passed, identity_passed, liveness_passed
		FROM kyc_webhook_events
		WHERE provider = 'dojah' AND environment = $1 AND provider_reference = $2 AND applied_at IS NULL
		ORDER BY received_at, event_fingerprint
		FOR UPDATE`, environment, strings.TrimSpace(reference))
	if err != nil {
		return fmt.Errorf("load pending KYC events")
	}
	pending := make([]storedEvent, 0)
	for rows.Next() {
		var item storedEvent
		var overall, identity, liveness pgtype.Bool
		if err := rows.Scan(&item.fingerprint, &item.event.VerificationStatus, &overall, &identity, &liveness); err != nil {
			rows.Close()
			return fmt.Errorf("read pending KYC event")
		}
		item.event.ReferenceID = strings.TrimSpace(reference)
		item.event.OverallPassed = boolPointer(overall)
		item.event.IdentityPassed = boolPointer(identity)
		item.event.LivenessPassed = boolPointer(liveness)
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read pending KYC events")
	}
	rows.Close()

	for _, item := range pending {
		if _, err := advanceAttempt(ctx, tx, environment, item.event); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE kyc_webhook_events SET applied_at = now() WHERE environment = $1 AND event_fingerprint = $2`, environment, item.fingerprint); err != nil {
			return fmt.Errorf("mark KYC event processed")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit KYC attempt registration")
	}
	return nil
}

// RecordDojahEvent persists only the event fingerprint, reference and status
// summary. Unmatched references are durably held for reconciliation but never
// create or approve a user account.
func (s *PostgresStore) RecordDojahEvent(ctx context.Context, environment string, event dojah.Event, fingerprint string) (RecordResult, error) {
	if s == nil || s.pool == nil || !validEnvironment(environment) ||
		strings.TrimSpace(event.ReferenceID) == "" || strings.TrimSpace(event.VerificationStatus) == "" ||
		len(fingerprint) != 64 {
		return RecordResult{}, ErrInvalidAttempt
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RecordResult{}, fmt.Errorf("begin KYC webhook transaction")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO kyc_webhook_events
			(provider, environment, event_fingerprint, provider_reference, provider_status,
			 overall_passed, identity_passed, liveness_passed)
		VALUES ('dojah', $1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (environment, event_fingerprint) DO NOTHING`,
		environment, fingerprint, event.ReferenceID, event.VerificationStatus,
		event.OverallPassed, event.IdentityPassed, event.LivenessPassed)
	if err != nil {
		return RecordResult{}, fmt.Errorf("store KYC webhook summary")
	}
	if tag.RowsAffected() == 0 {
		if err := tx.Commit(ctx); err != nil {
			return RecordResult{}, fmt.Errorf("commit duplicate KYC webhook")
		}
		return RecordResult{Duplicate: true}, nil
	}

	result, err := advanceAttempt(ctx, tx, environment, event)
	if err != nil {
		return RecordResult{}, err
	}
	if result.Matched {
		if _, err := tx.Exec(ctx, `
			UPDATE kyc_webhook_events SET applied_at = now()
			WHERE environment = $1 AND event_fingerprint = $2`, environment, fingerprint); err != nil {
			return RecordResult{}, fmt.Errorf("mark KYC webhook processed")
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return RecordResult{}, fmt.Errorf("commit KYC webhook")
	}
	return result, nil
}

type storedEvent struct {
	fingerprint string
	event       dojah.Event
}

func advanceAttempt(ctx context.Context, tx pgx.Tx, environment string, event dojah.Event) (RecordResult, error) {
	var currentProviderStatus, currentInternalStatus string
	var currentOverall, currentIdentity, currentLiveness pgtype.Bool
	err := tx.QueryRow(ctx, `
		SELECT provider_status, status, overall_passed, identity_passed, liveness_passed
		FROM kyc_verification_attempts
		WHERE provider = 'dojah' AND environment = $1 AND provider_reference = $2
		FOR UPDATE`, environment, event.ReferenceID).
		Scan(&currentProviderStatus, &currentInternalStatus, &currentOverall, &currentIdentity, &currentLiveness)
	if errors.Is(err, pgx.ErrNoRows) {
		return RecordResult{Matched: false}, nil
	}
	if err != nil {
		return RecordResult{}, fmt.Errorf("load KYC attempt")
	}

	result := RecordResult{Matched: true, Status: currentInternalStatus}
	if dojah.IsTerminal(currentProviderStatus) || dojah.StatusRank(event.VerificationStatus) < dojah.StatusRank(currentProviderStatus) {
		return result, nil
	}

	merged := event
	if merged.OverallPassed == nil {
		merged.OverallPassed = boolPointer(currentOverall)
	}
	if merged.IdentityPassed == nil {
		merged.IdentityPassed = boolPointer(currentIdentity)
	}
	if merged.LivenessPassed == nil {
		merged.LivenessPassed = boolPointer(currentLiveness)
	}
	internalStatus := merged.InternalStatus()
	_, err = tx.Exec(ctx, `
		UPDATE kyc_verification_attempts
		SET status = $3,
		    provider_status = $4,
		    overall_passed = COALESCE($5, overall_passed),
		    identity_passed = COALESCE($6, identity_passed),
		    liveness_passed = COALESCE($7, liveness_passed),
		    finalized_at = CASE WHEN $8 THEN now() ELSE finalized_at END,
		    updated_at = now()
		WHERE provider = 'dojah' AND environment = $1 AND provider_reference = $2`,
		environment, event.ReferenceID, internalStatus, event.VerificationStatus,
		event.OverallPassed, event.IdentityPassed, event.LivenessPassed, dojah.IsTerminal(event.VerificationStatus))
	if err != nil {
		return RecordResult{}, fmt.Errorf("update KYC attempt")
	}
	result.Status = internalStatus
	return result, nil
}

func boolPointer(value pgtype.Bool) *bool {
	if !value.Valid {
		return nil
	}
	copy := value.Bool
	return &copy
}

func validEnvironment(environment string) bool {
	return environment == EnvironmentSandbox || environment == EnvironmentLive
}
