package destinations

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

	"github.com/wib3/paysplit/internal/salary"
)

func TestWalletLifecycleAndDeletionGuard(t *testing.T) {
	store, pool := newDestinationsTestStore(t)
	ctx := t.Context()

	target := int64(5_000_000)
	wallet := &Wallet{UserID: "user-1", Name: "Savings", Category: "savings", TargetKobo: &target, Description: "rainy day"}
	if err := store.CreateWallet(ctx, wallet); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(wallet.ID, "wal_") || len(wallet.ID) != 36 {
		t.Fatalf("wallet ID = %q", wallet.ID)
	}
	wallets, err := store.ListWallets(ctx, "user-1")
	if err != nil || len(wallets) != 1 || wallets[0].TargetKobo == nil || *wallets[0].TargetKobo != target {
		t.Fatalf("wallets = %+v, %v", wallets, err)
	}

	name := "Emergency fund"
	category := "emergency"
	zero := int64(0)
	updated, err := store.UpdateWallet(ctx, "user-1", wallet.ID, WalletPatch{Name: &name, Category: &category, TargetKobo: &zero})
	if err != nil || updated.Name != name || updated.Category != category || updated.TargetKobo != nil {
		t.Fatalf("updated wallet = %+v, %v", updated, err)
	}

	rule := &Rule{UserID: "user-1", DestinationKind: "wallet", DestinationID: wallet.ID, Priority: 1, FixedKobo: 100_000, Active: true}
	if err := store.CreateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	duplicate := &Rule{UserID: "user-1", DestinationKind: "wallet", DestinationID: wallet.ID, Priority: 2, BasisPoints: 1_000, Active: true}
	if err := store.CreateRule(ctx, duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate rule error = %v", err)
	}

	if err := store.DeleteWallet(ctx, "user-1", wallet.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetWallet(ctx, "user-1", wallet.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted wallet read = %v", err)
	}
	var rules int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM split_rules WHERE user_id = 'user-1'").Scan(&rules); err != nil || rules != 0 {
		t.Fatalf("rules after wallet deletion = %d, %v", rules, err)
	}

	// A Wallet with money cannot be deleted.
	funded := &Wallet{UserID: "user-2", Name: "Funded", Category: "savings"}
	if err := store.CreateWallet(ctx, funded); err != nil {
		t.Fatal(err)
	}
	processSalary(t, pool, "user-2", "receipt-wallet", []salary.Rule{{
		ID: "rule-wallet", DestinationKind: salary.Wallet, DestinationID: funded.ID,
		Priority: 1, CreatedAt: funded.CreatedAt, FixedKobo: 250_000,
	}})
	if err := store.DeleteWallet(ctx, "user-2", funded.ID); !errors.Is(err, ErrDestination) {
		t.Fatalf("funded wallet deletion error = %v", err)
	}
}

func TestBeneficiaryLifecycleAndPendingReservationGuard(t *testing.T) {
	store, pool := newDestinationsTestStore(t)
	ctx := t.Context()

	beneficiary := &Beneficiary{
		UserID: "user-1", Name: "Mother", Category: "family", BankName: "Test Bank",
		BankCode: "000001", AccountNumber: "0123456789", AccountName: "Test User", Narration: "monthly",
	}
	if err := store.CreateBeneficiary(ctx, beneficiary); err != nil {
		t.Fatal(err)
	}
	duplicate := *beneficiary
	duplicate.ID = ""
	if err := store.CreateBeneficiary(ctx, &duplicate); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate beneficiary error = %v", err)
	}
	if _, err := store.GetBeneficiary(ctx, "someone-else", beneficiary.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-user beneficiary read = %v", err)
	}

	name := "Mum"
	updated, err := store.UpdateBeneficiary(ctx, "user-1", beneficiary.ID, BeneficiaryPatch{Name: &name})
	if err != nil || updated.Name != name || updated.AccountNumber != "0123456789" {
		t.Fatalf("updated beneficiary = %+v, %v", updated, err)
	}

	processSalary(t, pool, "user-1", "receipt-beneficiary", []salary.Rule{{
		ID: "rule-beneficiary", DestinationKind: salary.Beneficiary, DestinationID: beneficiary.ID,
		Priority: 1, CreatedAt: beneficiary.CreatedAt, FixedKobo: 250_000,
	}})
	if err := store.DeleteBeneficiary(ctx, "user-1", beneficiary.ID); !errors.Is(err, ErrDestination) {
		t.Fatalf("beneficiary with reservation deletion error = %v", err)
	}

	salaryStore, err := salary.NewStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	var allocationID int64
	if err := pool.QueryRow(ctx, "SELECT id FROM split_allocations WHERE destination_id = $1", beneficiary.ID).Scan(&allocationID); err != nil {
		t.Fatal(err)
	}
	if _, err := salaryStore.ResolvePayout(ctx, allocationID, salary.FailedFundsAvailable); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteBeneficiary(ctx, "user-1", beneficiary.ID); err != nil {
		t.Fatalf("beneficiary deletion after release = %v", err)
	}
}

func TestRuleLifecycleAndValidation(t *testing.T) {
	store, _ := newDestinationsTestStore(t)
	ctx := t.Context()

	wallet := &Wallet{UserID: "user-1", Name: "Bills", Category: "bills"}
	if err := store.CreateWallet(ctx, wallet); err != nil {
		t.Fatal(err)
	}
	invalid := &Rule{UserID: "user-1", DestinationKind: "wallet", DestinationID: wallet.ID, Priority: 1, FixedKobo: 100, BasisPoints: 100, Active: true}
	if err := store.CreateRule(ctx, invalid); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid rule error = %v", err)
	}
	missing := &Rule{UserID: "user-1", DestinationKind: "wallet", DestinationID: "wal_00000000000000000000000000000000", Priority: 1, FixedKobo: 100, Active: true}
	if err := store.CreateRule(ctx, missing); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing destination error = %v", err)
	}

	rule := &Rule{UserID: "user-1", DestinationKind: "wallet", DestinationID: wallet.ID, Priority: 5, BasisPoints: 2_500, Active: true}
	if err := store.CreateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	priority := 1
	active := false
	updated, err := store.UpdateRule(ctx, "user-1", rule.ID, RulePatch{Priority: &priority, Active: &active})
	if err != nil || updated.Priority != 1 || updated.Active || updated.BasisPoints != 2_500 {
		t.Fatalf("updated rule = %+v, %v", updated, err)
	}
	paused, err := store.ListRules(ctx, "user-1", true)
	if err != nil || len(paused) != 0 {
		t.Fatalf("active rules = %+v, %v", paused, err)
	}
	all, err := store.ListRules(ctx, "user-1", false)
	if err != nil || len(all) != 1 {
		t.Fatalf("all rules = %+v, %v", all, err)
	}
	if err := store.DeleteRule(ctx, "user-1", rule.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetRule(ctx, "user-1", rule.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted rule read = %v", err)
	}
}

func processSalary(t *testing.T, pool *pgxpool.Pool, userID, reference string, rules []salary.Rule) {
	t.Helper()
	store, err := salary.NewStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	confirmed := time.Now().UTC().Truncate(time.Microsecond)
	receipt := salary.Receipt{
		Provider: "test-rail", Environment: salary.Sandbox, Reference: reference, UserID: userID,
		Currency: "NGN", AmountKobo: 1_000_000, ConfirmedAt: confirmed,
	}
	if _, err := store.ProcessConfirmedSalary(t.Context(), receipt, salary.Automatic, rules); err != nil {
		t.Fatal(err)
	}
}

func newDestinationsTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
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
	schema := "paysplit_dest_test_" + strings.ToLower(rand.Text())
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
	return NewStore(pool), pool
}
