// Package authn verifies identity tokens used to authenticate customer API calls.
package authn

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
)

var ErrInvalidToken = errors.New("invalid access token")

// TokenVerifier returns the subject from a verified access token.
type TokenVerifier interface {
	Verify(context.Context, string) (string, error)
}

// SupabaseVerifier verifies Supabase Auth access tokens using the project's
// OIDC discovery document and public signing keys. It never needs a service-role
// key or the project's JWT signing secret.
type SupabaseVerifier struct {
	verifier *oidc.IDTokenVerifier
}

func NewSupabaseVerifier(ctx context.Context, projectURL string) (*SupabaseVerifier, error) {
	issuer, err := supabaseIssuer(projectURL)
	if err != nil {
		return nil, err
	}
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, fmt.Errorf("load Supabase OpenID configuration")
	}
	return &SupabaseVerifier{verifier: provider.Verifier(&oidc.Config{ClientID: "authenticated"})}, nil
}

func supabaseIssuer(projectURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(projectURL))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("SUPABASE_URL must be an HTTPS project origin")
	}
	return "https://" + parsed.Host + "/auth/v1", nil
}

func (v *SupabaseVerifier) Verify(ctx context.Context, rawToken string) (string, error) {
	if v == nil || v.verifier == nil || strings.TrimSpace(rawToken) == "" {
		return "", ErrInvalidToken
	}
	idToken, err := v.verifier.Verify(ctx, rawToken)
	if err != nil || idToken.Subject == "" {
		return "", ErrInvalidToken
	}
	var claims struct {
		Role string `json:"role"`
	}
	if err := idToken.Claims(&claims); err != nil || claims.Role != "authenticated" {
		return "", ErrInvalidToken
	}
	return idToken.Subject, nil
}
