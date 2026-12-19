// Package flutterwave adapts Flutterwave's v3 transfer API to the
// payout.TransferClient port. Amounts are naira major units. The test or live
// secret key selects the environment; no separate test host is used.
package flutterwave

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/wib3/paysplit/internal/payout"
)

const (
	baseURL = "https://api.flutterwave.com/v3"
	maxBody = 2 << 20
)

type Client struct {
	http    *http.Client
	baseURL string
	secret  string
}

type Config struct {
	SecretKey string
	// BaseURL overrides the production URL. It exists for tests.
	BaseURL string
}

func NewClient(cfg Config) *Client {
	base := baseURL
	if cfg.BaseURL != "" {
		base = cfg.BaseURL
	}
	return &Client{
		http: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL: base,
		secret:  cfg.SecretKey,
	}
}

type envelope struct {
	Status  string          `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

type transferData struct {
	ID              int64   `json:"id"`
	Reference       string  `json:"reference"`
	Status          string  `json:"status"`
	Amount          float64 `json:"amount"`
	Currency        string  `json:"currency"`
	CompleteMessage string  `json:"complete_message"`
}

func (c *Client) Submit(ctx context.Context, request payout.TransferRequest) (payout.TransferResult, error) {
	body := map[string]any{
		"account_bank":   request.BankCode,
		"account_number": request.AccountNumber,
		"amount":         float64(request.AmountKobo) / 100,
		"narration":      truncate(request.Remark, 100),
		"currency":       "NGN",
		"reference":      request.Reference,
		"debit_currency": "NGN",
	}
	raw, status, err := c.do(ctx, http.MethodPost, "/transfers", body)
	if err != nil {
		return payout.TransferResult{}, err
	}
	var envelope envelope
	parseErr := json.Unmarshal(raw, &envelope)
	if status == http.StatusUnauthorized || status == http.StatusForbidden || status >= 500 {
		return payout.TransferResult{}, payout.ErrProvider
	}
	if status == http.StatusBadRequest || status == http.StatusUnprocessableEntity || status == http.StatusConflict {
		// Rejected before any debit.
		message := ""
		if parseErr == nil {
			message = envelope.Message
		}
		return payout.TransferResult{Final: true, Description: firstNonEmpty(message, "rejected")}, nil
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return payout.TransferResult{}, payout.ErrProvider
	}
	if parseErr != nil || !strings.EqualFold(envelope.Status, "success") {
		return payout.TransferResult{Description: "unconfirmed submission"}, nil
	}
	var data transferData
	if json.Unmarshal(envelope.Data, &data) != nil {
		return payout.TransferResult{Description: "unconfirmed submission"}, nil
	}
	return classify(data), nil
}

func (c *Client) Lookup(ctx context.Context, reference string) (payout.TransferResult, error) {
	path := "/transfers?reference=" + url.QueryEscape(reference)
	raw, status, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return payout.TransferResult{}, err
	}
	if status == http.StatusNotFound {
		// The reference is not known to the provider yet; keep the reserve.
		return payout.TransferResult{Description: "not found"}, nil
	}
	if status != http.StatusOK {
		return payout.TransferResult{}, payout.ErrProvider
	}
	var envelope envelope
	if json.Unmarshal(raw, &envelope) != nil || !strings.EqualFold(envelope.Status, "success") {
		return payout.TransferResult{}, payout.ErrProvider
	}
	data, err := decodeTransfers(envelope.Data)
	if err != nil {
		return payout.TransferResult{}, payout.ErrProvider
	}
	for _, item := range data {
		if item.Reference == reference {
			return classify(item), nil
		}
	}
	return payout.TransferResult{Description: "not found"}, nil
}

// decodeTransfers accepts either a single transfer object or a list.
func decodeTransfers(raw json.RawMessage) ([]transferData, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var list []transferData
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var item transferData
	if err := json.Unmarshal(trimmed, &item); err != nil {
		return nil, err
	}
	return []transferData{item}, nil
}

func classify(data transferData) payout.TransferResult {
	status := strings.ToUpper(strings.TrimSpace(data.Status))
	result := payout.TransferResult{
		Description: firstNonEmpty(data.Status, data.CompleteMessage),
	}
	if data.ID > 0 {
		result.ProviderTransactionID = strconv.FormatInt(data.ID, 10)
	}
	switch status {
	case "SUCCESSFUL", "SUCCESS":
		result.Final, result.Success = true, true
	case "FAILED", "FAILURE":
		result.Final = true
	case "REVERSED", "REVERSAL":
		result.Final, result.Reversed = true, true
	case "NEW", "PENDING", "PROCESSING", "QUEUED":
		// Still open.
	}
	return result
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
	req.Header.Set("Authorization", "Bearer "+c.secret)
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
	return raw, resp.StatusCode, nil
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
