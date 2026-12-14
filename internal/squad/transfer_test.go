package squad

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wib3/paysplit/internal/payout"
)

func TestTransferClientSubmitSendsKoboAndAuthorizes(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/payout/transfer" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":200,"success":true,"message":"Success","data":{"transaction_reference":"ps1_ab","response_description":"Approved or completed successfully","nip_transaction_reference":"nip-1"}}`))
	}))
	defer server.Close()

	client := newTransferClient("secret", server.URL)
	result, err := client.Submit(context.Background(), payout.TransferRequest{
		Reference: "ps1_ab", AmountKobo: 1000, BankCode: "000013",
		AccountNumber: "0123456789", AccountName: "Test User", Remark: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if body["amount"] != "1000" || body["bank_code"] != "000013" || body["transaction_reference"] != "ps1_ab" {
		t.Fatalf("request body = %v", body)
	}
	if !result.Final || !result.Success || result.ProviderTransactionID != "nip-1" {
		t.Fatalf("result = %+v", result)
	}
}

func TestTransferClientKeepsUncertainOutcomesOpen(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
	}{
		{"timeout", http.StatusFailedDependency, `{"status":424,"success":false,"message":"Timeout"}`},
		{"unprocessed", http.StatusUnprocessableEntity, `{"status":422,"success":false,"message":"Unprocessed"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			result, err := newTransferClient("secret", server.URL).
				Submit(context.Background(), payout.TransferRequest{Reference: "ps1_ab", AmountKobo: 1000})
			if err != nil {
				t.Fatal(err)
			}
			if result.Final {
				t.Fatalf("uncertain outcome treated as final: %+v", result)
			}
		})
	}
}

func TestTransferClientReversalReleases(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPreconditionFailed)
		_, _ = w.Write([]byte(`{"status":412,"success":false,"message":"Reversed"}`))
	}))
	defer server.Close()
	result, err := newTransferClient("secret", server.URL).
		Submit(context.Background(), payout.TransferRequest{Reference: "ps1_ab", AmountKobo: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Final || !result.Reversed {
		t.Fatalf("result = %+v", result)
	}
}

func TestTransferClientLookupClassifiesFinalStatus(t *testing.T) {
	for _, test := range []struct {
		name    string
		body    string
		success bool
		final   bool
	}{
		{"success", `{"status":200,"success":true,"message":"Success","data":{"response_description":"Transaction Success","response_code":"000","nip_transaction_reference":"nip-1"}}`, true, true},
		{"failed", `{"status":200,"success":true,"message":"Success","data":{"response_description":"Transaction Failed","response_code":"999"}}`, false, true},
		{"pending", `{"status":200,"success":true,"message":"Success","data":{"response_description":"Transaction Pending","response_code":"001"}}`, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/payout/requery" {
					t.Errorf("path = %q", r.URL.Path)
				}
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			result, err := newTransferClient("secret", server.URL).Lookup(context.Background(), "ps1_ab")
			if err != nil {
				t.Fatal(err)
			}
			if result.Final != test.final || result.Success != test.success {
				t.Fatalf("result = %+v", result)
			}
		})
	}
}

func TestTransferClientAuthFailureIsProviderError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	_, err := newTransferClient("secret", server.URL).
		Submit(context.Background(), payout.TransferRequest{Reference: "ps1_ab", AmountKobo: 1000})
	if !errors.Is(err, payout.ErrProvider) {
		t.Fatalf("error = %v", err)
	}
}
