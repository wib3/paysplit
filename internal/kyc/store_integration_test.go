package kyc

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wib3/paysplit/internal/dojah"
)

func TestDojahEventStoreDeduplicatesAndProtectsFinalStatus(t *testing.T) {
	store, pool := newKycTestStore(t)
	ctx := t.Context()
	const env = EnvironmentSandbox
	const ref = "dojah-ref-1234567890"

	if err := store.RegisterAttempt(ctx, env, ref, "user-123"); err != nil {
		t.Fatal(err)
	}
	ongoing := dojah.Event{ReferenceID: ref, VerificationStatus: dojah.StatusOngoing}
	first, err := store.RecordDojahEvent(ctx, env, ongoing, strings.Repeat("a", 64))
	if err != nil || !first.Matched || first.Status != dojah.KYCInProgress {
		t.Fatalf("ongoing event = %+v, %v", first, err)
	}
	duplicate, err := store.RecordDojahEvent(ctx, env, ongoing, strings.Repeat("a", 64))
	if err != nil || !duplicate.Duplicate {
		t.Fatalf("duplicate event = %+v, %v", duplicate, err)
	}

	pending := dojah.Event{ReferenceID: ref, VerificationStatus: dojah.StatusPending}
	if result, err := store.RecordDojahEvent(ctx, env, pending, strings.Repeat("b", 64)); err != nil || result.Status != dojah.KYCPendingReview {
		t.Fatalf("pending event = %+v, %v", result, err)
	}
	if result, err := store.RecordDojahEvent(ctx, env, ongoing, strings.Repeat("c", 64)); err != nil || result.Status != dojah.KYCPendingReview {
		t.Fatalf("stale ongoing event = %+v, %v", result, err)
	}

	failed := dojah.Event{ReferenceID: ref, VerificationStatus: dojah.StatusFailed}
	if result, err := store.RecordDojahEvent(ctx, env, failed, strings.Repeat("d", 64)); err != nil || result.Status != dojah.KYCActionRequired {
		t.Fatalf("failed event = %+v, %v", result, err)
	}
	completed := dojah.Event{ReferenceID: ref, VerificationStatus: dojah.StatusCompleted, OverallPassed: boolRef(true), IdentityPassed: boolRef(true), LivenessPassed: boolRef(true)}
	if result, err := store.RecordDojahEvent(ctx, env, completed, strings.Repeat("e", 64)); err != nil || result.Status != dojah.KYCActionRequired {
		t.Fatalf("later event overwrote terminal status: %+v, %v", result, err)
	}

	var status, providerStatus string
	var count int
	if err := pool.QueryRow(ctx, `SELECT status, provider_status FROM kyc_verification_attempts WHERE provider_reference = $1`, ref).Scan(&status, &providerStatus); err != nil {
		t.Fatal(err)
	}
	if status != dojah.KYCActionRequired || providerStatus != dojah.StatusFailed {
		t.Fatalf("stored terminal state = %q/%q", status, providerStatus)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kyc_webhook_events WHERE provider_reference = $1`, ref).Scan(&count); err != nil || count != 5 {
		t.Fatalf("stored event count = %d, %v, want 5", count, err)
	}
}

func TestUnknownReferenceIsStoredButCannotApproveUntilTrustedAttemptIsRegistered(t *testing.T) {
	store, pool := newKycTestStore(t)
	ctx := t.Context()
	const env = EnvironmentSandbox
	const ref = "unknown-ref-1234567890"
	event := dojah.Event{ReferenceID: ref, VerificationStatus: dojah.StatusCompleted, OverallPassed: boolRef(true), IdentityPassed: boolRef(true), LivenessPassed: boolRef(true)}

	result, err := store.RecordDojahEvent(ctx, env, event, strings.Repeat("f", 64))
	if err != nil || result.Matched || result.Duplicate {
		t.Fatalf("unmatched event = %+v, %v", result, err)
	}
	var attempts, pending int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kyc_verification_attempts WHERE provider_reference = $1`, ref).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM kyc_webhook_events WHERE provider_reference = $1 AND applied_at IS NULL`, ref).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 || pending != 1 {
		t.Fatalf("unmatched attempt/event counts = %d/%d", attempts, pending)
	}

	if err := store.RegisterAttempt(ctx, env, ref, "trusted-user-1"); err != nil {
		t.Fatal(err)
	}
	var status string
	var appliedAt pgtype.Timestamptz
	if err := pool.QueryRow(ctx, `
		SELECT a.status, e.applied_at
		FROM kyc_verification_attempts a
		JOIN kyc_webhook_events e USING (provider, environment, provider_reference)
		WHERE a.provider_reference = $1`, ref).Scan(&status, &appliedAt); err != nil {
		t.Fatal(err)
	}
	if status != dojah.KYCApproved || !appliedAt.Valid {
		t.Fatalf("registered attempt state/applied timestamp = %q/%v", status, appliedAt.Valid)
	}
}

func TestRegisterAttemptRejectsDuplicateReference(t *testing.T) {
	store, _ := newKycTestStore(t)
	ctx := t.Context()
	if err := store.RegisterAttempt(ctx, EnvironmentSandbox, "duplicate-ref-123456", "user-a"); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterAttempt(ctx, EnvironmentSandbox, "duplicate-ref-123456", "user-b"); !errors.Is(err, ErrAttemptExists) {
		t.Fatalf("duplicate registration error = %v", err)
	}
}

func boolRef(value bool) *bool { return &value }

func newKycTestStore(t *testing.T) (*PostgresStore, *pgxpool.Pool) {
	t.Helper()
	dsn := os.Getenv("PAYSPLIT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set PAYSPLIT_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	ctx := t.Context()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := "paysplit_kyc_test_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := admin.Exec(cleanupCtx, "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	})

	config := admin.Config()
	config.ConnConfig.RuntimeParams["search_path"] = schema
	sqlDB := stdlib.OpenDB(*config.ConnConfig)
	defer sqlDB.Close()
	migrations, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS("../../migrations"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := migrations.Up(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return NewPostgresStore(pool), pool
}
