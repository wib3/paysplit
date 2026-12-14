package kyc

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// StatusNotStarted is the default when a user has no verification attempt.
const StatusNotStarted = "not_started"

// Status returns the authoritative KYC status for a user and environment.
// An approved attempt wins over later attempts so eligibility is not lost.
func (s *PostgresStore) Status(ctx context.Context, environment, userID string) (string, error) {
	if s == nil || s.pool == nil || !validEnvironment(environment) ||
		userID == "" || len(userID) > 256 {
		return "", ErrInvalidAttempt
	}
	var status string
	err := s.pool.QueryRow(ctx, `
		SELECT status
		FROM kyc_verification_attempts
		WHERE provider = 'dojah' AND environment = $1 AND user_id = $2
		ORDER BY (status = 'approved') DESC, created_at DESC
		LIMIT 1`, environment, userID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return StatusNotStarted, nil
	}
	if err != nil {
		return "", fmt.Errorf("read KYC status: %w", err)
	}
	return status, nil
}

func (s *PostgresStore) IsApproved(ctx context.Context, environment, userID string) (bool, error) {
	status, err := s.Status(ctx, environment, userID)
	if err != nil {
		return false, err
	}
	return status == "approved", nil
}
