// Package payaza adapts Payaza's payout API to the payout.TransferClient port.
package payaza

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/wib3/paysplit/internal/payout"
)

const (
	baseURLTest = "https://api.payaza.africa/test"
	baseURLLive = "https://api.payaza.africa/live"
	maxBody     = 2 << 20
)

// Client submits and re-queries NUBAN payouts. A transaction PIN is required in
// the payload. AmountUnit records whether the account expects kobo or naira;
// it defaults to kobo and must be confirmed against the sandbox dashboard.
type Client struct {
	http     *http.Client
	baseURL  string
	apiKey   string
	tenantID string
	pin      int64
	unit     string
	sender   sender
}

type Config struct {
	APIKey      string
	TenantID    string
	PIN         int64
	Environment string
	AmountUnit  string
	Sender      Sender
	// BaseURL overrides the environment URL. It exists for tests.
	BaseURL string
}

type Sender struct {
	Name    string
	Phone   string
	Address string
}

type sender struct {
	Name    string `json:"sender_name"`
	Phone   string `json:"sender_phone_number"`
	Address string `json:"sender_address"`
	Country string `json:"sender_country"`
	Sandbox string `json:"sender_sandbox"`
}

func NewClient(cfg Config) *Client {
	base := baseURLLive
	if strings.EqualFold(cfg.Environment, "sandbox") {
		base = baseURLTest
	}
	if cfg.BaseURL != "" {
		base = cfg.BaseURL
	}
	tenant := cfg.TenantID
	if tenant == "" {
		tenant = cfg.APIKey
	}
	unit := strings.ToLower(strings.TrimSpace(cfg.AmountUnit))
	if unit != "naira" {
		unit = "kobo"
	}
	return &Client{
		http: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL:  base,
		apiKey:   cfg.APIKey,
		tenantID: tenant,
		pin:      cfg.PIN,
		unit:     unit,
		sender: sender{
			Name: cfg.Sender.Name, Phone: cfg.Sender.Phone, Address: cfg.Sender.Address,
			Country: "NGA", Sandbox: "sandbox",
		},
	}
}

type beneficiary struct {
	CreditAmount         int64  `json:"credit_amount"`
	AccountNumber        string `json:"account_number"`
	AccountName          string `json:"account_name"`
	BankCode             string `json:"bank_code"`
	Narration            string `json:"narration"`
	TransactionReference string `json:"transaction_reference"`
	Sender               sender `json:"sender"`
}

type transferPayload struct {
	TransactionType string `json:"transaction_type"`
	ServicePayload  struct {
		PayoutAmount        int64         `json:"payout_amount"`
		TransactionPIN      int64         `json:"transaction_pin"`
		AccountReference    string        `json:"account_reference"`
		Currency            string        `json:"currency"`
		Country             string        `json:"country"`
		PayoutBeneficiaries []beneficiary `json:"payout_beneficiaries"`
	} `json:"service_payload"`
}

type envelope struct {
	ResponseCode    *int            `json:"response_code"`
	ResponseMessage string          `json:"response_message"`
	ResponseContent json.RawMessage `json:"response_content"`
	Data            json.RawMessage `json:"data"`
}

type transferData struct {
	Status               string `json:"status"`
	TransactionReference string `json:"transaction_reference"`
	TransactionID        string `json:"transaction_id"`
	NIPReference         string `json:"nip_transaction_reference"`
	ResponseMessage      string `json:"response_message"`
}

func (c *Client) Submit(ctx context.Context, request payout.TransferRequest) (payout.TransferResult, error) {
	amount, ok := c.amount(request.AmountKobo)
	if !ok {
		return payout.TransferResult{}, payout.ErrProvider
	}
	payload := transferPayload{TransactionType: "nuban"}
	payload.ServicePayload.PayoutAmount = amount
	payload.ServicePayload.TransactionPIN = c.pin
	payload.ServicePayload.AccountReference = c.reference(request.Reference)
	payload.ServicePayload.Currency = "NGN"
	payload.ServicePayload.Country = "NGA"
	payload.ServicePayload.PayoutBeneficiaries = []beneficiary{{
		CreditAmount:         amount,
		AccountNumber:        request.AccountNumber,
		AccountName:          request.AccountName,
		BankCode:             request.BankCode,
		Narration:            truncate(request.Remark, 100),
		TransactionReference: c.reference(request.Reference),
		Sender:               c.sender,
	}}

	raw, code, err := c.post(ctx, "/payout-receptor/payout", payload)
	if err != nil {
		return payout.TransferResult{}, err
	}
	var data transferData
	_ = json.Unmarshal(raw, &data)
	switch {
	case code == http.StatusOK:
		return classify(data, true), nil
	case code == http.StatusBadRequest || code == http.StatusUnprocessableEntity || code == http.StatusConflict:
		// Rejected before any debit.
		return payout.TransferResult{Final: true, Description: firstNonEmpty(data.Status, data.ResponseMessage, "rejected")}, nil
	case code >= 500 || code == http.StatusUnauthorized || code == http.StatusForbidden:
		return payout.TransferResult{}, payout.ErrProvider
	default:
		return payout.TransferResult{Description: firstNonEmpty(data.Status, data.ResponseMessage)}, nil
	}
}

func (c *Client) Lookup(ctx context.Context, reference string) (payout.TransferResult, error) {
	raw, code, err := c.post(ctx, "/payout-receptor/transaction-status",
		map[string]string{"transaction_reference": c.reference(reference)})
	if err != nil {
		return payout.TransferResult{}, err
	}
	switch {
	case code == http.StatusOK:
		var data transferData
		if json.Unmarshal(raw, &data) != nil {
			return payout.TransferResult{}, payout.ErrProvider
		}
		return classify(data, false), nil
	case code == http.StatusNotFound:
		// The reference was never accepted, so no transfer exists.
		return payout.TransferResult{Final: true, Description: "not found"}, nil
	default:
		return payout.TransferResult{}, payout.ErrProvider
	}
}

func (c *Client) amount(kobo int64) (int64, bool) {
	if c.unit == "naira" {
		if kobo%100 != 0 {
			return 0, false
		}
		return kobo / 100, true
	}
	return kobo, true
}

func classify(data transferData, submitted bool) payout.TransferResult {
	status := strings.ToLower(strings.TrimSpace(data.Status))
	result := payout.TransferResult{
		ProviderTransactionID: firstNonEmpty(data.NIPReference, data.TransactionID),
		Description:           firstNonEmpty(data.Status, data.ResponseMessage),
	}
	switch {
	case strings.Contains(status, "success"), strings.Contains(status, "completed"), strings.Contains(status, "approved"):
		result.Final, result.Success = true, true
	case strings.Contains(status, "reverse"):
		result.Final, result.Reversed = true, true
	case strings.Contains(status, "fail"), strings.Contains(status, "reject"), strings.Contains(status, "declin"):
		result.Final = true
	case submitted && status == "":
		// An empty acknowledgement is not evidence of payment.
		result.Description = "submitted without status"
	}
	return result
}

func (c *Client) reference(reference string) string {
	prefix := strings.ToUpper(strings.TrimSpace(c.sender.Name))
	prefix = strings.Map(func(ch rune) rune {
		if ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' {
			return ch
		}
		return -1
	}, prefix)
	if prefix == "" {
		prefix = "PAYSPLIT"
	}
	return prefix + "_" + reference
}

func (c *Client) post(ctx context.Context, path string, body any) (json.RawMessage, int, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, 0, payout.ErrProvider
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, 0, payout.ErrProvider
	}
	req.Header.Set("Authorization", c.apiKey)
	req.Header.Set("X-TenantID", c.tenantID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, payout.ErrProvider
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(raw) > maxBody {
		return nil, 0, payout.ErrProvider
	}
	var parsed envelope
	if json.Unmarshal(raw, &parsed) != nil {
		return nil, 0, payout.ErrProvider
	}
	content := parsed.ResponseContent
	if len(content) == 0 {
		content = parsed.Data
	}
	return content, resp.StatusCode, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func truncate(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

var _ payout.TransferClient = (*Client)(nil)
