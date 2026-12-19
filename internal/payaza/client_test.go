package payaza

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wib3/paysplit/internal/payout"
)

func testConfig(baseURL string) Config {
	return Config{
		PublicKey: "public-key", AccountReference: "1010000009", PIN: 123456,
		Environment: "sandbox", BaseURL: baseURL,
		Sender: Sender{Name: "PaySplit", Phone: "08000000000", Address: "Lagos"},
	}
}

func TestSubmitSendsDocumentedPayload(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/payout-receptor/payout" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		// The endpoint examples use the raw public key in Authorization.
		if r.Header.Get("Authorization") != "public-key" || r.Header.Get("X-TenantID") != "test" {
			t.Errorf("headers = %v", r.Header)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		// A successful submission is queued, not paid.
		_, _ = w.Write([]byte(`{"response_code":200,"response_message":"Request successfully submitted","response_content":{"transaction_status":"09","response_status":"TRANSACTION_INITIATED","response_description":"Transaction has been successfully submitted for processing"}}`))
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
	// 1000 kobo is 10 naira; Payaza uses major units.
	if payload["payout_amount"] != float64(10) || payload["transaction_pin"] != float64(123456) ||
		payload["account_reference"] != "1010000009" {
		t.Fatalf("service_payload = %v", payload)
	}
	list, _ := payload["payout_beneficiaries"].([]any)
	if len(list) != 1 {
		t.Fatalf("beneficiaries = %v", list)
	}
	beneficiary, _ := list[0].(map[string]any)
	if beneficiary["account_number"] != "0123456789" || beneficiary["bank_code"] != "000013" ||
		beneficiary["transaction_reference"] != "PAYSPLIT_ps1_ab" || beneficiary["credit_amount"] != float64(10) {
		t.Fatalf("beneficiary = %v", beneficiary)
	}
	if result.Final {
		t.Fatalf("a queued submission was treated as final: %+v", result)
	}
}

func TestLookupUsesGETAndClassifiesStatus(t *testing.T) {
	tests := []struct {
		name     string
		status   string
		final    bool
		success  bool
		reversed bool
	}{
		{"success", "NIP_SUCCESS", true, true, false},
		{"failure", "NIP_FAILURE", true, false, false},
		{"pending", "NIP_PENDING", false, false, false},
		{"initiated", "TRANSACTION_INITIATED", false, false, false},
		{"escrow", "ESCROW_SUCCESS", false, false, false},
		{"reversed", "REVERSED", true, false, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("method = %s", r.Method)
				}
				if r.URL.Path != "/payaza-account/api/v1/mainaccounts/merchant/transaction/PAYSPLIT_ps1_ab" {
					t.Errorf("path = %q", r.URL.Path)
				}
				_, _ = w.Write([]byte(`{"message":"Transaction fetched","status":true,"data":{"transactionStatus":"` + test.status + `","sessionId":"sess-1","responseCode":"00","responseMessage":"Approved or Completely Successful"}}`))
			}))
			result, err := NewClient(testConfig(server.URL)).Lookup(context.Background(), "ps1_ab")
			server.Close()
			if err != nil {
				t.Fatal(err)
			}
			if result.Final != test.final || result.Success != test.success || result.Reversed != test.reversed {
				t.Fatalf("%s result = %+v", test.status, result)
			}
			if test.success && result.ProviderTransactionID != "sess-1" {
				t.Fatalf("provider transaction id = %q", result.ProviderTransactionID)
			}
		})
	}
}

func TestLiveTenantHeader(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TenantID") != "live" {
			t.Errorf("tenant = %q, want live", r.Header.Get("X-TenantID"))
		}
		_, _ = w.Write([]byte(`{"response_content":{"response_status":"TRANSACTION_INITIATED"}}`))
	}))
	defer server.Close()
	config := testConfig(server.URL)
	config.Environment = "live"
	if _, err := NewClient(config).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000}); err != nil {
		t.Fatal(err)
	}
}

func TestPayazaAuthScheme(t *testing.T) {
	expected := "Payaza " + base64.StdEncoding.EncodeToString([]byte("public-key"))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != expected {
			t.Errorf("authorization = %q, want %q", r.Header.Get("Authorization"), expected)
		}
		_, _ = w.Write([]byte(`{"response_content":{"response_status":"TRANSACTION_INITIATED"}}`))
	}))
	defer server.Close()
	config := testConfig(server.URL)
	config.AuthScheme = "payaza"
	if _, err := NewClient(config).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000}); err != nil {
		t.Fatal(err)
	}
}

func TestTenantOverride(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-TenantID") != "BU-1" {
			t.Errorf("tenant = %q, want the override", r.Header.Get("X-TenantID"))
		}
		_, _ = w.Write([]byte(`{"response_content":{"response_status":"TRANSACTION_INITIATED"}}`))
	}))
	defer server.Close()
	config := testConfig(server.URL)
	config.TenantID = "BU-1"
	if _, err := NewClient(config).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000}); err != nil {
		t.Fatal(err)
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
