package squad

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/wib3/paysplit/internal/payout"
)

// TransferClient submits and re-queries Squad ledger transfers.
type TransferClient struct {
	client  *http.Client
	baseURL string
	secret  string
}

func NewTransferClient(secret string) *TransferClient {
	return newTransferClient(secret, sandboxURL)
}

func newTransferClient(secret, baseURL string) *TransferClient {
	return &TransferClient{
		client: &http.Client{
			Timeout: 15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		baseURL: baseURL,
		secret:  secret,
	}
}

type transferEnvelope struct {
	Status  int    `json:"status"`
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		TransactionReference    string `json:"transaction_reference"`
		ResponseDescription     string `json:"response_description"`
		ResponseCode            string `json:"response_code"`
		NIPTransactionReference string `json:"nip_transaction_reference"`
	} `json:"data"`
}

func (c *TransferClient) Submit(ctx context.Context, request payout.TransferRequest) (payout.TransferResult, error) {
	body := map[string]any{
		"transaction_reference": request.Reference,
		"amount":                strconv.FormatInt(request.AmountKobo, 10),
		"bank_code":             request.BankCode,
		"account_number":        request.AccountNumber,
		"account_name":          request.AccountName,
		"currency_id":           "NGN",
		"remark":                request.Remark,
	}
	return c.post(ctx, "/payout/transfer", body, false)
}

func (c *TransferClient) Lookup(ctx context.Context, reference string) (payout.TransferResult, error) {
	return c.post(ctx, "/payout/requery", map[string]any{"transaction_reference": reference}, true)
}

func (c *TransferClient) post(ctx context.Context, path string, body any, lookup bool) (payout.TransferResult, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return payout.TransferResult{}, payout.ErrProvider
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return payout.TransferResult{}, payout.ErrProvider
	}
	req.Header.Set("Authorization", "Bearer "+c.secret)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return payout.TransferResult{}, payout.ErrProvider
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(raw) > maxResponseBytes {
		return payout.TransferResult{}, payout.ErrProvider
	}
	var envelope transferEnvelope
	parseErr := json.Unmarshal(raw, &envelope)
	result := payout.TransferResult{}
	if parseErr == nil {
		result.Description = firstNonEmpty(envelope.Message, envelope.Data.ResponseDescription)
		result.ProviderTransactionID = envelope.Data.NIPTransactionReference
	}

	switch resp.StatusCode {
	case http.StatusOK:
		if parseErr != nil || !envelope.Success {
			return result, nil
		}
		if lookup {
			return classifyRequery(envelope, result), nil
		}
		if result.ProviderTransactionID != "" {
			result.Final, result.Success = true, true
		}
		return result, nil
	case http.StatusPreconditionFailed: // 412: reversed by the bank.
		result.Final, result.Reversed = true, true
		return result, nil
	case http.StatusBadRequest: // Rejected before any debit.
		if !lookup {
			result.Final = true
		}
		return result, nil
	case http.StatusNotFound, http.StatusUnprocessableEntity, http.StatusFailedDependency:
		// Not found, unprocessed, or timed out: reconcile, never resubmit.
		return result, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return payout.TransferResult{}, payout.ErrProvider
	default:
		if resp.StatusCode >= 500 {
			return payout.TransferResult{}, payout.ErrProvider
		}
		return result, nil
	}
}

func classifyRequery(envelope transferEnvelope, result payout.TransferResult) payout.TransferResult {
	description := strings.ToLower(envelope.Data.ResponseDescription)
	code := strings.TrimSpace(envelope.Data.ResponseCode)
	switch {
	case code == "000" || strings.Contains(description, "success") ||
		strings.Contains(description, "approved") || strings.Contains(description, "completed"):
		result.Final, result.Success = true, true
	case strings.Contains(description, "fail") || strings.Contains(description, "declin") ||
		strings.Contains(description, "insufficient") || strings.Contains(description, "revers") ||
		strings.Contains(description, "return"):
		result.Final = true
	}
	return result
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

var _ payout.TransferClient = (*TransferClient)(nil)
