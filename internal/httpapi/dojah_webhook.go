package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/wib3/paysplit/internal/dojah"
	"github.com/wib3/paysplit/internal/kyc"
)

const maxDojahWebhookBytes = 1 << 20

type DojahEventRecorder interface {
	RecordDojahEvent(context.Context, string, dojah.Event, string) (kyc.RecordResult, error)
}

type DojahWebhookOptions struct {
	Secret      string
	Environment string
	Recorder    DojahEventRecorder
}

func dojahWebhookHandler(options DojahWebhookOptions, logger interface {
	ErrorContext(context.Context, string, ...any)
}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(options.Secret) == "" || options.Recorder == nil ||
			(options.Environment != kyc.EnvironmentSandbox && options.Environment != kyc.EnvironmentLive) {
			writeError(w, http.StatusServiceUnavailable, "WEBHOOK_NOT_READY", "webhook is not configured", requestID(r.Context()))
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxDojahWebhookBytes)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE", "webhook payload is too large", requestID(r.Context()))
				return
			}
			writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "invalid webhook request", requestID(r.Context()))
			return
		}
		if !dojah.VerifySignature(raw, r.Header.Get("x-dojah-signature"), options.Secret) {
			writeError(w, http.StatusUnauthorized, "INVALID_SIGNATURE", "invalid webhook signature", requestID(r.Context()))
			return
		}

		event, err := dojah.ParseEvent(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_PAYLOAD", "invalid webhook payload", requestID(r.Context()))
			return
		}

		if _, err := options.Recorder.RecordDojahEvent(r.Context(), options.Environment, event, dojah.Fingerprint(raw)); err != nil {
			// Never log provider payloads, references, signatures, or database details.
			logger.ErrorContext(r.Context(), "Dojah webhook could not be stored", "request_id", requestID(r.Context()))
			writeError(w, http.StatusInternalServerError, "WEBHOOK_PROCESSING_FAILED", "webhook could not be processed", requestID(r.Context()))
			return
		}

		// Dojah expects a 200 acknowledgement. The store durably records unmatched
		// references without approving a user, so they can be reconciled later.
		writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
	}
}
