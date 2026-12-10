package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/wib3/paysplit/internal/kyc"
)

// AccessTokenVerifier extracts a user identity only after validating the token.
type AccessTokenVerifier interface {
	Verify(context.Context, string) (string, error)
}

type kycAttemptRegistrar interface {
	RegisterAttempt(context.Context, string, string, string) error
}

// KYCSessionOptions contains only values required to launch the public Dojah
// widget. Do not put Dojah API or webhook secrets in this structure.
type KYCSessionOptions struct {
	Verifier    AccessTokenVerifier
	Registrar   kycAttemptRegistrar
	Environment string
	AppID       string
	PublicKey   string
	WidgetID    string
}

type kycSessionResponse struct {
	ReferenceID string `json:"reference_id"`
	AppID       string `json:"app_id"`
	PublicKey   string `json:"public_key"`
	WidgetID    string `json:"widget_id"`
}

func kycSessionHandler(options KYCSessionOptions, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if options.Verifier == nil || options.Registrar == nil || options.Environment != kyc.EnvironmentSandbox ||
			strings.TrimSpace(options.AppID) == "" || strings.TrimSpace(options.PublicKey) == "" || strings.TrimSpace(options.WidgetID) == "" {
			writeError(w, http.StatusServiceUnavailable, "KYC_UNAVAILABLE", "KYC session creation is not configured", requestID(r.Context()))
			return
		}

		token, ok := bearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "a valid bearer token is required", requestID(r.Context()))
			return
		}
		userID, err := options.Verifier.Verify(r.Context(), token)
		if err != nil || strings.TrimSpace(userID) == "" {
			writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "a valid bearer token is required", requestID(r.Context()))
			return
		}

		// The endpoint accepts no user-controlled fields. In particular, it never
		// reads a user_id or metadata value from the request body.
		if r.Body != nil {
			var probe [1]byte
			n, readErr := io.ReadFull(r.Body, probe[:])
			if n != 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
				writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "request body must be empty", requestID(r.Context()))
				return
			}
		}

		reference, err := newKYCReference()
		if err != nil {
			logger.ErrorContext(r.Context(), "KYC reference generation failed", "request_id", requestID(r.Context()))
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not create KYC session", requestID(r.Context()))
			return
		}
		if err := options.Registrar.RegisterAttempt(r.Context(), options.Environment, reference, userID); err != nil {
			if errors.Is(err, kyc.ErrAttemptExists) {
				writeError(w, http.StatusConflict, "REFERENCE_CONFLICT", "could not create KYC session", requestID(r.Context()))
				return
			}
			logger.ErrorContext(r.Context(), "KYC attempt registration failed", "request_id", requestID(r.Context()))
			writeError(w, http.StatusInternalServerError, "INTERNAL", "could not create KYC session", requestID(r.Context()))
			return
		}

		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, kycSessionResponse{
			ReferenceID: reference,
			AppID:       strings.TrimSpace(options.AppID),
			PublicKey:   strings.TrimSpace(options.PublicKey),
			WidgetID:    strings.TrimSpace(options.WidgetID),
		})
	}
}

func bearerToken(header string) (string, bool) {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || parts[1] == "" {
		return "", false
	}
	return parts[1], true
}

func newKYCReference() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "ps_" + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}
