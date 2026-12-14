package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wib3/paysplit/internal/destinations"
	"github.com/wib3/paysplit/internal/salary"
	"github.com/wib3/paysplit/internal/squad"
)

type fakeKYCStatus struct {
	status string
	err    error
}

func (f fakeKYCStatus) Status(context.Context, string, string) (string, error) {
	return f.status, f.err
}

func (f fakeKYCStatus) IsApproved(context.Context, string, string) (bool, error) {
	return f.status == "approved", f.err
}

type fakeDestinations struct {
	createdWallet   destinations.Wallet
	createWalletErr error
	wallets         []destinations.Wallet
	rules           []destinations.Rule
	rulesErr        error
}

func (f *fakeDestinations) CreateWallet(_ context.Context, wallet *destinations.Wallet) error {
	if f.createWalletErr != nil {
		return f.createWalletErr
	}
	wallet.ID = "wal_00000000000000000000000000000000"
	f.createdWallet = *wallet
	return nil
}
func (f *fakeDestinations) ListWallets(context.Context, string) ([]destinations.Wallet, error) {
	return f.wallets, nil
}
func (f *fakeDestinations) GetWallet(context.Context, string, string) (destinations.Wallet, error) {
	return destinations.Wallet{}, destinations.ErrNotFound
}
func (f *fakeDestinations) UpdateWallet(context.Context, string, string, destinations.WalletPatch) (destinations.Wallet, error) {
	return destinations.Wallet{}, destinations.ErrNotFound
}
func (f *fakeDestinations) DeleteWallet(context.Context, string, string) error {
	return destinations.ErrNotFound
}
func (f *fakeDestinations) CreateBeneficiary(context.Context, *destinations.Beneficiary) error {
	return nil
}
func (f *fakeDestinations) ListBeneficiaries(context.Context, string) ([]destinations.Beneficiary, error) {
	return nil, nil
}
func (f *fakeDestinations) GetBeneficiary(context.Context, string, string) (destinations.Beneficiary, error) {
	return destinations.Beneficiary{}, destinations.ErrNotFound
}
func (f *fakeDestinations) UpdateBeneficiary(context.Context, string, string, destinations.BeneficiaryPatch) (destinations.Beneficiary, error) {
	return destinations.Beneficiary{}, destinations.ErrNotFound
}
func (f *fakeDestinations) DeleteBeneficiary(context.Context, string, string) error {
	return destinations.ErrNotFound
}
func (f *fakeDestinations) CreateRule(context.Context, *destinations.Rule) error { return nil }
func (f *fakeDestinations) ListRules(context.Context, string, bool) ([]destinations.Rule, error) {
	return f.rules, f.rulesErr
}
func (f *fakeDestinations) GetRule(context.Context, string, string) (destinations.Rule, error) {
	return destinations.Rule{}, destinations.ErrNotFound
}
func (f *fakeDestinations) UpdateRule(context.Context, string, string, destinations.RulePatch) (destinations.Rule, error) {
	return destinations.Rule{}, destinations.ErrNotFound
}
func (f *fakeDestinations) DeleteRule(context.Context, string, string) error {
	return destinations.ErrNotFound
}

type fakeSalary struct {
	unclaimed       *salary.Receipt
	unclaimedFound  bool
	unclaimedErr    error
	existing        *salary.ExecutionRecord
	existingFound   bool
	receiptExists   bool
	processResult   salary.ReceiptResult
	processErr      error
	receivedReceipt salary.Receipt
	receivedTrigger salary.Trigger
	receivedRules   []salary.Rule
	execution       *salary.ExecutionRecord
}

func (f *fakeSalary) ProcessConfirmedSalary(_ context.Context, receipt salary.Receipt, trigger salary.Trigger, rules []salary.Rule) (salary.ReceiptResult, error) {
	f.receivedReceipt = receipt
	f.receivedTrigger = trigger
	f.receivedRules = rules
	return f.processResult, f.processErr
}

func (f *fakeSalary) ResolvePayout(context.Context, int64, salary.PayoutOutcome) (salary.AllocationStatus, error) {
	return salary.PayoutSettled, nil
}

func (f *fakeSalary) UnclaimedReceipt(context.Context, salary.Environment, string) (*salary.Receipt, bool, error) {
	return f.unclaimed, f.unclaimedFound, f.unclaimedErr
}

func (f *fakeSalary) ExecutionForReference(context.Context, salary.Environment, string, string) (*salary.ExecutionRecord, bool, error) {
	return f.existing, f.existingFound, nil
}

func (f *fakeSalary) ReceiptByReference(context.Context, salary.Environment, string, string) (*salary.Receipt, bool, error) {
	return nil, f.receiptExists, nil
}

func (f *fakeSalary) ListExecutions(context.Context, string, int) ([]salary.ExecutionRecord, error) {
	return nil, nil
}

func (f *fakeSalary) GetExecution(context.Context, string, int64) (*salary.ExecutionRecord, error) {
	if f.execution == nil {
		return nil, salary.ErrExecutionNotFound
	}
	return f.execution, nil
}

func (f *fakeSalary) Balances(context.Context, salary.Environment, string) (salary.Balances, error) {
	return salary.Balances{}, nil
}

func (f *fakeSalary) RecentTransactions(context.Context, salary.Environment, string, int) ([]salary.Transaction, error) {
	return nil, nil
}

type fakeSquadChecker struct {
	check     squad.PayInCheck
	err       error
	reference string
}

func (f *fakeSquadChecker) CheckPayIn(_ context.Context, reference string) (squad.PayInCheck, error) {
	f.reference = reference
	return f.check, f.err
}

func productRouter(kyc KYCStatusReader, stores DestinationStore, engine SalaryEngine, verifier AccessTokenVerifier, operator string, checker SquadPayInChecker) http.Handler {
	return NewRouterWithOptions(fakeDB{}, testLogger(), RouterOptions{
		Product: ProductOptions{
			Verifier:      verifier,
			KYC:           kyc,
			Destinations:  stores,
			Salary:        engine,
			Environment:   "sandbox",
			OperatorToken: operator,
			SquadPayIn:    checker,
		},
	})
}

func TestProductRoutesRequireAuthentication(t *testing.T) {
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, &fakeSalary{},
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "operator-token", nil)
	for _, header := range []string{"", "Bearer wrong"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/v1/wallets", nil)
		request.Header.Set("Authorization", header)
		router.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("authorization %q: status = %d, want 401", header, response.Code)
		}
	}
}

func TestProductRoutesFailClosedWithoutVerifier(t *testing.T) {
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, &fakeSalary{}, nil, "", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/v1/wallets", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.Code)
	}
}

func TestWalletCreationBindsVerifiedUser(t *testing.T) {
	stores := &fakeDestinations{}
	router := productRouter(fakeKYCStatus{status: "approved"}, stores, &fakeSalary{},
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/wallets",
		strings.NewReader(`{"name":"Savings","category":"savings","target_kobo":"100000","description":"rainy"}`))
	request.Header.Set("Authorization", "Bearer valid")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if stores.createdWallet.UserID != "user-1" || stores.createdWallet.Name != "Savings" ||
		stores.createdWallet.TargetKobo == nil || *stores.createdWallet.TargetKobo != 100000 {
		t.Fatalf("created wallet = %+v", stores.createdWallet)
	}
}

func TestRunNowRequiresApprovedKYC(t *testing.T) {
	engine := &fakeSalary{unclaimedFound: true}
	stores := &fakeDestinations{}
	router := productRouter(fakeKYCStatus{status: "in_progress"}, stores, engine,
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/split-executions/run-now", nil)
	request.Header.Set("Authorization", "Bearer valid")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusForbidden || engine.receivedReceipt.Reference != "" {
		t.Fatalf("status = %d, process called = %v", response.Code, engine.receivedReceipt.Reference != "")
	}
}

func TestRunNowRejectsWhenNoEligibleFunds(t *testing.T) {
	engine := &fakeSalary{unclaimedFound: false}
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, engine,
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/split-executions/run-now", nil)
	request.Header.Set("Authorization", "Bearer valid")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "NO_ELIGIBLE_FUNDS") {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestRunNowExecutesManualSplit(t *testing.T) {
	engine := &fakeSalary{
		unclaimed:      &salary.Receipt{Provider: "squad", Environment: salary.Sandbox, Reference: "ref-1", UserID: "user-1", Currency: "NGN", AmountKobo: 1000},
		unclaimedFound: true,
		processResult: salary.ReceiptResult{
			ReceiptID: 7, Cycle: "2026-12",
			Execution: &salary.Execution{Trigger: salary.Manual, RemainderKobo: 400},
		},
		execution: &salary.ExecutionRecord{
			ReceiptID: 7, Cycle: "2026-12", Trigger: salary.Manual, RemainderKobo: 400,
			SalaryKobo: 1000, Allocations: []salary.Allocation{},
		},
	}
	stores := &fakeDestinations{rules: []destinations.Rule{
		{ID: "rule_1", DestinationKind: "wallet", DestinationID: "wal_1", Priority: 1, FixedKobo: 600, CreatedAt: time.Time{}},
	}}
	router := productRouter(fakeKYCStatus{status: "approved"}, stores, engine,
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/split-executions/run-now", nil)
	request.Header.Set("Authorization", "Bearer valid")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if engine.receivedTrigger != salary.Manual || len(engine.receivedRules) != 1 {
		t.Fatalf("trigger/rules = %v/%d", engine.receivedTrigger, len(engine.receivedRules))
	}
}

func TestPayInRequiresOperatorToken(t *testing.T) {
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, &fakeSalary{}, nil, "operator-token", &fakeSquadChecker{})
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
		strings.NewReader(`{"user_id":"user-1","reference":"ref-1"}`))
	router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", response.Code)
	}
}

func TestPayInRequiresVerifiedUser(t *testing.T) {
	router := productRouter(fakeKYCStatus{status: "pending_review"}, &fakeDestinations{}, &fakeSalary{}, nil, "operator-token", &fakeSquadChecker{})
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
		strings.NewReader(`{"user_id":"user-1","reference":"ref-1"}`))
	request.Header.Set("Authorization", "Bearer operator-token")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "KYC_REQUIRED") {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestPayInProcessesVerifiedNetCredit(t *testing.T) {
	engine := &fakeSalary{processResult: salary.ReceiptResult{ReceiptID: 3, Cycle: "2026-12"}}
	checker := &fakeSquadChecker{check: squad.PayInCheck{
		Provider: "squad", Environment: "sandbox", Currency: "NGN",
		PrincipalKobo: 1_000_000, FeeKobo: 2_500, NetKobo: 997_500,
		MerchantSettlementReported: true, LedgerBalanceKobo: 5_000_000,
		PayoutFundingStatus: "receipt_ledger_credit_unverified",
	}}
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, engine, nil, "operator-token", checker)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
		strings.NewReader(`{"user_id":"user-1","reference":"ref-1"}`))
	request.Header.Set("Authorization", "Bearer operator-token")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if engine.receivedReceipt.AmountKobo != 997_500 || engine.receivedReceipt.Provider != "squad" ||
		engine.receivedReceipt.UserID != "user-1" || engine.receivedTrigger != salary.Automatic {
		t.Fatalf("processed receipt = %+v trigger=%s", engine.receivedReceipt, engine.receivedTrigger)
	}
	if !strings.Contains(response.Body.String(), `"net_kobo":"997500"`) {
		t.Fatalf("response missing pay-in evidence: %s", response.Body.String())
	}
}

func TestPayInReplayReturnsExistingExecution(t *testing.T) {
	engine := &fakeSalary{existing: &salary.ExecutionRecord{
		ReceiptID: 9, Cycle: "2026-12", Trigger: salary.Automatic, SalaryKobo: 1000,
	}, existingFound: true}
	checker := &fakeSquadChecker{}
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, engine, nil, "operator-token", checker)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
		strings.NewReader(`{"user_id":"user-1","reference":"ref-1"}`))
	request.Header.Set("Authorization", "Bearer operator-token")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"replayed":true`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if checker.reference != "" {
		t.Fatalf("Squad was queried again for a recorded pay-in: %q", checker.reference)
	}
}

func TestPayInRejectsUnknownCredit(t *testing.T) {
	engine := &fakeSalary{}
	checker := &fakeSquadChecker{err: squad.ErrPayInNotFound}
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, engine, nil, "operator-token", checker)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
		strings.NewReader(`{"user_id":"user-1","reference":"ref-1"}`))
	request.Header.Set("Authorization", "Bearer operator-token")
	router.ServeHTTP(response, request)

	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", response.Code)
	}
	if engine.receivedReceipt.Reference != "" {
		t.Fatal("an unverified credit reached the split engine")
	}
}

func TestPayInRejectsMismatchedOutcome(t *testing.T) {
	engine := &fakeSalary{}
	checker := &fakeSquadChecker{err: squad.ErrCreditUnverified}
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, engine, nil, "operator-token", checker)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/sandbox/squad/pay-ins",
		strings.NewReader(`{"user_id":"user-1","reference":"ref-1"}`))
	request.Header.Set("Authorization", "Bearer operator-token")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", response.Code)
	}
}

func TestProductRequestValidation(t *testing.T) {
	stores := &fakeDestinations{}
	router := productRouter(fakeKYCStatus{status: "approved"}, stores, &fakeSalary{},
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	tests := []struct {
		name string
		body string
	}{
		{"unknown field", `{"name":"x","user_id":"attacker"}`},
		{"missing body", ``},
		{"invalid target", `{"name":"x","category":"savings","target_kobo":"12.5"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/v1/wallets", strings.NewReader(tt.body))
			request.Header.Set("Authorization", "Bearer valid")
			router.ServeHTTP(response, request)
			if response.Code != http.StatusBadRequest && response.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
			}
		})
	}
	if stores.createdWallet.ID != "" {
		t.Fatal("an invalid request created a Wallet")
	}
}

func TestErrorMappingForDestinations(t *testing.T) {
	stores := &fakeDestinations{createWalletErr: destinations.ErrDestination}
	router := productRouter(fakeKYCStatus{status: "approved"}, stores, &fakeSalary{},
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/wallets",
		strings.NewReader(`{"name":"x","category":"savings"}`))
	request.Header.Set("Authorization", "Bearer valid")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "DESTINATION_IN_USE") {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestKYCStatusResponse(t *testing.T) {
	router := productRouter(fakeKYCStatus{status: "approved"}, &fakeDestinations{}, &fakeSalary{},
		fakeTokenVerifier{users: map[string]string{"valid": "user-1"}}, "", nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/v1/kyc/status", nil)
	request.Header.Set("Authorization", "Bearer valid")
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["status"] != "approved" || body["environment"] != "sandbox" {
		t.Fatalf("body = %v", body)
	}
}

func TestParseHelpers(t *testing.T) {
	if got := maskAccount("0123456789"); got != "******6789" {
		t.Fatalf("masked account = %q", got)
	}
	if maskAccount("1234") != "****" {
		t.Fatal("short account was not fully masked")
	}
	for _, invalid := range []string{"", "12a", "1.5", "-1"} {
		raw := invalid
		if _, err := parseKoboInput(&raw); err == nil {
			t.Fatalf("parseKoboInput(%q) unexpectedly succeeded", invalid)
		}
	}
	value := "0"
	amount, err := parseKoboInput(&value)
	if err != nil || amount == nil || *amount != 0 {
		t.Fatalf("zero amount = %v, %v", amount, err)
	}
}
