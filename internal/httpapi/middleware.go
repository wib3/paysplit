package httpapi

import (
	"context"
	"net/http"
	"strings"
)

type userIDKey struct{}

// userID returns the verified subject attached by requireUser.
func userID(ctx context.Context) string {
	value, _ := ctx.Value(userIDKey{}).(string)
	return value
}

// requireUser rejects requests without a verified Supabase access token and
// attaches the verified subject to the request context.
func requireUser(verifier AccessTokenVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := requestID(r.Context())
			if verifier == nil {
				writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE",
					"authentication is not configured", id)
				return
			}
			token, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok {
				writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED",
					"a valid bearer token is required", id)
				return
			}
			subject, err := verifier.Verify(r.Context(), token)
			if err != nil || strings.TrimSpace(subject) == "" {
				writeError(w, http.StatusUnauthorized, "UNAUTHENTICATED",
					"a valid bearer token is required", id)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userIDKey{}, subject)))
		})
	}
}
