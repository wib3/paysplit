package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/wib3/paysplit/internal/destinations"
	"github.com/wib3/paysplit/internal/payout"
	"github.com/wib3/paysplit/internal/salary"
	"github.com/wib3/paysplit/internal/squad"
)

const maxProductBodyBytes = 16 << 10

// KYCStatusReader is the eligibility view of the verification store.
type KYCStatusReader interface {
	Status(context.Context, string, string) (string, error)
	IsApproved(context.Context, string, string) (bool, error)
}

// DestinationStore is the configuration surface for Wallets, Beneficiaries and
// split rules.
type DestinationStore interface {
	CreateWallet(context.Context, *destinations.Wallet) error
	ListWallets(context.Context, string) ([]destinations.Wallet, error)
	GetWallet(context.Context, string, string) (destinations.Wallet, error)
	UpdateWallet(context.Context, string, string, destinations.WalletPatch) (destinations.Wallet, error)
	DeleteWallet(context.Context, string, string) error

	CreateBeneficiary(context.Context, *destinations.Beneficiary) error
	ListBeneficiaries(context.Context, string) ([]destinations.Beneficiary, error)
	GetBeneficiary(context.Context, string, string) (destinations.Beneficiary, error)
	UpdateBeneficiary(context.Context, string, string, destinations.BeneficiaryPatch) (destinations.Beneficiary, error)
	DeleteBeneficiary(context.Context, string, string) error

	CreateRule(context.Context, *destinations.Rule) error
	ListRules(context.Context, string, bool) ([]destinations.Rule, error)
	GetRule(context.Context, string, string) (destinations.Rule, error)
	UpdateRule(context.Context, string, string, destinations.RulePatch) (destinations.Rule, error)
	DeleteRule(context.Context, string, string) error
}

// SalaryEngine executes splits and reads their results.
type SalaryEngine interface {
	ProcessConfirmedSalary(context.Context, salary.Receipt, salary.Trigger, []salary.Rule) (salary.ReceiptResult, error)
	ResolvePayout(context.Context, int64, salary.PayoutOutcome) (salary.AllocationStatus, error)
	UnclaimedReceipt(context.Context, salary.Environment, string) (*salary.Receipt, bool, error)
	ExecutionForReference(context.Context, salary.Environment, string, string) (*salary.ExecutionRecord, bool, error)
	ReceiptByReference(context.Context, salary.Environment, string, string) (*salary.Receipt, bool, error)
	ListExecutions(context.Context, string, int) ([]salary.ExecutionRecord, error)
	GetExecution(context.Context, string, int64) (*salary.ExecutionRecord, error)
	Balances(context.Context, salary.Environment, string) (salary.Balances, error)
	RecentTransactions(context.Context, salary.Environment, string, int) ([]salary.Transaction, error)
}

// PayoutEngine submits and reconciles beneficiary transfers.
type PayoutEngine interface {
	Submit(context.Context, int64) (*payout.Attempt, error)
	Reconcile(context.Context, int64) (*payout.Attempt, error)
	Get(context.Context, int64) (*payout.Attempt, error)
}

// ProductOptions wires the customer API. The operator token gates the sandbox
// pay-in simulation used by the assessment.
type ProductOptions struct {
	Verifier      AccessTokenVerifier
	KYC           KYCStatusReader
	Destinations  DestinationStore
	Salary        SalaryEngine
	Payout        PayoutEngine
	Environment   string
	SquadPayIn    SquadPayInChecker
	OperatorToken string
}

func (o ProductOptions) ready() bool {
	return o.KYC != nil && o.Destinations != nil && o.Salary != nil
}

type productHandlers struct {
	options ProductOptions
	logger  *slog.Logger
}

func newProductHandlers(options ProductOptions, logger *slog.Logger) *productHandlers {
	return &productHandlers{options: options, logger: logger}
}

func (h *productHandlers) env() salary.Environment {
	return salary.Environment(h.options.Environment)
}

// approved attaches the verified user and requires approved KYC.
func (h *productHandlers) approved(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := requestID(r.Context())
	uid := userID(r.Context())
	approved, err := h.options.KYC.IsApproved(r.Context(), h.options.Environment, uid)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "KYC eligibility check failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not check verification status", id)
		return "", false
	}
	if !approved {
		writeError(w, http.StatusForbidden, "KYC_REQUIRED",
			"identity verification must be approved before financial actions", id)
		return "", false
	}
	return uid, true
}

func (h *productHandlers) kycStatus(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	status, err := h.options.KYC.Status(r.Context(), h.options.Environment, userID(r.Context()))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "KYC status read failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read verification status", id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":      status,
		"environment": h.options.Environment,
	})
}

// --- Wallets ---

type walletResponse struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Category    string    `json:"category"`
	TargetKobo  *string   `json:"target_kobo"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type walletInput struct {
	Name        string  `json:"name"`
	Category    string  `json:"category"`
	TargetKobo  *string `json:"target_kobo"`
	Description string  `json:"description"`
}

func (h *productHandlers) createWallet(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	var input walletInput
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	target, err := parseKoboInput(input.TargetKobo)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "target_kobo must be a positive integer string", id)
		return
	}
	wallet := destinations.Wallet{
		UserID:      userID(r.Context()),
		Name:        input.Name,
		Category:    input.Category,
		TargetKobo:  target,
		Description: input.Description,
	}
	if err := h.options.Destinations.CreateWallet(r.Context(), &wallet); err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusCreated, toWalletResponse(wallet))
}

func (h *productHandlers) listWallets(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	wallets, err := h.options.Destinations.ListWallets(r.Context(), userID(r.Context()))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "Wallet listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not list Wallets", id)
		return
	}
	response := make([]walletResponse, 0, len(wallets))
	for _, wallet := range wallets {
		response = append(response, toWalletResponse(wallet))
	}
	writeJSON(w, http.StatusOK, map[string]any{"wallets": response})
}

func (h *productHandlers) getWallet(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	wallet, err := h.options.Destinations.GetWallet(r.Context(), userID(r.Context()), chi.URLParam(r, "walletID"))
	if err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, toWalletResponse(wallet))
}

func (h *productHandlers) updateWallet(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	var input struct {
		Name        *string `json:"name"`
		Category    *string `json:"category"`
		TargetKobo  *string `json:"target_kobo"`
		Description *string `json:"description"`
	}
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	var target *int64
	if input.TargetKobo != nil {
		parsed, err := parseKoboInput(input.TargetKobo)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BODY", "target_kobo must be an integer string", id)
			return
		}
		target = parsed
	}
	wallet, err := h.options.Destinations.UpdateWallet(r.Context(), userID(r.Context()), chi.URLParam(r, "walletID"), destinations.WalletPatch{
		Name: input.Name, Category: input.Category, TargetKobo: target, Description: input.Description,
	})
	if err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, toWalletResponse(wallet))
}

func (h *productHandlers) deleteWallet(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if err := h.options.Destinations.DeleteWallet(r.Context(), userID(r.Context()), chi.URLParam(r, "walletID")); err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Beneficiaries ---

type beneficiaryResponse struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Category      string    `json:"category"`
	BankName      string    `json:"bank_name"`
	BankCode      string    `json:"bank_code"`
	AccountNumber string    `json:"account_number"`
	AccountName   string    `json:"account_name"`
	Narration     string    `json:"narration"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type beneficiaryInput struct {
	Name          string `json:"name"`
	Category      string `json:"category"`
	BankName      string `json:"bank_name"`
	BankCode      string `json:"bank_code"`
	AccountNumber string `json:"account_number"`
	AccountName   string `json:"account_name"`
	Narration     string `json:"narration"`
}

func (h *productHandlers) createBeneficiary(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	var input beneficiaryInput
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	beneficiary := destinations.Beneficiary{
		UserID:        userID(r.Context()),
		Name:          input.Name,
		Category:      input.Category,
		BankName:      input.BankName,
		BankCode:      input.BankCode,
		AccountNumber: input.AccountNumber,
		AccountName:   input.AccountName,
		Narration:     input.Narration,
	}
	if err := h.options.Destinations.CreateBeneficiary(r.Context(), &beneficiary); err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusCreated, toBeneficiaryResponse(beneficiary))
}

func (h *productHandlers) listBeneficiaries(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	beneficiaries, err := h.options.Destinations.ListBeneficiaries(r.Context(), userID(r.Context()))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "Beneficiary listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not list Beneficiaries", id)
		return
	}
	response := make([]beneficiaryResponse, 0, len(beneficiaries))
	for _, beneficiary := range beneficiaries {
		response = append(response, toBeneficiaryResponse(beneficiary))
	}
	writeJSON(w, http.StatusOK, map[string]any{"beneficiaries": response})
}

func (h *productHandlers) getBeneficiary(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	beneficiary, err := h.options.Destinations.GetBeneficiary(r.Context(), userID(r.Context()), chi.URLParam(r, "beneficiaryID"))
	if err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, toBeneficiaryResponse(beneficiary))
}

func (h *productHandlers) updateBeneficiary(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	var input struct {
		Name          *string `json:"name"`
		Category      *string `json:"category"`
		BankName      *string `json:"bank_name"`
		BankCode      *string `json:"bank_code"`
		AccountNumber *string `json:"account_number"`
		AccountName   *string `json:"account_name"`
		Narration     *string `json:"narration"`
	}
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	beneficiary, err := h.options.Destinations.UpdateBeneficiary(r.Context(), userID(r.Context()), chi.URLParam(r, "beneficiaryID"), destinations.BeneficiaryPatch{
		Name: input.Name, Category: input.Category, BankName: input.BankName, BankCode: input.BankCode,
		AccountNumber: input.AccountNumber, AccountName: input.AccountName, Narration: input.Narration,
	})
	if err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, toBeneficiaryResponse(beneficiary))
}

func (h *productHandlers) deleteBeneficiary(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if err := h.options.Destinations.DeleteBeneficiary(r.Context(), userID(r.Context()), chi.URLParam(r, "beneficiaryID")); err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Split rules ---

type ruleResponse struct {
	ID              string    `json:"id"`
	DestinationKind string    `json:"destination_kind"`
	DestinationID   string    `json:"destination_id"`
	Priority        int       `json:"priority"`
	FixedKobo       string    `json:"fixed_kobo"`
	BasisPoints     int64     `json:"basis_points"`
	Active          bool      `json:"active"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type ruleInput struct {
	DestinationKind string  `json:"destination_kind"`
	DestinationID   string  `json:"destination_id"`
	Priority        int     `json:"priority"`
	FixedKobo       *string `json:"fixed_kobo"`
	BasisPoints     *int64  `json:"basis_points"`
	Active          *bool   `json:"active"`
}

func (h *productHandlers) createRule(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	var input ruleInput
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	fixed, err := parseKoboInput(input.FixedKobo)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_BODY", "fixed_kobo must be a nonnegative integer string", id)
		return
	}
	rule := destinations.Rule{
		UserID:          userID(r.Context()),
		DestinationKind: input.DestinationKind,
		DestinationID:   input.DestinationID,
		Priority:        input.Priority,
		Active:          true,
	}
	if fixed != nil {
		rule.FixedKobo = *fixed
	}
	if input.BasisPoints != nil {
		rule.BasisPoints = *input.BasisPoints
	}
	if input.Active != nil {
		rule.Active = *input.Active
	}
	if err := h.options.Destinations.CreateRule(r.Context(), &rule); err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusCreated, toRuleResponse(rule))
}

func (h *productHandlers) listRules(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	activeOnly := r.URL.Query().Get("active") == "true"
	rules, err := h.options.Destinations.ListRules(r.Context(), userID(r.Context()), activeOnly)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "split rule listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not list split rules", id)
		return
	}
	response := make([]ruleResponse, 0, len(rules))
	for _, rule := range rules {
		response = append(response, toRuleResponse(rule))
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": response})
}

func (h *productHandlers) getRule(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	rule, err := h.options.Destinations.GetRule(r.Context(), userID(r.Context()), chi.URLParam(r, "ruleID"))
	if err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, toRuleResponse(rule))
}

func (h *productHandlers) updateRule(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	var input struct {
		Priority    *int    `json:"priority"`
		FixedKobo   *string `json:"fixed_kobo"`
		BasisPoints *int64  `json:"basis_points"`
		Active      *bool   `json:"active"`
	}
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	patch := destinations.RulePatch{Priority: input.Priority, BasisPoints: input.BasisPoints, Active: input.Active}
	if input.FixedKobo != nil {
		fixed, err := parseKoboInput(input.FixedKobo)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_BODY", "fixed_kobo must be a nonnegative integer string", id)
			return
		}
		patch.FixedKobo = fixed
	}
	rule, err := h.options.Destinations.UpdateRule(r.Context(), userID(r.Context()), chi.URLParam(r, "ruleID"), patch)
	if err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	writeJSON(w, http.StatusOK, toRuleResponse(rule))
}

func (h *productHandlers) deleteRule(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if err := h.options.Destinations.DeleteRule(r.Context(), userID(r.Context()), chi.URLParam(r, "ruleID")); err != nil {
		h.writeDestinationError(w, id, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// --- Balances, executions, transactions ---

func (h *productHandlers) balances(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	balances, err := h.options.Salary.Balances(r.Context(), h.env(), userID(r.Context()))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "balance read failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read balances", id)
		return
	}
	wallets, err := h.options.Destinations.ListWallets(r.Context(), userID(r.Context()))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "Wallet listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read balances", id)
		return
	}
	balanceByID := make(map[string]int64, len(balances.Wallets))
	for _, wallet := range balances.Wallets {
		balanceByID[wallet.WalletID] = wallet.BalanceKobo
	}
	response := make([]map[string]string, 0, len(wallets))
	for _, wallet := range wallets {
		response = append(response, map[string]string{
			"wallet_id":    wallet.ID,
			"name":         wallet.Name,
			"balance_kobo": kobo(balanceByID[wallet.ID]),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"currency":              "NGN",
		"salary_available_kobo": kobo(balances.SalaryAvailableKobo),
		"payout_reserved_kobo":  kobo(balances.PayoutReservedKobo),
		"wallets":               response,
	})
}

func (h *productHandlers) listExecutions(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	records, err := h.options.Salary.ListExecutions(r.Context(), userID(r.Context()),
		parseLimit(r.URL.Query().Get("limit"), 50))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "split execution listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not list split executions", id)
		return
	}
	response := make([]executionResponse, 0, len(records))
	for _, record := range records {
		response = append(response, toExecutionResponse(record))
	}
	writeJSON(w, http.StatusOK, map[string]any{"executions": response})
}

func (h *productHandlers) getExecution(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	receiptID, err := strconv.ParseInt(chi.URLParam(r, "receiptID"), 10, 64)
	if err != nil || receiptID <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_PATH", "a numeric execution ID is required", id)
		return
	}
	record, err := h.options.Salary.GetExecution(r.Context(), userID(r.Context()), receiptID)
	if errors.Is(err, salary.ErrExecutionNotFound) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "split execution not found", id)
		return
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "split execution read failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read the split execution", id)
		return
	}
	writeJSON(w, http.StatusOK, toExecutionResponse(*record))
}

func (h *productHandlers) transactions(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	items, err := h.options.Salary.RecentTransactions(r.Context(), h.env(), userID(r.Context()),
		parseLimit(r.URL.Query().Get("limit"), 50))
	if err != nil {
		h.logger.ErrorContext(r.Context(), "transaction listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not list transactions", id)
		return
	}
	response := make([]map[string]any, 0, len(items))
	for _, item := range items {
		response = append(response, map[string]any{
			"id":          item.JournalID,
			"type":        item.Phase,
			"amount_kobo": kobo(item.AmountKobo),
			"currency":    item.Currency,
			"posted_at":   item.PostedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": response})
}

// runNow executes the caller's active rules against the oldest confirmed but
// unclaimed salary receipt. The execution claim prevents a duplicate run.
func (h *productHandlers) runNow(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	uid, ok := h.approved(w, r)
	if !ok {
		return
	}
	receipt, found, err := h.options.Salary.UnclaimedReceipt(r.Context(), h.env(), uid)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "claimable receipt read failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not read eligible salary", id)
		return
	}
	if !found {
		writeError(w, http.StatusConflict, "NO_ELIGIBLE_FUNDS",
			"no confirmed, unallocated salary is available to split", id)
		return
	}
	rules, err := h.options.Destinations.ListRules(r.Context(), uid, true)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "split rule listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not load split rules", id)
		return
	}
	if len(rules) == 0 {
		writeError(w, http.StatusConflict, "NO_ACTIVE_RULES",
			"activate a split rule before running a split", id)
		return
	}
	result, err := h.options.Salary.ProcessConfirmedSalary(r.Context(), *receipt, salary.Manual, toSalaryRules(rules))
	if err != nil {
		if errors.Is(err, salary.ErrReceiptConflict) {
			writeError(w, http.StatusConflict, "RECEIPT_CONFLICT",
				"the salary receipt does not match its stored confirmation", id)
			return
		}
		h.logger.ErrorContext(r.Context(), "manual split execution failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not run the split", id)
		return
	}
	if result.Execution == nil && result.DeferredReason == salary.CycleAlreadyClaimed {
		writeError(w, http.StatusConflict, "CYCLE_ALREADY_CLAIMED",
			"this salary cycle has already been split", id)
		return
	}
	response := h.receiptResult(r, uid, result, salary.Manual)
	h.disburse(r.Context(), &response)
	writeJSON(w, http.StatusCreated, response)
}

// createPayIn verifies a Squad sandbox credit and feeds it to the same split
// engine used for automatic salary processing. The operator must bind the
// pay-in to a verified PaySplit user.
func (h *productHandlers) createPayIn(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if !matchesPayInToken(r.Header.Get("Authorization"), h.options.OperatorToken) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "operator authorization required", id)
		return
	}
	var input struct {
		UserID    string `json:"user_id"`
		Reference string `json:"reference"`
	}
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	input.UserID = strings.TrimSpace(input.UserID)
	input.Reference = strings.TrimSpace(input.Reference)
	if input.UserID == "" || len(input.UserID) > 256 {
		writeError(w, http.StatusBadRequest, "INVALID_USER", "a valid user_id is required", id)
		return
	}
	if !validReference(input.Reference) {
		writeError(w, http.StatusBadRequest, "INVALID_REFERENCE", "a valid transaction reference is required", id)
		return
	}
	if _, ok := h.approvedUser(w, r, input.UserID); !ok {
		return
	}

	// Replays of the same provider reference must not create a second receipt.
	if existing, found, err := h.options.Salary.ExecutionForReference(r.Context(), h.env(), "squad", input.Reference); err != nil {
		h.logger.ErrorContext(r.Context(), "pay-in replay lookup failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not process the pay-in", id)
		return
	} else if found {
		writeJSON(w, http.StatusOK, map[string]any{
			"replayed":  true,
			"execution": toExecutionResponse(*existing),
		})
		return
	} else if _, found, err := h.options.Salary.ReceiptByReference(r.Context(), h.env(), "squad", input.Reference); err != nil {
		h.logger.ErrorContext(r.Context(), "pay-in receipt lookup failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not process the pay-in", id)
		return
	} else if found {
		writeError(w, http.StatusConflict, "PAY_IN_ALREADY_RECORDED",
			"the pay-in was already recorded; run the split separately", id)
		return
	}

	check, err := h.options.SquadPayIn.CheckPayIn(r.Context(), input.Reference)
	switch {
	case errors.Is(err, squad.ErrPayInNotFound):
		writeError(w, http.StatusNotFound, "PAY_IN_NOT_FOUND",
			"pay-in not found for the configured sandbox customer", id)
		return
	case errors.Is(err, squad.ErrCreditUnverified):
		writeError(w, http.StatusConflict, "CREDIT_UNVERIFIED",
			"the reference does not identify an eligible confirmed NGN credit", id)
		return
	case err != nil:
		h.logger.WarnContext(r.Context(), "Squad pay-in lookup failed", "request_id", id)
		writeError(w, http.StatusBadGateway, "SQUAD_UNAVAILABLE",
			"could not verify the pay-in with Squad", id)
		return
	}

	rules, err := h.options.Destinations.ListRules(r.Context(), input.UserID, true)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "split rule listing failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not load split rules", id)
		return
	}
	if check.PayoutFundingStatus == "insufficient_ledger_balance" {
		writeError(w, http.StatusConflict, "INSUFFICIENT_PROVIDER_BALANCE",
			"the Squad merchant ledger balance cannot fund this receipt", id)
		return
	}
	receipt := salary.Receipt{
		Provider:    "squad",
		Environment: h.env(),
		Reference:   input.Reference,
		UserID:      input.UserID,
		Currency:    "NGN",
		AmountKobo:  check.NetKobo,
		ConfirmedAt: time.Now().UTC(),
	}
	result, err := h.options.Salary.ProcessConfirmedSalary(r.Context(), receipt, salary.Automatic, toSalaryRules(rules))
	if err != nil {
		if errors.Is(err, salary.ErrReceiptConflict) {
			writeError(w, http.StatusConflict, "RECEIPT_CONFLICT",
				"the salary receipt does not match its stored confirmation", id)
			return
		}
		h.logger.ErrorContext(r.Context(), "automatic split execution failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not process the pay-in", id)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		receiptResultResponse
		PayIn squad.PayInCheck `json:"pay_in"`
	}{h.disbursed(r, input.UserID, result, salary.Automatic), check})
}

// submitPayout sends the stored reservation to the payout provider. Repeating
// the call reconciles instead of submitting a second transfer.
func (h *productHandlers) submitPayout(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if !matchesPayInToken(r.Header.Get("Authorization"), h.options.OperatorToken) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "operator authorization required", id)
		return
	}
	allocationID, ok := allocationIDFromPath(w, r, id)
	if !ok {
		return
	}
	attempt, err := h.options.Payout.Submit(r.Context(), allocationID)
	h.writePayoutResult(w, id, attempt, err)
}

// reconcilePayout asks the provider for the stored reference's final status.
func (h *productHandlers) reconcilePayout(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if !matchesPayInToken(r.Header.Get("Authorization"), h.options.OperatorToken) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "operator authorization required", id)
		return
	}
	allocationID, ok := allocationIDFromPath(w, r, id)
	if !ok {
		return
	}
	attempt, err := h.options.Payout.Reconcile(r.Context(), allocationID)
	h.writePayoutResult(w, id, attempt, err)
}

func (h *productHandlers) getPayout(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if !matchesPayInToken(r.Header.Get("Authorization"), h.options.OperatorToken) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "operator authorization required", id)
		return
	}
	allocationID, ok := allocationIDFromPath(w, r, id)
	if !ok {
		return
	}
	attempt, err := h.options.Payout.Get(r.Context(), allocationID)
	h.writePayoutResult(w, id, attempt, err)
}

func (h *productHandlers) writePayoutResult(w http.ResponseWriter, id string, attempt *payout.Attempt, err error) {
	switch {
	case errors.Is(err, payout.ErrNotEligible):
		writeError(w, http.StatusConflict, "PAYOUT_NOT_ELIGIBLE",
			"the allocation is not an open beneficiary reservation", id)
	case errors.Is(err, payout.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "payout attempt not found", id)
	case errors.Is(err, payout.ErrProvider):
		writeError(w, http.StatusBadGateway, "PROVIDER_UNAVAILABLE",
			"the payout provider could not be reached", id)
	case err != nil:
		h.logger.ErrorContext(context.Background(), "payout request failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not process the payout", id)
	case attempt == nil:
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not process the payout", id)
	default:
		writeJSON(w, http.StatusOK, toPayoutResponse(*attempt))
	}
}

func allocationIDFromPath(w http.ResponseWriter, r *http.Request, id string) (int64, bool) {
	allocationID, err := strconv.ParseInt(chi.URLParam(r, "allocationID"), 10, 64)
	if err != nil || allocationID <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_PATH", "a numeric allocation ID is required", id)
		return 0, false
	}
	return allocationID, true
}

type payoutResponse struct {
	AllocationID          int64     `json:"allocation_id"`
	Provider              string    `json:"provider"`
	Reference             string    `json:"reference"`
	Status                string    `json:"status"`
	ProviderStatus        string    `json:"provider_status,omitempty"`
	ProviderTransactionID string    `json:"provider_transaction_id,omitempty"`
	AmountKobo            string    `json:"amount_kobo"`
	Currency              string    `json:"currency"`
	Attemps               int       `json:"attempts"`
	Recipient             string    `json:"recipient"`
	BankCode              string    `json:"bank_code"`
	AccountNumber         string    `json:"account_number"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

func toPayoutResponse(attempt payout.Attempt) payoutResponse {
	return payoutResponse{
		AllocationID: attempt.AllocationID, Provider: attempt.Provider, Reference: attempt.Reference,
		Status: string(attempt.Status), ProviderStatus: attempt.ProviderStatus,
		ProviderTransactionID: attempt.ProviderTransactionID,
		AmountKobo:            kobo(attempt.AmountKobo), Currency: attempt.Currency,
		Attemps: attempt.Attempts, Recipient: attempt.RecipientName,
		BankCode: attempt.BankCode, AccountNumber: maskAccount(attempt.AccountNumber),
		CreatedAt: attempt.CreatedAt, UpdatedAt: attempt.UpdatedAt,
	}
}

// resolvePayout records an operator-reconciled final provider outcome for a
// reserved beneficiary transfer.
func (h *productHandlers) resolvePayout(w http.ResponseWriter, r *http.Request) {
	id := requestID(r.Context())
	if !matchesPayInToken(r.Header.Get("Authorization"), h.options.OperatorToken) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "operator authorization required", id)
		return
	}
	allocationID, err := strconv.ParseInt(chi.URLParam(r, "allocationID"), 10, 64)
	if err != nil || allocationID <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_PATH", "a numeric allocation ID is required", id)
		return
	}
	var input struct {
		Outcome string `json:"outcome"`
	}
	if err := decodeProductBody(w, r, &input); err != nil {
		writeProductBodyError(w, id, err)
		return
	}
	var outcome salary.PayoutOutcome
	switch input.Outcome {
	case string(salary.Paid):
		outcome = salary.Paid
	case string(salary.FailedFundsAvailable):
		outcome = salary.FailedFundsAvailable
	default:
		writeError(w, http.StatusBadRequest, "INVALID_OUTCOME",
			"outcome must be paid or failed_funds_available", id)
		return
	}
	status, err := h.options.Salary.ResolvePayout(r.Context(), allocationID, outcome)
	switch {
	case errors.Is(err, salary.ErrPayoutNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "payout reservation not found", id)
		return
	case errors.Is(err, salary.ErrPayoutFinalized):
		writeError(w, http.StatusConflict, "PAYOUT_FINALIZED",
			"the payout already has a different final outcome", id)
		return
	case err != nil:
		h.logger.ErrorContext(r.Context(), "payout resolution failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not resolve the payout", id)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"allocation_id": allocationID,
		"status":        status,
	})
}

// approvedUser applies the same KYC gate to an operator-selected user.
func (h *productHandlers) approvedUser(w http.ResponseWriter, r *http.Request, target string) (string, bool) {
	id := requestID(r.Context())
	approved, err := h.options.KYC.IsApproved(r.Context(), h.options.Environment, target)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "KYC eligibility check failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not check verification status", id)
		return "", false
	}
	if !approved {
		writeError(w, http.StatusConflict, "KYC_REQUIRED",
			"the selected user must have approved identity verification", id)
		return "", false
	}
	return target, true
}

func (h *productHandlers) receiptResult(r *http.Request, uid string, result salary.ReceiptResult, trigger salary.Trigger) receiptResultResponse {
	response := receiptResultResponse{
		ReceiptID: result.ReceiptID,
		Cycle:     result.Cycle,
		Trigger:   string(trigger),
	}
	if result.DeferredReason != "" {
		response.DeferredReason = string(result.DeferredReason)
	}
	if result.Execution == nil {
		return response
	}
	if record, err := h.options.Salary.GetExecution(r.Context(), uid, result.ReceiptID); err == nil {
		execution := toExecutionResponse(*record)
		response.Execution = &execution
		return response
	}
	execution := executionResponse{
		ReceiptID:     result.ReceiptID,
		Cycle:         result.Cycle,
		Trigger:       string(result.Execution.Trigger),
		RemainderKobo: kobo(result.Execution.RemainderKobo),
		Allocations:   toAllocationResponses(result.Execution.Allocations),
	}
	response.Execution = &execution
	return response
}

// disburse submits each reserved beneficiary allocation to the payout provider.
// A provider failure leaves the reservation open; the split itself is final.
func (h *productHandlers) disburse(ctx context.Context, response *receiptResultResponse) {
	if h.options.Payout == nil || response.Execution == nil {
		return
	}
	for _, allocation := range response.Execution.Allocations {
		if allocation.Status != string(salary.PayoutReserved) {
			continue
		}
		attempt, err := h.options.Payout.Submit(ctx, allocation.ID)
		if err != nil {
			h.logger.WarnContext(ctx, "automatic payout submission failed", "allocation_id", allocation.ID)
			continue
		}
		response.Payouts = append(response.Payouts, toPayoutResponse(*attempt))
	}
}

func (h *productHandlers) disbursed(r *http.Request, uid string, result salary.ReceiptResult, trigger salary.Trigger) receiptResultResponse {
	response := h.receiptResult(r, uid, result, trigger)
	h.disburse(r.Context(), &response)
	return response
}

func (h *productHandlers) writeDestinationError(w http.ResponseWriter, id string, err error) {
	switch {
	case errors.Is(err, destinations.ErrInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_DESTINATION", "the destination configuration is invalid", id)
	case errors.Is(err, destinations.ErrNotFound):
		writeError(w, http.StatusNotFound, "NOT_FOUND", "destination not found", id)
	case errors.Is(err, destinations.ErrConflict):
		writeError(w, http.StatusConflict, "DESTINATION_EXISTS", "a matching destination or rule already exists", id)
	case errors.Is(err, destinations.ErrDestination):
		writeError(w, http.StatusConflict, "DESTINATION_IN_USE",
			"the destination holds money or has pending transfers", id)
	default:
		h.logger.Error("destination request failed", "request_id", id)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not complete the request", id)
	}
}

func decodeProductBody(w http.ResponseWriter, r *http.Request, target any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxProductBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func writeProductBodyError(w http.ResponseWriter, id string, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body is too large", id)
		return
	}
	writeError(w, http.StatusBadRequest, "INVALID_BODY", "send one valid JSON object", id)
}

type allocationResponse struct {
	ID              int64  `json:"id"`
	RuleID          string `json:"rule_id"`
	DestinationKind string `json:"destination_kind"`
	DestinationID   string `json:"destination_id"`
	Priority        int    `json:"priority"`
	FixedKobo       string `json:"fixed_kobo"`
	BasisPoints     int64  `json:"basis_points"`
	RequestedKobo   string `json:"requested_kobo"`
	AvailableKobo   string `json:"available_kobo"`
	AllocatedKobo   string `json:"allocated_kobo"`
	Status          string `json:"status"`
	SkipReason      string `json:"skip_reason,omitempty"`
}

type executionResponse struct {
	ReceiptID     int64                `json:"receipt_id"`
	Cycle         string               `json:"cycle"`
	Trigger       string               `json:"trigger"`
	RemainderKobo string               `json:"remainder_kobo"`
	SalaryKobo    string               `json:"salary_kobo"`
	ConfirmedAt   time.Time            `json:"confirmed_at"`
	CreatedAt     time.Time            `json:"created_at"`
	Allocations   []allocationResponse `json:"allocations"`
}

type receiptResultResponse struct {
	ReceiptID      int64              `json:"receipt_id"`
	Cycle          string             `json:"cycle"`
	Trigger        string             `json:"trigger"`
	DeferredReason string             `json:"deferred_reason,omitempty"`
	Execution      *executionResponse `json:"execution,omitempty"`
	Payouts        []payoutResponse   `json:"payouts,omitempty"`
}

func toWalletResponse(wallet destinations.Wallet) walletResponse {
	var target *string
	if wallet.TargetKobo != nil {
		value := kobo(*wallet.TargetKobo)
		target = &value
	}
	return walletResponse{
		ID: wallet.ID, Name: wallet.Name, Category: wallet.Category, TargetKobo: target,
		Description: wallet.Description, CreatedAt: wallet.CreatedAt, UpdatedAt: wallet.UpdatedAt,
	}
}

func toBeneficiaryResponse(beneficiary destinations.Beneficiary) beneficiaryResponse {
	return beneficiaryResponse{
		ID: beneficiary.ID, Name: beneficiary.Name, Category: beneficiary.Category,
		BankName: beneficiary.BankName, BankCode: beneficiary.BankCode,
		AccountNumber: maskAccount(beneficiary.AccountNumber), AccountName: beneficiary.AccountName,
		Narration: beneficiary.Narration, CreatedAt: beneficiary.CreatedAt, UpdatedAt: beneficiary.UpdatedAt,
	}
}

func toRuleResponse(rule destinations.Rule) ruleResponse {
	return ruleResponse{
		ID: rule.ID, DestinationKind: rule.DestinationKind, DestinationID: rule.DestinationID,
		Priority: rule.Priority, FixedKobo: kobo(rule.FixedKobo), BasisPoints: rule.BasisPoints,
		Active: rule.Active, CreatedAt: rule.CreatedAt, UpdatedAt: rule.UpdatedAt,
	}
}

func toExecutionResponse(record salary.ExecutionRecord) executionResponse {
	return executionResponse{
		ReceiptID: record.ReceiptID, Cycle: record.Cycle, Trigger: string(record.Trigger),
		RemainderKobo: kobo(record.RemainderKobo), SalaryKobo: kobo(record.SalaryKobo),
		ConfirmedAt: record.ConfirmedAt, CreatedAt: record.CreatedAt,
		Allocations: toAllocationResponses(record.Allocations),
	}
}

func toAllocationResponses(allocations []salary.Allocation) []allocationResponse {
	response := make([]allocationResponse, 0, len(allocations))
	for _, allocation := range allocations {
		response = append(response, allocationResponse{
			ID: allocation.ID, RuleID: allocation.Rule.ID,
			DestinationKind: string(allocation.Rule.DestinationKind),
			DestinationID:   allocation.Rule.DestinationID,
			Priority:        allocation.Rule.Priority,
			FixedKobo:       kobo(allocation.Rule.FixedKobo),
			BasisPoints:     allocation.Rule.BasisPoints,
			RequestedKobo:   kobo(allocation.RequestedKobo),
			AvailableKobo:   kobo(allocation.AvailableKobo),
			AllocatedKobo:   kobo(allocation.AllocatedKobo),
			Status:          string(allocation.Status),
			SkipReason:      string(allocation.SkipReason),
		})
	}
	return response
}

func toSalaryRules(rules []destinations.Rule) []salary.Rule {
	converted := make([]salary.Rule, 0, len(rules))
	for _, rule := range rules {
		converted = append(converted, salary.Rule{
			ID:              rule.ID,
			DestinationKind: salary.DestinationKind(rule.DestinationKind),
			DestinationID:   rule.DestinationID,
			Priority:        rule.Priority,
			CreatedAt:       rule.CreatedAt,
			FixedKobo:       rule.FixedKobo,
			BasisPoints:     rule.BasisPoints,
		})
	}
	return converted
}

func parseKoboInput(raw *string) (*int64, error) {
	if raw == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*raw)
	if value == "" || len(value) > 19 {
		return nil, errors.New("invalid kobo amount")
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return nil, errors.New("invalid kobo amount")
		}
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return nil, err
	}
	return &amount, nil
}

func kobo(amount int64) string {
	return strconv.FormatInt(amount, 10)
}

func maskAccount(number string) string {
	if len(number) <= 4 {
		return "****"
	}
	return "******" + number[len(number)-4:]
}

func validReference(reference string) bool {
	if reference == "" || len(reference) > 128 {
		return false
	}
	for _, ch := range reference {
		if ch < '!' || ch > '~' {
			return false
		}
	}
	return true
}

func parseLimit(raw string, fallback int) int {
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > 200 {
		return fallback
	}
	return limit
}
