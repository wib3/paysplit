package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wib3/paysplit/internal/destinations"
	"github.com/wib3/paysplit/internal/dojah"
	"github.com/wib3/paysplit/internal/kyc"
	"github.com/wib3/paysplit/internal/salary"
	"github.com/wib3/paysplit/internal/squad"
)

// TestSandboxPayInToSplitToPayout exercises the assessment's core flow against
// PostgreSQL: an approved user, active rules, a verified Squad credit, the
// ledger-backed split, reads, payout settlement and pay-in replay.
func TestSandboxPayInToSplitToPayout(t *testing.T) {
	kycStore, destinationsStore, salaryStore, pool := newProductTestStores(t)
	ctx := t.Context()

	if err := kycStore.RegisterAttempt(ctx, kyc.EnvironmentSandbox, "kyc-ref-1", "user-1"); err != nil {
		t.Fatal(err)
	}
	approved := dojah.Event{
		ReferenceID: "kyc-ref-1", VerificationStatus: dojah.StatusCompleted,
		OverallPassed: boolPtr(true), IdentityPassed: boolPtr(true), LivenessPassed: boolPtr(true),
	}
	if _, err := kycStore.RecordDojahEvent(ctx, kyc.EnvironmentSandbox, approved, strings.Repeat("a", 64)); err != nil {
		t.Fatal(err)
	}

	wallet := &destinations.Wallet{UserID: "user-1", Name: "Savings", Category: "savings"}
	if err := destinationsStore.CreateWallet(ctx, wallet); err != nil {
		t.Fatal(err)
	}
	beneficiary := &destinations.Beneficiary{
		UserID: "user-1", Name: "Mother", Category: "family", BankName: "Test Bank",
		BankCode: "000001", AccountNumber: "0123456789", AccountName: "Test User",
	}
	if err := destinationsStore.CreateBeneficiary(ctx, beneficiary); err != nil {
		t.Fatal(err)
	}
	for _, rule := range []*destinations.Rule{
		{UserID: "user-1", DestinationKind: "wallet", DestinationID: wallet.ID, Priority: 1, BasisPoints: 1_000, Active: true},
		{UserID: "user-1", DestinationKind: "beneficiary", DestinationID: beneficiary.ID, Priority: 2, FixedKobo: 250_000, Active: true},
	} {
		if err := destinationsStore.CreateRule(ctx, rule); err != nil {
			t.Fatal(err)
		}
	}

	checker := &fakeSquadChecker{check: squad.PayInCheck{
		Provider: "squad", Environment: "sandbox", Currency: "NGN",
		PrincipalKobo: 1_000_000, FeeKobo: 0, NetKobo: 1_000_000,
		MerchantSettlementReported: true, LedgerBalanceKobo: 10_000_000,
		PayoutFundingStatus: "receipt_ledger_credit_unverified",
	}}
	router := NewRouterWithOptions(pool, testLogger(), RouterOptions{
		Product: ProductOptions{
			Verifier:      fakeTokenVerifier{users: map[string]string{"valid": "user-1"}},
			KYC:           kycStore,
			Destinations:  destinationsStore,
			Salary:        salaryStore,
			Environment:   "sandbox",
			SquadPayIn:    checker,
			OperatorToken: "operator-token",
		},
	})

	payIn := func() *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
			strings.NewReader(`{"user_id":"user-1","reference":"pay-ref-1"}`))
		request.Header.Set("Authorization", "Bearer operator-token")
		router.ServeHTTP(response, request)
		return response
	}

	response := payIn()
	if response.Code != http.StatusCreated {
		t.Fatalf("pay-in status = %d body=%s", response.Code, response.Body.String())
	}
	var created struct {
		ReceiptID int64 `json:"receipt_id"`
		Execution *struct {
			Allocations []struct {
				ID              int64  `json:"id"`
				DestinationKind string `json:"destination_kind"`
				AllocatedKobo   string `json:"allocated_kobo"`
				Status          string `json:"status"`
			} `json:"allocations"`
		} `json:"execution"`
		PayIn struct {
			NetKobo string `json:"net_kobo"`
		} `json:"pay_in"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.PayIn.NetKobo != "1000000" || created.Execution == nil || len(created.Execution.Allocations) != 2 {
		t.Fatalf("created pay-in = %s", response.Body.String())
	}
	var payoutAllocationID int64
	for _, allocation := range created.Execution.Allocations {
		if allocation.DestinationKind == "beneficiary" {
			payoutAllocationID = allocation.ID
			if allocation.Status != "payout_reserved" || allocation.AllocatedKobo != "250000" {
				t.Fatalf("beneficiary allocation = %+v", allocation)
			}
		}
	}
	if payoutAllocationID == 0 {
		t.Fatal("no beneficiary reservation was created")
	}

	get := func(path string) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer valid")
		router.ServeHTTP(response, request)
		return response
	}

	balances := get("/v1/balances")
	if balances.Code != http.StatusOK {
		t.Fatalf("balances status = %d body=%s", balances.Code, balances.Body.String())
	}
	var balanceBody struct {
		SalaryAvailableKobo string `json:"salary_available_kobo"`
		PayoutReservedKobo  string `json:"payout_reserved_kobo"`
		Wallets             []struct {
			WalletID    string `json:"wallet_id"`
			BalanceKobo string `json:"balance_kobo"`
		} `json:"wallets"`
	}
	if err := json.Unmarshal(balances.Body.Bytes(), &balanceBody); err != nil {
		t.Fatal(err)
	}
	if balanceBody.SalaryAvailableKobo != "650000" || balanceBody.PayoutReservedKobo != "250000" ||
		len(balanceBody.Wallets) != 1 || balanceBody.Wallets[0].BalanceKobo != "100000" {
		t.Fatalf("balances = %s", balances.Body.String())
	}

	executions := get("/v1/split-executions")
	if executions.Code != http.StatusOK || !strings.Contains(executions.Body.String(), `"receipt_id":`) {
		t.Fatalf("executions = %d %s", executions.Code, executions.Body.String())
	}
	transactions := get("/v1/transactions")
	var transactionBody struct {
		Transactions []struct {
			Type string `json:"type"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(transactions.Body.Bytes(), &transactionBody); err != nil {
		t.Fatal(err)
	}
	if len(transactionBody.Transactions) != 3 {
		t.Fatalf("transactions = %s", transactions.Body.String())
	}

	resolve := httptest.NewRecorder()
	resolveRequest := httptest.NewRequest(http.MethodPost,
		"/v1/sandbox/squad/payouts/"+strconv.FormatInt(payoutAllocationID, 10)+"/resolve",
		strings.NewReader(`{"outcome":"paid"}`))
	resolveRequest.Header.Set("Authorization", "Bearer operator-token")
	router.ServeHTTP(resolve, resolveRequest)
	if resolve.Code != http.StatusOK || !strings.Contains(resolve.Body.String(), "payout_settled") {
		t.Fatalf("resolve = %d %s", resolve.Code, resolve.Body.String())
	}

	replayed := payIn()
	if replayed.Code != http.StatusOK || !strings.Contains(replayed.Body.String(), `"replayed":true`) {
		t.Fatalf("replay = %d %s", replayed.Code, replayed.Body.String())
	}
	var receipts int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM salary_receipts WHERE provider_reference = 'pay-ref-1'").Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("stored receipts = %d, %v", receipts, err)
	}
}

func boolPtr(value bool) *bool { return &value }

func newProductTestStores(t *testing.T) (*kyc.PostgresStore, *destinations.Store, *salary.Store, *pgxpool.Pool) {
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
	schema := "paysplit_product_test_" + strings.ToLower(rand.Text())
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
	salaryStore, err := salary.NewStore(pool)
	if err != nil {
		t.Fatal(err)
	}
	return kyc.NewPostgresStore(pool), destinations.NewStore(pool), salaryStore, pool
}
