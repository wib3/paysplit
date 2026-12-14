package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// DBPinger is the only database behavior needed by the readiness endpoint.
type DBPinger interface {
	Ping(context.Context) error
}

// RouterOptions configures provider callbacks without exposing secrets to logs.
type RouterOptions struct {
	Dojah           DojahWebhookOptions
	KYCSession      KYCSessionOptions
	SquadPayInCheck SquadPayInCheckOptions
	Product         ProductOptions
}

// NewRouter preserves the provider-independent test and local-development
// surface. Provider callbacks are enabled through NewRouterWithOptions.
func NewRouter(db DBPinger, logger *slog.Logger) http.Handler {
	return NewRouterWithOptions(db, logger, RouterOptions{})
}

func NewRouterWithOptions(db DBPinger, logger *slog.Logger, options RouterOptions) http.Handler {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(discardWriter{}, nil))
	}

	r := chi.NewRouter()
	r.Use(requestIDMiddleware)
	r.Use(recoveryMiddleware(logger))
	r.Get("/health", healthHandler)
	r.Get("/ready", readyHandler(db, logger))
	r.Post("/webhooks/dojah", dojahWebhookHandler(options.Dojah, logger))
	r.Post("/v1/kyc/sessions", kycSessionHandler(options.KYCSession, logger))
	if options.SquadPayInCheck.Checker != nil && options.SquadPayInCheck.Token != "" {
		r.Post("/v1/sandbox/squad/pay-in-check", squadPayInCheckHandler(options.SquadPayInCheck, logger))
	}
	if options.Product.ready() {
		h := newProductHandlers(options.Product, logger)
		r.Group(func(pr chi.Router) {
			pr.Use(requireUser(options.Product.Verifier))
			pr.Get("/v1/kyc/status", h.kycStatus)
			pr.Get("/v1/wallets", h.listWallets)
			pr.Post("/v1/wallets", h.createWallet)
			pr.Get("/v1/wallets/{walletID}", h.getWallet)
			pr.Patch("/v1/wallets/{walletID}", h.updateWallet)
			pr.Delete("/v1/wallets/{walletID}", h.deleteWallet)
			pr.Get("/v1/beneficiaries", h.listBeneficiaries)
			pr.Post("/v1/beneficiaries", h.createBeneficiary)
			pr.Get("/v1/beneficiaries/{beneficiaryID}", h.getBeneficiary)
			pr.Patch("/v1/beneficiaries/{beneficiaryID}", h.updateBeneficiary)
			pr.Delete("/v1/beneficiaries/{beneficiaryID}", h.deleteBeneficiary)
			pr.Get("/v1/split-rules", h.listRules)
			pr.Post("/v1/split-rules", h.createRule)
			pr.Get("/v1/split-rules/{ruleID}", h.getRule)
			pr.Patch("/v1/split-rules/{ruleID}", h.updateRule)
			pr.Delete("/v1/split-rules/{ruleID}", h.deleteRule)
			pr.Get("/v1/balances", h.balances)
			pr.Get("/v1/split-executions", h.listExecutions)
			pr.Get("/v1/split-executions/{receiptID}", h.getExecution)
			pr.Post("/v1/split-executions/run-now", h.runNow)
			pr.Get("/v1/transactions", h.transactions)
		})
		if options.Product.OperatorToken != "" {
			r.Post("/v1/sandbox/squad/payouts/{allocationID}/resolve", h.resolvePayout)
			if options.Product.Payout != nil {
				r.Post("/v1/payouts/{allocationID}", h.submitPayout)
				r.Post("/v1/payouts/{allocationID}/reconcile", h.reconcilePayout)
				r.Get("/v1/payouts/{allocationID}", h.getPayout)
			}
			if options.Product.SquadPayIn != nil {
				r.Post("/v1/sandbox/squad/pay-ins", h.createPayIn)
			}
		}
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "route not found", requestID(r.Context()))
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed", requestID(r.Context()))
	})
	return r
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func readyHandler(db DBPinger, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if db == nil {
			writeError(w, http.StatusServiceUnavailable, "NOT_READY", "database unavailable", requestID(r.Context()))
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.Ping(ctx); err != nil {
			logger.ErrorContext(r.Context(), "readiness database ping failed", "request_id", requestID(r.Context()))
			writeError(w, http.StatusServiceUnavailable, "NOT_READY", "database unavailable", requestID(r.Context()))
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	}
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func writeError(w http.ResponseWriter, status int, code, message, requestID string) {
	writeJSON(w, status, errorEnvelope{Error: errorBody{
		Code:      code,
		Message:   message,
		RequestID: requestID,
	}})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

type requestIDKey struct{}

func requestID(ctx context.Context) string {
	value, _ := ctx.Value(requestIDKey{}).(string)
	return value
}

func requestIDMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := newRequestID()
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

func newRequestID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	return time.Now().UTC().Format("20060102T150405.000000000")
}

func recoveryMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					logger.ErrorContext(r.Context(), "http handler panic", "request_id", requestID(r.Context()))
					writeError(w, http.StatusInternalServerError, "INTERNAL", "internal server error", requestID(r.Context()))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// discardWriter avoids a nil logger silently falling back to the process-wide
// default logger, which may emit non-JSON output.
type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
