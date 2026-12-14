package payaza

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wib3/paysplit/internal/payout"
)

func testConfig(baseURL string) Config {
	return Config{
		APIKey: "secret-key", TenantID: "BU-TEST", PIN: 123456,
		Environment: "sandbox", BaseURL: baseURL,
		Sender: Sender{Name: "PaySplit", Phone: "08000000000", Address: "Lagos"},
	}
}

func TestSubmitSendsDocumentedPayload(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/payout-receptor/payout" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "secret-key" || r.Header.Get("X-TenantID") != "BU-TEST" {
			t.Errorf("headers = %v", r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"response_code":200,"response_message":"Request successful","response_content":{"status":"success","transaction_id":"tx-1"}}`))
	}))
	defer server.Close()

	client := NewClient(testConfig(server.URL))
	result, err := client.Submit(context.Background(), payout.TransferRequest{
		Reference: "ps1_ab", AmountKobo: 1000, BankCode: "000013",
		AccountNumber: "0123456789", AccountName: "Test User", Remark: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if body["transaction_type"] != "nuban" {
		t.Fatalf("transaction_type = %v", body["transaction_type"])
	}
	payload, _ := body["service_payload"].(map[string]any)
	if payload["payout_amount"] != float64(1000) || payload["transaction_pin"] != float64(123456) {
		t.Fatalf("service_payload = %v", payload)
	}
	list, _ := payload["payout_beneficiaries"].([]any)
	if len(list) != 1 {
		t.Fatalf("beneficiaries = %v", list)
	}
	beneficiary, _ := list[0].(map[string]any)
	if beneficiary["account_number"] != "0123456789" || beneficiary["bank_code"] != "000013" ||
		beneficiary["transaction_reference"] != "PAYSPLIT_ps1_ab" {
		t.Fatalf("beneficiary = %v", beneficiary)
	}
	if !result.Final || !result.Success || result.ProviderTransactionID != "tx-1" {
		t.Fatalf("result = %+v", result)
	}
}

func TestNairaUnitConvertsExactly(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"response_content":{"status":"success"}}`))
	}))
	defer server.Close()
	config := testConfig(server.URL)
	config.AmountUnit = "naira"
	client := NewClient(config)
	if _, err := client.Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1_000}); err != nil {
		t.Fatal(err)
	}
	payload, _ := body["service_payload"].(map[string]any)
	if payload["payout_amount"] != float64(10) {
		t.Fatalf("payout_amount = %v, want 10 naira", payload["payout_amount"])
	}

	// A fractional naira amount is refused rather than rounded silently.
	if _, err := client.Submit(context.Background(), payout.TransferRequest{Reference: "r2", AmountKobo: 1_050}); !errors.Is(err, payout.ErrProvider) {
		t.Fatalf("fractional naira error = %v", err)
	}
}

func TestFailureAndReversalClassification(t *testing.T) {
	for _, test := range []struct {
		status   string
		final    bool
		success  bool
		reversed bool
	}{
		{"failed", true, false, false},
		{"reversed", true, false, true},
		{"pending", false, false, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"response_content":{"status":"` + test.status + `"}}`))
		}))
		result, err := NewClient(testConfig(server.URL)).Lookup(context.Background(), "r")
		server.Close()
		if err != nil {
			t.Fatal(err)
		}
		if result.Final != test.final || result.Success != test.success || result.Reversed != test.reversed {
			t.Fatalf("%s result = %+v", test.status, result)
		}
	}
}

func TestServerErrorIsProviderError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	_, err := NewClient(testConfig(server.URL)).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000})
	if !errors.Is(err, payout.ErrProvider) {
		t.Fatalf("error = %v", err)
	}
}
