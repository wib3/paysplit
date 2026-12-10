package squad

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const credit = `{
	"transaction_reference":"REFEXAMPLE1",
	"transaction_indicator":"C",
	"currency":"NGN",
	"principal_amount":"10000.00",
	"fee_charged":"25.00",
	"settled_amount":"9975.00",
	"merchant_settlement_date":null,
	"frozen_transaction":null,
	"customer":{"customer_identifier":"testcustomer"},
	"virtual_account":{"account_type":"static"}
}`

func TestCheckPayInKeepsFundingUnverified(t *testing.T) {
	tests := []struct {
		name       string
		balance    int64
		date       string
		wantStatus string
	}{
		{"zero ledger", 0, "null", "insufficient_ledger_balance"},
		{"balance with no settlement date", 997500, "null", "merchant_settlement_unreported"},
		{"balance and settlement date", 997500, `"2026-01-02T00:00:00Z"`, "receipt_ledger_credit_unverified"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row := strings.Replace(credit, `"merchant_settlement_date":null`, `"merchant_settlement_date":`+tt.date, 1)
			client := testSandbox(t, "["+row+"]", tt.balance)
			got, err := client.CheckPayIn(t.Context(), "REFEXAMPLE1")
			if err != nil {
				t.Fatal(err)
			}
			if got.PrincipalKobo != 1000000 || got.FeeKobo != 2500 || got.NetKobo != 997500 ||
				got.LedgerBalanceKobo != tt.balance || got.MerchantSettlementReported != (tt.date != "null") ||
				got.PayoutFundingStatus != tt.wantStatus {
				t.Fatalf("unexpected pay-in check: %+v", got)
			}
		})
	}
}

func TestCheckPayInRejectsUnverifiedCredit(t *testing.T) {
	tests := []struct {
		name string
		data string
		want error
	}{
		{"missing", "[]", ErrPayInNotFound},
		{"duplicate", "[" + credit + "," + credit + "]", ErrCreditUnverified},
		{"wrong customer", "[" + strings.Replace(credit, "testcustomer", "othercustomer", 1) + "]", ErrCreditUnverified},
		{"frozen", "[" + strings.Replace(credit, `"frozen_transaction":null`, `"frozen_transaction":{}`, 1) + "]", ErrCreditUnverified},
		{"debit", "[" + strings.Replace(credit, `"C"`, `"D"`, 1) + "]", ErrCreditUnverified},
		{"inconsistent amounts", "[" + strings.Replace(credit, "9975.00", "9975.01", 1) + "]", ErrCreditUnverified},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := testSandbox(t, tt.data, 0)
			if _, err := client.CheckPayIn(context.Background(), "REFEXAMPLE1"); !errors.Is(err, tt.want) {
				t.Fatalf("CheckPayIn error = %v, want %v", err, tt.want)
			}
		})
	}
}

func testSandbox(t *testing.T, transactions string, balance int64) *SandboxClient {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-fixture" {
			t.Errorf("unexpected Squad request method or auth")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/virtual-account/customer/transactions/testcustomer":
			fmt.Fprintf(w, `{"status":200,"success":true,"data":%s}`, transactions)
		case "/merchant/balance":
			if r.URL.Query().Get("currency_id") != "NGN" {
				t.Error("expected NGN balance query")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"status":200,"success":true,"data":{"balance":%d,"currency_id":"NGN","merchant_id":"example"}}`, balance)
		default:
			t.Errorf("unexpected Squad request path")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client := NewSandboxClient("test-fixture", "testcustomer")
	client.baseURL = server.URL
	return client
}
