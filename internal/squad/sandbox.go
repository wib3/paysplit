// Package squad reads payment evidence from the Squad sandbox.
package squad

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const sandboxURL = "https://sandbox-api-d.squadco.com"

const maxResponseBytes = 2 << 20

var (
	ErrPayInNotFound    = errors.New("Squad pay-in not found")
	ErrCreditUnverified = errors.New("Squad pay-in is not a verified NGN credit")
	ErrUpstream         = errors.New("Squad sandbox response unavailable")
)

// SandboxClient uses a server-configured test credential and customer binding.
type SandboxClient struct {
	client     *http.Client
	baseURL    string
	secret     string
	customerID string
}

func NewSandboxClient(secret, customerID string) *SandboxClient {
	return &SandboxClient{
		client: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL:    sandboxURL,
		secret:     secret,
		customerID: customerID,
	}
}

// PayInCheck summarizes one provider credit and the merchant-wide ledger balance.
type PayInCheck struct {
	Provider                   string `json:"provider"`
	Environment                string `json:"environment"`
	Currency                   string `json:"currency"`
	PrincipalKobo              int64  `json:"principal_kobo,string"`
	FeeKobo                    int64  `json:"fee_kobo,string"`
	NetKobo                    int64  `json:"net_kobo,string"`
	MerchantSettlementReported bool   `json:"merchant_settlement_reported"`
	LedgerBalanceKobo          int64  `json:"ledger_balance_kobo,string"`
	PayoutFundingStatus        string `json:"payout_funding_status"`
}

type transaction struct {
	Reference      string          `json:"transaction_reference"`
	Currency       string          `json:"currency"`
	Indicator      string          `json:"transaction_indicator"`
	Principal      string          `json:"principal_amount"`
	Fee            string          `json:"fee_charged"`
	Net            string          `json:"settled_amount"`
	SettlementDate *time.Time      `json:"merchant_settlement_date"`
	Frozen         json.RawMessage `json:"frozen_transaction"`
	LegacyFrozen   json.RawMessage `json:"froze_transaction"`
	Customer       struct {
		ID string `json:"customer_identifier"`
	} `json:"customer"`
	VirtualAccount struct {
		Type string `json:"account_type"`
	} `json:"virtual_account"`
}

func (c *SandboxClient) CheckPayIn(ctx context.Context, reference string) (PayInCheck, error) {
	var transactions []transaction
	path := "/virtual-account/customer/transactions/" + url.PathEscape(c.customerID)
	if err := c.get(ctx, path, &transactions); err != nil {
		return PayInCheck{}, err
	}

	var match *transaction
	for i := range transactions {
		if transactions[i].Reference == reference {
			if match != nil {
				return PayInCheck{}, ErrCreditUnverified
			}
			match = &transactions[i]
		}
	}
	if match == nil {
		return PayInCheck{}, ErrPayInNotFound
	}
	if match.Indicator != "C" || match.Currency != "NGN" ||
		reported(match.Frozen) || reported(match.LegacyFrozen) ||
		(match.Customer.ID != "" && match.Customer.ID != c.customerID) ||
		(match.VirtualAccount.Type != "" && match.VirtualAccount.Type != "static") {
		return PayInCheck{}, ErrCreditUnverified
	}

	principal, principalErr := nairaToKobo(match.Principal)
	fee, feeErr := nairaToKobo(match.Fee)
	net, netErr := nairaToKobo(match.Net)
	if principalErr != nil || feeErr != nil || netErr != nil ||
		net <= 0 || fee > principal || principal-fee != net {
		return PayInCheck{}, ErrCreditUnverified
	}

	var ledger struct {
		Balance  *int64 `json:"balance"`
		Currency string `json:"currency_id"`
	}
	if err := c.get(ctx, "/merchant/balance?currency_id=NGN", &ledger); err != nil {
		return PayInCheck{}, err
	}
	if ledger.Balance == nil || ledger.Currency != "NGN" {
		return PayInCheck{}, ErrUpstream
	}

	settlementReported := match.SettlementDate != nil && !match.SettlementDate.IsZero()
	// A merchant-wide balance cannot attribute a credit to this receipt.
	funding := "receipt_ledger_credit_unverified"
	if *ledger.Balance < net {
		funding = "insufficient_ledger_balance"
	} else if !settlementReported {
		funding = "merchant_settlement_unreported"
	}
	return PayInCheck{
		Provider: "squad", Environment: "sandbox", Currency: "NGN",
		PrincipalKobo: principal, FeeKobo: fee, NetKobo: net,
		MerchantSettlementReported: settlementReported,
		LedgerBalanceKobo:          *ledger.Balance,
		PayoutFundingStatus:        funding,
	}, nil
}

func (c *SandboxClient) get(ctx context.Context, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return ErrUpstream
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return ErrUpstream
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrUpstream
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return ErrUpstream
	}
	var envelope struct {
		Status  int             `json:"status"`
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Status != http.StatusOK ||
		!envelope.Success || !reported(envelope.Data) || json.Unmarshal(envelope.Data, target) != nil {
		return ErrUpstream
	}
	return nil
}

func reported(value json.RawMessage) bool {
	return len(value) > 0 && string(value) != "null"
}

func nairaToKobo(amount string) (int64, error) {
	whole, fractional, hasPoint := strings.Cut(amount, ".")
	if whole == "" || len(fractional) > 2 || (hasPoint && fractional == "") ||
		strings.ContainsFunc(whole+fractional, func(ch rune) bool { return ch < '0' || ch > '9' }) {
		return 0, ErrCreditUnverified
	}
	digits := whole + fractional + strings.Repeat("0", 2-len(fractional))
	return strconv.ParseInt(digits, 10, 64)
}
