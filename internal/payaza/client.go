// Package payaza adapts Payaza's payout API to the payout.TransferClient port.
// The contract follows the published guides: a fixed /live base URL, HTTP Basic
// style "Payaza <base64 public key>" authorization, an X-TenantID of test or
// live, naira major-unit amounts, GET status queries, and the documented status
// vocabulary (NIP_SUCCESS, NIP_PENDING, NIP_FAILURE, TRANSACTION_INITIATED,
// ESCROW_SUCCESS).
package payaza

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/wib3/paysplit/internal/payout"
)

const (
	baseURL = "https://api.payaza.africa/live"
	maxBody = 2 << 20
)

// Client submits and re-queries NUBAN payouts.
type Client struct {
	http             *http.Client
	baseURL          string
	authorization    string
	tenant           string
	accountReference string
	pin              int64
	sender           sender
}

type Config struct {
	PublicKey        string
	TenantID         string
	AuthScheme       string
	AccountReference string
	PIN              int64
	Environment      string
	Sender           Sender
	// BaseURL overrides the fixed production URL. It exists for tests.
	BaseURL string
}

type Sender struct {
	Name    string
	Phone   string
	Address string
}

type sender struct {
	Name    string `json:"sender_name"`
	ID      string `json:"sender_id"`
	Phone   string `json:"sender_phone_number"`
	Address string `json:"sender_address"`
}

func NewClient(cfg Config) *Client {
	base := baseURL
	if cfg.BaseURL != "" {
		base = cfg.BaseURL
	}
	tenant := strings.TrimSpace(cfg.TenantID)
	if tenant == "" {
		tenant = "live"
		if strings.EqualFold(cfg.Environment, "sandbox") {
			tenant = "test"
		}
	}
	authorization := cfg.PublicKey
	if strings.EqualFold(cfg.AuthScheme, "payaza") {
		authorization = "Payaza " + base64.StdEncoding.EncodeToString([]byte(cfg.PublicKey))
	}
	return &Client{
		http: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL:          base,
		authorization:    authorization,
		tenant:           tenant,
		accountReference: cfg.AccountReference,
		pin:              cfg.PIN,
		sender:           sender{Name: cfg.Sender.Name, ID: "", Phone: cfg.Sender.Phone, Address: cfg.Sender.Address},
	}
}

type beneficiary struct {
	CreditAmount         float64 `json:"credit_amount"`
	AccountNumber        string  `json:"account_number"`
	AccountName          string  `json:"account_name"`
	BankCode             string  `json:"bank_code"`
	Narration            string  `json:"narration"`
	TransactionReference string  `json:"transaction_reference"`
	Sender               sender  `json:"sender"`
}

type transferPayload struct {
	TransactionType string `json:"transaction_type"`
	ServicePayload  struct {
		PayoutAmount        float64       `json:"payout_amount"`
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

// transferData carries both response shapes: the submit call returns
// snake_case fields inside response_content, while the status query returns
// camelCase fields inside data.
type transferData struct {
	TransactionStatus      string `json:"transactionStatus"`
	TransactionStatusSnake string `json:"transaction_status"`
	ResponseStatus         string `json:"responseStatus"`
	ResponseStatusSnake    string `json:"response_status"`
	ResponseMessage        string `json:"responseMessage"`
	ResponseDescription    string `json:"response_description"`
	ResponseCode           string `json:"responseCode"`
	RespCode               string `json:"resp_code"`
	SessionID              string `json:"sessionId"`
	NIPReference           string `json:"nip_transaction_reference"`
	TransactionID          string `json:"transaction_id"`
}

func (c *Client) Submit(ctx context.Context, request payout.TransferRequest) (payout.TransferResult, error) {
	// Payaza amounts are naira major units, not kobo.
	amount := float64(request.AmountKobo) / 100
	reference := c.reference(request.Reference)
	payload := transferPayload{TransactionType: "nuban"}
	payload.ServicePayload.PayoutAmount = amount
	payload.ServicePayload.TransactionPIN = c.pin
	payload.ServicePayload.AccountReference = c.accountReference
	payload.ServicePayload.Currency = "NGN"
	payload.ServicePayload.Country = "NGA"
	payload.ServicePayload.PayoutBeneficiaries = []beneficiary{{
		CreditAmount:         amount,
		AccountNumber:        request.AccountNumber,
		AccountName:          request.AccountName,
		BankCode:             request.BankCode,
		Narration:            truncate(request.Remark, 100),
		TransactionReference: reference,
		Sender:               c.sender,
	}}

	raw, code, err := c.do(ctx, http.MethodPost, "/payout-receptor/payout", payload)
	if err != nil {
		return payout.TransferResult{}, err
	}
	var data transferData
	_ = json.Unmarshal(raw, &data)
	switch {
	case code == http.StatusOK:
		return classify(data), nil
	case code == http.StatusBadRequest || code == http.StatusUnprocessableEntity || code == http.StatusConflict:
		// Rejected before any debit.
		return payout.TransferResult{Final: true, Description: firstNonEmpty(data.ResponseStatus, data.ResponseMessage, "rejected")}, nil
	case code >= 500 || code == http.StatusUnauthorized || code == http.StatusForbidden:
		return payout.TransferResult{}, payout.ErrProvider
	default:
		return payout.TransferResult{Description: firstNonEmpty(data.ResponseStatus, data.ResponseMessage)}, nil
	}
}

func (c *Client) Lookup(ctx context.Context, reference string) (payout.TransferResult, error) {
	path := "/payaza-account/api/v1/mainaccounts/merchant/transaction/" + url.PathEscape(c.reference(reference))
	raw, code, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return payout.TransferResult{}, err
	}
	switch {
	case code == http.StatusOK:
		var data transferData
		if json.Unmarshal(raw, &data) != nil {
			return payout.TransferResult{}, payout.ErrProvider
		}
		return classify(data), nil
	case code == http.StatusNotFound:
		// The reference was never accepted, so no transfer exists.
		return payout.TransferResult{Final: true, Description: "not found"}, nil
	default:
		return payout.TransferResult{}, payout.ErrProvider
	}
}

// classify maps Payaza's status vocabulary onto a conservative outcome.
// ESCROW_SUCCESS means the amount was deducted and is still processing, so it
// stays pending: it can still be reversed by the bank.
func classify(data transferData) payout.TransferResult {
	status := strings.ToUpper(firstNonEmpty(
		data.TransactionStatus, data.TransactionStatusSnake,
		data.ResponseStatus, data.ResponseStatusSnake))
	message := firstNonEmpty(data.ResponseMessage, data.ResponseDescription)
	code := firstNonEmpty(data.ResponseCode, data.RespCode)
	result := payout.TransferResult{
		ProviderTransactionID: firstNonEmpty(data.SessionID, data.NIPReference, data.TransactionID),
		Description:           firstNonEmpty(status, message),
	}
	switch {
	case strings.Contains(status, "REVERS"):
		result.Final, result.Reversed = true, true
	case strings.Contains(status, "FAIL"):
		result.Final = true
	case status == "NIP_SUCCESS" || status == "SUCCESS" || status == "SUCCESSFUL":
		result.Final, result.Success = true, true
	case strings.Contains(status, "ESCROW"), strings.Contains(status, "INITIATED"),
		strings.Contains(status, "PENDING"), strings.Contains(status, "PROCESSING"):
		// Deducted or queued but not final; keep the reservation.
	case status == "" && code == "00" && strings.Contains(strings.ToLower(message), "success"):
		result.Final, result.Success = true, true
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

func (c *Client) do(ctx context.Context, method, path string, body any) (json.RawMessage, int, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, 0, payout.ErrProvider
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, 0, payout.ErrProvider
	}
	req.Header.Set("Authorization", c.authorization)
	req.Header.Set("X-TenantID", c.tenant)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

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
