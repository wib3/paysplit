package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wib3/paysplit/internal/payout"
)

type fakePayoutEngine struct {
	attempt *payout.Attempt
	err     error
	calls   int
}

func (f *fakePayoutEngine) Submit(context.Context, int64) (*payout.Attempt, error) {
	f.calls++
	return f.attempt, f.err
}

func (f *fakePayoutEngine) Reconcile(context.Context, int64) (*payout.Attempt, error) {
	f.calls++
	return f.attempt, f.err
}

func (f *fakePayoutEngine) Get(context.Context, int64) (*payout.Attempt, error) {
	f.calls++
	return f.attempt, f.err
}

func payoutRouter(engine PayoutEngine) http.Handler {
	return NewRouterWithOptions(fakeDB{}, testLogger(), RouterOptions{
		Product: ProductOptions{
			Verifier:      fakeTokenVerifier{users: map[string]string{"valid": "user-1"}},
			KYC:           fakeKYCStatus{status: "approved"},
			Destinations:  &fakeDestinations{},
			Salary:        &fakeSalary{},
			Payout:        engine,
			Environment:   "sandbox",
			OperatorToken: "operator-token",
		},
	})
}

func TestPayoutRoutesRequireOperatorToken(t *testing.T) {
	engine := &fakePayoutEngine{}
	router := payoutRouter(engine)
	for _, path := range []string{"/v1/payouts/1", "/v1/payouts/1/reconcile"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("%s status = %d, want 401", path, response.Code)
		}
	}
	if engine.calls != 0 {
		t.Fatal("an unauthenticated payout reached the engine")
	}
}

func TestPayoutSubmitReturnsAttempt(t *testing.T) {
	engine := &fakePayoutEngine{attempt: &payout.Attempt{
		AllocationID: 7, Provider: "payaza", Reference: "PAYSPLIT_ps7_ab",
		Status: payout.StatusSettled, AmountKobo: 250_000, Currency: "NGN",
		AccountNumber: "0123456789",
	}}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/payouts/7", nil)
	request.Header.Set("Authorization", "Bearer operator-token")
	payoutRouter(engine).ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	for _, expected := range []string{`"status":"settled"`, `"reference":"PAYSPLIT_ps7_ab"`, `"account_number":"******6789"`} {
		if !strings.Contains(response.Body.String(), expected) {
			t.Fatalf("body %s missing %s", response.Body.String(), expected)
		}
	}
}

func TestPayoutNotEligibleIsConflict(t *testing.T) {
	engine := &fakePayoutEngine{err: payout.ErrNotEligible}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/payouts/9/reconcile", nil)
	request.Header.Set("Authorization", "Bearer operator-token")
	payoutRouter(engine).ServeHTTP(response, request)
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "PAYOUT_NOT_ELIGIBLE") {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}
