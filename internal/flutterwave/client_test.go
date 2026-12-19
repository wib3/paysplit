package flutterwave

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/wib3/paysplit/internal/payout"
)

func testClient(baseURL string) *Client {
	return NewClient(Config{SecretKey: "FLWSECK_TEST-secret", BaseURL: baseURL})
}

func TestSubmitSendsNairaAndBearerKey(t *testing.T) {
	var body map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transfers" || r.Method != http.MethodPost {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer FLWSECK_TEST-secret" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		_, _ = w.Write([]byte(`{"status":"success","message":"Transfer Queued Successfully","data":{"id":123,"reference":"ps1_ab","status":"NEW","amount":10,"currency":"NGN"}}`))
	}))
	defer server.Close()

	result, err := testClient(server.URL).Submit(context.Background(), payout.TransferRequest{
		Reference: "ps1_ab", AmountKobo: 1000, BankCode: "044",
		AccountNumber: "0123456789", AccountName: "Test User", Remark: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 1000 kobo is 10 naira.
	if body["amount"] != float64(10) || body["account_bank"] != "044" ||
		body["account_number"] != "0123456789" || body["reference"] != "ps1_ab" ||
		body["currency"] != "NGN" {
		t.Fatalf("body = %v", body)
	}
	if result.Final {
		t.Fatalf("a queued transfer was treated as final: %+v", result)
	}
}

func TestSubmitClassifiesFinalStatus(t *testing.T) {
	for _, test := range []struct {
		status  string
		final   bool
		success bool
	}{
		{"SUCCESSFUL", true, true},
		{"FAILED", true, false},
		{"NEW", false, false},
		{"PENDING", false, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":"success","data":{"id":1,"reference":"r","status":"` + test.status + `"}}`))
		}))
		result, err := testClient(server.URL).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000})
		server.Close()
		if err != nil {
			t.Fatal(err)
		}
		if result.Final != test.final || result.Success != test.success {
			t.Fatalf("%s result = %+v", test.status, result)
		}
	}
}

func TestLookupMatchesReference(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transfers" || r.URL.Query().Get("reference") != "ps1_ab" {
			t.Errorf("request = %s", r.URL.String())
		}
		_, _ = w.Write([]byte(`{"status":"success","data":[{"id":1,"reference":"other","status":"FAILED"},{"id":2,"reference":"ps1_ab","status":"SUCCESSFUL"}]}`))
	}))
	defer server.Close()
	result, err := testClient(server.URL).Lookup(context.Background(), "ps1_ab")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Final || !result.Success || result.ProviderTransactionID != "2" {
		t.Fatalf("result = %+v", result)
	}
}

func TestRejectedSubmitIsFinalFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"status":"error","message":"Invalid account number"}`))
	}))
	defer server.Close()
	result, err := testClient(server.URL).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Final || result.Success || result.Description != "Invalid account number" {
		t.Fatalf("result = %+v", result)
	}
}

func TestAuthFailureIsProviderError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	_, err := testClient(server.URL).Submit(context.Background(), payout.TransferRequest{Reference: "r", AmountKobo: 1000})
	if !errors.Is(err, payout.ErrProvider) {
		t.Fatalf("error = %v", err)
	}
}
