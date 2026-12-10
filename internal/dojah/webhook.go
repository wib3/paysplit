// Package dojah parses and authenticates the small, non-sensitive summary we
// need from Dojah webhook payloads. Raw webhook bodies must not be persisted.
package dojah

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

var ErrInvalidPayload = errors.New("invalid Dojah webhook payload")

const (
	StatusOngoing   = "ongoing"
	StatusPending   = "pending"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusAbandoned = "abandoned"

	KYCInProgress     = "in_progress"
	KYCPendingReview  = "pending_review"
	KYCApproved       = "approved"
	KYCActionRequired = "action_required"
)

// Event contains only fields needed to resolve a verification. The decoder
// deliberately ignores other fields, which may contain identity data or URLs.
type Event struct {
	ReferenceID        string
	VerificationStatus string
	OverallPassed      *bool
	IdentityPassed     *bool
	LivenessPassed     *bool
}

type payload struct {
	ReferenceID        string                 `json:"reference_id"`
	VerificationStatus string                 `json:"verification_status"`
	Status             *bool                  `json:"status"`
	Data               map[string]stepSummary `json:"data"`
}

type stepSummary struct {
	Status *bool `json:"status"`
}

// ParseEvent extracts only the identifiers and pass/fail summaries required
// for a server-side decision. Unknown lifecycle values are retained so callers
// can safely route them to review rather than rejecting a signed event.
func ParseEvent(raw []byte) (Event, error) {
	var p payload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Event{}, ErrInvalidPayload
	}

	p.ReferenceID = strings.TrimSpace(p.ReferenceID)
	p.VerificationStatus = strings.ToLower(strings.TrimSpace(p.VerificationStatus))
	if p.ReferenceID == "" || p.VerificationStatus == "" || len(p.ReferenceID) > 256 {
		return Event{}, ErrInvalidPayload
	}

	var identity, liveness *bool
	if step, ok := p.Data["government_data"]; ok {
		identity = step.Status
	}
	if step, ok := p.Data["liveness"]; ok {
		liveness = step.Status
	} else if step, ok := p.Data["selfie"]; ok {
		liveness = step.Status
	}

	return Event{
		ReferenceID:        p.ReferenceID,
		VerificationStatus: p.VerificationStatus,
		OverallPassed:      p.Status,
		IdentityPassed:     identity,
		LivenessPassed:     liveness,
	}, nil
}

// InternalStatus maps provider lifecycle/results to a conservative PaySplit
// state. A user is approved only when Dojah says Completed, the overall result
// is true, and the required Government Data and liveness checks both passed.
func (e Event) InternalStatus() string {
	switch e.VerificationStatus {
	case StatusOngoing:
		return KYCInProgress
	case StatusPending:
		return KYCPendingReview
	case StatusFailed, StatusAbandoned:
		return KYCActionRequired
	case StatusCompleted:
		if isTrue(e.OverallPassed) && isTrue(e.IdentityPassed) && isTrue(e.LivenessPassed) {
			return KYCApproved
		}
		return KYCPendingReview
	default:
		return KYCPendingReview
	}
}

func isTrue(value *bool) bool { return value != nil && *value }

// StatusRank is used to ignore stale/nonterminal updates after a later status.
func StatusRank(status string) int {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case StatusOngoing:
		return 1
	case StatusPending:
		return 2
	case StatusCompleted, StatusFailed, StatusAbandoned:
		return 3
	default:
		return 0
	}
}

func IsTerminal(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case StatusCompleted, StatusFailed, StatusAbandoned:
		return true
	default:
		return false
	}
}

// VerifySignature validates Dojah's x-dojah-signature header using the exact
// raw request bytes and the per-subscription webhook secret.
func VerifySignature(raw []byte, signature, secret string) bool {
	if len(raw) == 0 || strings.TrimSpace(signature) == "" || strings.TrimSpace(secret) == "" {
		return false
	}
	provided, err := hex.DecodeString(strings.TrimSpace(signature))
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(raw)
	return hmac.Equal(mac.Sum(nil), provided)
}

// Fingerprint returns a one-way identifier for duplicate delivery handling.
// It does not retain the raw payload.
func Fingerprint(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}
