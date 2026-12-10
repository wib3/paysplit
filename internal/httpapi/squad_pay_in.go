package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"

	"github.com/wib3/paysplit/internal/squad"
)

type SquadPayInChecker interface {
	CheckPayIn(context.Context, string) (squad.PayInCheck, error)
}

type SquadPayInCheckOptions struct {
	Checker SquadPayInChecker
	Token   string
}

func squadPayInCheckHandler(options SquadPayInCheckOptions, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := requestID(r.Context())
		w.Header().Set("Cache-Control", "no-store")

		values := r.Header.Values("Authorization")
		if len(values) != 1 || !matchesPayInToken(values[0], options.Token) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "operator authorization required", id)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "use application/json", id)
			return
		}

		var input struct {
			Reference string `json:"reference"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			writePayInBodyError(w, id, err)
			return
		}
		if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
			writePayInBodyError(w, id, err)
			return
		}
		if len(input.Reference) == 0 || len(input.Reference) > 128 ||
			strings.ContainsFunc(input.Reference, func(ch rune) bool {
				return ch < '!' || ch > '~'
			}) {
			writeError(w, http.StatusBadRequest, "INVALID_REFERENCE", "a valid transaction reference is required", id)
			return
		}

		check, err := options.Checker.CheckPayIn(r.Context(), input.Reference)
		switch {
		case errors.Is(err, squad.ErrPayInNotFound):
			writeError(w, http.StatusNotFound, "PAY_IN_NOT_FOUND", "pay-in not found for the configured sandbox customer", id)
		case errors.Is(err, squad.ErrCreditUnverified):
			writeError(w, http.StatusConflict, "CREDIT_UNVERIFIED", "the reference does not identify an eligible confirmed NGN credit", id)
		case err != nil:
			logger.WarnContext(r.Context(), "Squad pay-in lookup failed", "request_id", id)
			writeError(w, http.StatusBadGateway, "SQUAD_UNAVAILABLE", "could not verify the pay-in with Squad", id)
		default:
			writeJSON(w, http.StatusOK, check)
		}
	}
}

func matchesPayInToken(header, token string) bool {
	fields := strings.Fields(header)
	return len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") &&
		subtle.ConstantTimeCompare([]byte(fields[1]), []byte(token)) == 1
}

func writePayInBodyError(w http.ResponseWriter, id string, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body exceeds 1024 bytes", id)
		return
	}
	writeError(w, http.StatusBadRequest, "INVALID_BODY", "send one JSON object with a reference", id)
}
