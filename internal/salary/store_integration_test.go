package salary

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

func TestConfirmedSalaryDuplicateAndRelease(t *testing.T) {
	store, pool := newTestStore(t)
	ctx := t.Context()
	receipt := testReceipt()
	rules := []Rule{
		{ID: "send", DestinationKind: Beneficiary, DestinationID: "recipient", Priority: 2, CreatedAt: receipt.ConfirmedAt, FixedKobo: 2_000_000},
		{ID: "save", DestinationKind: Wallet, DestinationID: "savings", Priority: 1, CreatedAt: receipt.ConfirmedAt, BasisPoints: 1_000},
	}
	type delivery struct {
		result ReceiptResult
		err    error
	}
	const copies = 8
	start := make(chan struct{})
	responses := make(chan delivery, copies)
	var wg sync.WaitGroup
	for n := range copies {
		wg.Go(func() {
			trigger := Automatic
			if n%2 == 0 {
				trigger = Manual
			}
			<-start
			result, err := store.ProcessConfirmedSalary(ctx, receipt, trigger, rules)
			responses <- delivery{result, err}
		})
	}
	close(start)
	wg.Wait()
	close(responses)

	var first ReceiptResult
	for response := range responses {
		if response.err != nil {
			t.Fatal(response.err)
		}
		if first.ReceiptID == 0 {
			first = response.result
		}
		if !reflect.DeepEqual(response.result, first) {
			t.Fatalf("replayed receipt = %+v, want %+v", response.result, first)
		}
	}
	run := first.Execution
	if run == nil || run.RemainderKobo != 7_000_000 || len(run.Allocations) != 2 {
		t.Fatalf("execution = %+v", run)
	}
	savings, payout := run.Allocations[0], run.Allocations[1]
	if savings.Status != WalletPosted || savings.AllocatedKobo != 1_000_000 ||
		payout.Status != PayoutReserved || payout.AllocatedKobo != 2_000_000 {
		t.Fatalf("unexpected allocations: %+v", run.Allocations)
	}
	assertBalance(t, store, Account{Sandbox, SalaryAvailable, receipt.UserID, ""}, 7_000_000)
	assertBalance(t, store, Account{Sandbox, WalletAvailable, receipt.UserID, "savings"}, 1_000_000)
	assertBalance(t, store, payoutAccount(Sandbox, receipt.UserID, payout.ID), 2_000_000)
	assertBalance(t, store, Account{Sandbox, ProviderFunds, receipt.Provider, ""}, 10_000_000)
	assertLedgerCounts(t, pool, 1, 1, 1, 3)

	if _, err := store.ResolvePayout(ctx, payout.ID, PayoutOutcome("timeout")); err == nil {
		t.Fatal("timeout was accepted as a final payout outcome")
	}
	assertBalance(t, store, payoutAccount(Sandbox, receipt.UserID, payout.ID), 2_000_000)

	for range 2 {
		status, err := store.ResolvePayout(ctx, payout.ID, FailedFundsAvailable)
		if err != nil || status != PayoutReleased {
			t.Fatalf("payout resolution = %q, %v", status, err)
		}
	}
	if _, err := store.ResolvePayout(ctx, payout.ID, Paid); !errors.Is(err, ErrPayoutFinalized) {
		t.Fatalf("conflicting final outcome = %v", err)
	}
	replay, err := store.ProcessConfirmedSalary(ctx, receipt, Automatic, nil)
	if err != nil || replay.Execution == nil || replay.Execution.Allocations[1].Status != PayoutReleased {
		t.Fatalf("execution replay after release = %+v, %v", replay, err)
	}
	assertBalance(t, store, Account{Sandbox, SalaryAvailable, receipt.UserID, ""}, 9_000_000)
	assertBalance(t, store, payoutAccount(Sandbox, receipt.UserID, payout.ID), 0)
	assertBalance(t, store, Account{Sandbox, ProviderFunds, receipt.Provider, ""}, 10_000_000)
	assertLedgerCounts(t, pool, 1, 1, 1, 4)

	_, err = pool.Exec(ctx, "UPDATE ledger_journals SET amount_kobo = amount_kobo + 1 WHERE phase = 'salary_received'")
	var dbErr *pgconn.PgError
	if !errors.As(err, &dbErr) || dbErr.Code != "55000" {
		t.Fatalf("journal update should be rejected, got %v", err)
	}
}

func TestCycleClaimAndSettlement(t *testing.T) {
	store, pool := newTestStore(t)
	ctx := t.Context()
	receipt := testReceipt()
	receipt.ConfirmedAt = time.Date(2026, time.November, 30, 23, 30, 0, 0, time.UTC)
	receipt.AmountKobo = 1_000_000

	waiting, err := store.ProcessConfirmedSalary(ctx, receipt, Automatic, nil)
	if err != nil || waiting.Execution != nil || waiting.DeferredReason != NoActiveRules || waiting.Cycle != "2026-12" {
		t.Fatalf("receipt with no rules = %+v, %v", waiting, err)
	}
	assertBalance(t, store, Account{Sandbox, SalaryAvailable, receipt.UserID, ""}, 1_000_000)

	rules := []Rule{{ID: "send", DestinationKind: Beneficiary, DestinationID: "recipient", Priority: 1, CreatedAt: receipt.ConfirmedAt, FixedKobo: 250_000}}
	manual, err := store.ProcessConfirmedSalary(ctx, receipt, Manual, rules)
	if err != nil || manual.ReceiptID != waiting.ReceiptID || manual.Execution == nil || manual.Execution.Trigger != Manual {
		t.Fatalf("manual execution = %+v, %v", manual, err)
	}

	later := receipt
	later.Reference = "second-receipt"
	later.ConfirmedAt = receipt.ConfirmedAt.Add(2 * time.Hour)
	deferred, err := store.ProcessConfirmedSalary(ctx, later, Automatic, rules)
	if err != nil || deferred.Execution != nil || deferred.DeferredReason != CycleAlreadyClaimed {
		t.Fatalf("later receipt = %+v, %v", deferred, err)
	}
	changed := receipt
	changed.AmountKobo++
	if _, err := store.ProcessConfirmedSalary(ctx, changed, Automatic, rules); !errors.Is(err, ErrReceiptConflict) {
		t.Fatalf("changed receipt = %v", err)
	}

	payoutID := manual.Execution.Allocations[0].ID
	for range 2 {
		status, err := store.ResolvePayout(ctx, payoutID, Paid)
		if err != nil || status != PayoutSettled {
			t.Fatalf("settlement = %q, %v", status, err)
		}
	}
	assertBalance(t, store, Account{Sandbox, SalaryAvailable, receipt.UserID, ""}, 1_750_000)
	assertBalance(t, store, Account{Sandbox, ProviderFunds, receipt.Provider, ""}, 1_750_000)
	assertBalance(t, store, payoutAccount(Sandbox, receipt.UserID, payoutID), 0)
	assertLedgerCounts(t, pool, 2, 1, 1, 4)
}

func TestInvalidRulesRollBackReceiptAndClaim(t *testing.T) {
	store, pool := newTestStore(t)
	receipt := testReceipt()
	rule := Rule{ID: "first", DestinationKind: Wallet, DestinationID: "savings", Priority: 1, CreatedAt: receipt.ConfirmedAt, BasisPoints: 6_000}
	second := rule
	second.ID, second.DestinationID = "second", "bills"
	if _, err := store.ProcessConfirmedSalary(t.Context(), receipt, Automatic, []Rule{rule, second}); !errors.Is(err, ErrInvalidRule) {
		t.Fatalf("overallocated rule set = %v", err)
	}
	assertLedgerCounts(t, pool, 0, 0, 0, 0)

	result, err := store.ProcessConfirmedSalary(t.Context(), receipt, Automatic, []Rule{rule})
	if err != nil || result.Execution == nil || result.Execution.RemainderKobo != 4_000_000 {
		t.Fatalf("corrected execution = %+v, %v", result, err)
	}
	assertLedgerCounts(t, pool, 1, 1, 0, 2)
}

func testReceipt() Receipt {
	return Receipt{
		Provider: "test-rail", Environment: Sandbox, Reference: "salary-test", UserID: "user-test",
		Currency: "NGN", AmountKobo: 10_000_000,
		ConfirmedAt: time.Date(2026, time.December, 9, 10, 0, 0, 0, time.UTC),
	}
}

func newTestStore(t *testing.T) (*Store, *pgxpool.Pool) {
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
	schema := "paysplit_test_" + strings.ToLower(rand.Text())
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
	store, err := NewStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	return store, pool
}

func assertBalance(t *testing.T, store *Store, account Account, want int64) {
	t.Helper()
	got, err := store.Balance(t.Context(), account)
	if err != nil || got != want {
		t.Fatalf("%s balance = %d kobo, %v, want %d", account.Kind, got, err, want)
	}
}

func assertLedgerCounts(t *testing.T, pool *pgxpool.Pool, receipts, executions, payouts, journals int) {
	t.Helper()
	var got [5]int
	err := pool.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM salary_receipts),
		       (SELECT count(*) FROM split_executions),
		       (SELECT count(*) FROM split_allocations WHERE destination_kind = 'beneficiary' AND allocated_kobo > 0),
		       (SELECT count(*) FROM ledger_journals),
		       (SELECT count(*) FROM (
		            SELECT journal_id FROM ledger_entries GROUP BY journal_id
		            HAVING count(*) <> 2 OR SUM(CASE WHEN side = 'debit' THEN amount_kobo ELSE -amount_kobo END) <> 0
		        ) AS unbalanced)`).Scan(&got[0], &got[1], &got[2], &got[3], &got[4])
	want := [5]int{receipts, executions, payouts, journals, 0}
	if err != nil || got != want {
		t.Fatalf("receipts, executions, payouts, journals, unbalanced = %v, %v, want %v", got, err, want)
	}
}
