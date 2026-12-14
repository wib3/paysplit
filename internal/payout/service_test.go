package payout_test

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wib3/paysplit/internal/destinations"
	"github.com/wib3/paysplit/internal/payout"
	"github.com/wib3/paysplit/internal/salary"
)

type fakeClient struct {
	submitResult payout.TransferResult
	submitErr    error
	lookupResult payout.TransferResult
	lookupErr    error
	submits      int
	lookups      int
	lastRequest  payout.TransferRequest
}

func (f *fakeClient) Submit(_ context.Context, request payout.TransferRequest) (payout.TransferResult, error) {
	f.submits++
	f.lastRequest = request
	return f.submitResult, f.submitErr
}

func (f *fakeClient) Lookup(context.Context, string) (payout.TransferResult, error) {
	f.lookups++
	return f.lookupResult, f.lookupErr
}

func TestSubmitSettlesReservation(t *testing.T) {
	salaryStore, pool, allocationID, userID := newPayoutTest(t)
	client := &fakeClient{submitResult: payout.TransferResult{
		Final: true, Success: true, ProviderTransactionID: "nip-1", Description: "Approved",
	}}
	service := payout.NewService(payout.NewStore(pool), salaryStore, client, "squad", "sandbox", "MERCH_")

	attempt, err := service.Submit(t.Context(), allocationID)
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Status != payout.StatusSettled || attempt.ProviderTransactionID != "nip-1" || client.submits != 1 {
		t.Fatalf("attempt = %+v submits=%d", attempt, client.submits)
	}
	if !strings.HasPrefix(attempt.Reference, "MERCH_ps") {
		t.Fatalf("reference = %q", attempt.Reference)
	}
	if client.lastRequest.AmountKobo != 250_000 || client.lastRequest.AccountNumber != "0123456789" {
		t.Fatalf("provider request = %+v", client.lastRequest)
	}
	assertAllocationStatus(t, pool, allocationID, string(salary.PayoutSettled))
	assertBalance(t, salaryStore, "test-rail", salary.ProviderFunds, 750_000)
	assertBalance(t, salaryStore, userID, salary.SalaryAvailable, 650_000)

	// A repeat call must not submit a second transfer.
	replay, err := service.Submit(t.Context(), allocationID)
	if err != nil {
		t.Fatal(err)
	}
	if replay.Status != payout.StatusSettled || client.submits != 1 {
		t.Fatalf("replay = %+v submits=%d", replay, client.submits)
	}
}

func TestDefinitiveFailureReleasesReservation(t *testing.T) {
	salaryStore, pool, allocationID, userID := newPayoutTest(t)
	client := &fakeClient{submitResult: payout.TransferResult{Final: true, Description: "Rejected"}}
	service := payout.NewService(payout.NewStore(pool), salaryStore, client, "squad", "sandbox", "")

	attempt, err := service.Submit(t.Context(), allocationID)
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Status != payout.StatusFailed {
		t.Fatalf("attempt = %+v", attempt)
	}
	assertAllocationStatus(t, pool, allocationID, string(salary.PayoutReleased))
	assertBalance(t, salaryStore, userID, salary.SalaryAvailable, 900_000)
}

func TestPendingThenReconcile(t *testing.T) {
	salaryStore, pool, allocationID, _ := newPayoutTest(t)
	client := &fakeClient{
		submitResult: payout.TransferResult{Final: false, Description: "Timeout"},
		lookupResult: payout.TransferResult{Final: true, Success: true, ProviderTransactionID: "nip-2"},
	}
	service := payout.NewService(payout.NewStore(pool), salaryStore, client, "squad", "sandbox", "")

	attempt, err := service.Submit(t.Context(), allocationID)
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Status != payout.StatusPending || client.submits != 1 {
		t.Fatalf("attempt = %+v submits=%d", attempt, client.submits)
	}
	assertAllocationStatus(t, pool, allocationID, string(salary.PayoutReserved))

	reconciled, err := service.Reconcile(t.Context(), allocationID)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.Status != payout.StatusSettled || client.submits != 1 || client.lookups != 1 {
		t.Fatalf("reconciled = %+v submits=%d lookups=%d", reconciled, client.submits, client.lookups)
	}
	assertAllocationStatus(t, pool, allocationID, string(salary.PayoutSettled))
}

func TestProviderOutageKeepsReservation(t *testing.T) {
	salaryStore, pool, allocationID, _ := newPayoutTest(t)
	client := &fakeClient{submitErr: payout.ErrProvider}
	service := payout.NewService(payout.NewStore(pool), salaryStore, client, "squad", "sandbox", "")

	attempt, err := service.Submit(t.Context(), allocationID)
	if err != nil {
		t.Fatal(err)
	}
	if attempt.Status != payout.StatusUnknown || attempt.LastError == "" {
		t.Fatalf("attempt = %+v", attempt)
	}
	assertAllocationStatus(t, pool, allocationID, string(salary.PayoutReserved))
}

func TestWalletAllocationIsRejected(t *testing.T) {
	salaryStore, pool, _, _ := newPayoutTest(t)
	client := &fakeClient{}
	service := payout.NewService(payout.NewStore(pool), salaryStore, client, "squad", "sandbox", "")

	var walletAllocation int64
	if err := pool.QueryRow(t.Context(), `
		SELECT id FROM split_allocations WHERE destination_kind = 'wallet' LIMIT 1`).Scan(&walletAllocation); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Submit(t.Context(), walletAllocation); !errors.Is(err, payout.ErrNotEligible) {
		t.Fatalf("wallet payout error = %v", err)
	}
	if client.submits != 0 {
		t.Fatal("a wallet allocation reached the provider")
	}
}

func assertAllocationStatus(t *testing.T, pool *pgxpool.Pool, allocationID int64, want string) {
	t.Helper()
	var status string
	if err := pool.QueryRow(t.Context(), "SELECT status FROM split_allocations WHERE id = $1", allocationID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != want {
		t.Fatalf("allocation status = %q, want %q", status, want)
	}
}

func assertBalance(t *testing.T, store *salary.Store, ownerID string, kind salary.AccountKind, want int64) {
	t.Helper()
	got, err := store.Balance(t.Context(), salary.Account{Environment: salary.Sandbox, Kind: kind, OwnerID: ownerID})
	if err != nil || got != want {
		t.Fatalf("%s balance = %d, %v, want %d", kind, got, err, want)
	}
}

func newPayoutTest(t *testing.T) (*salary.Store, *pgxpool.Pool, int64, string) {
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
	schema := "paysplit_payout_test_" + strings.ToLower(rand.Text())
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

	destStore := destinations.NewStore(pool)
	beneficiary := &destinations.Beneficiary{
		UserID: "user-1", Name: "Mother", Category: "family", BankName: "Test Bank",
		BankCode: "000013", AccountNumber: "0123456789", AccountName: "Test User",
	}
	if err := destStore.CreateBeneficiary(ctx, beneficiary); err != nil {
		t.Fatal(err)
	}
	wallet := &destinations.Wallet{UserID: "user-1", Name: "Savings", Category: "savings"}
	if err := destStore.CreateWallet(ctx, wallet); err != nil {
		t.Fatal(err)
	}
	salaryStore, err := salary.NewStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	receipt := salary.Receipt{
		Provider: "test-rail", Environment: salary.Sandbox, Reference: "receipt-1",
		UserID: "user-1", Currency: "NGN", AmountKobo: 1_000_000,
		ConfirmedAt: time.Now().UTC().Truncate(time.Microsecond),
	}
	rules := []salary.Rule{
		{
			ID: "rule-wallet", DestinationKind: salary.Wallet, DestinationID: wallet.ID,
			Priority: 1, CreatedAt: wallet.CreatedAt, FixedKobo: 100_000,
		},
		{
			ID: "rule-beneficiary", DestinationKind: salary.Beneficiary, DestinationID: beneficiary.ID,
			Priority: 2, CreatedAt: beneficiary.CreatedAt, FixedKobo: 250_000,
		},
	}
	if _, err := salaryStore.ProcessConfirmedSalary(ctx, receipt, salary.Automatic, rules); err != nil {
		t.Fatal(err)
	}
	var allocationID int64
	if err := pool.QueryRow(ctx, `
		SELECT id FROM split_allocations
		WHERE destination_kind = 'beneficiary' AND destination_id = $1`, beneficiary.ID).Scan(&allocationID); err != nil {
		t.Fatal(err)
	}
	return salaryStore, pool, allocationID, "user-1"
}
