package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wib3/paysplit/internal/kyc"
)

type fakeTokenVerifier struct {
	users map[string]string
}

func (f fakeTokenVerifier) Verify(_ context.Context, token string) (string, error) {
	user, ok := f.users[token]
	if !ok {
		return "", errors.New("invalid token")
	}
	return user, nil
}

type fakeKycRegistrar struct {
	calls       int
	environment string
	reference   string
	userID      string
	err         error
}

func (f *fakeKycRegistrar) RegisterAttempt(_ context.Context, environment, reference, userID string) error {
	f.calls++
	f.environment, f.reference, f.userID = environment, reference, userID
	return f.err
}

func configuredKYCSessionRouter(verifier AccessTokenVerifier, registrar kycAttemptRegistrar, environment string) http.Handler {
	return NewRouterWithOptions(fakeDB{}, testLogger(), RouterOptions{
		KYCSession: KYCSessionOptions{
			Verifier: verifier, Registrar: registrar, Environment: environment,
			AppID: "sandbox-app", PublicKey: "public-widget-key", WidgetID: "published-widget",
		},
	})
}

func TestKYCSessionRequiresBearerToken(t *testing.T) {
	registrar := &fakeKycRegistrar{}
	router := configuredKYCSessionRouter(fakeTokenVerifier{users: map[string]string{"valid": "user-123"}}, registrar, kyc.EnvironmentSandbox)
	for _, header := range []string{"", "Basic valid", "Bearer", "Bearer invalid"} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/kyc/sessions", nil)
		request.Header.Set("Authorization", header)
		router.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("authorization %q: status = %d, want 401", header, response.Code)
		}
	}
	if registrar.calls != 0 {
		t.Fatalf("registrar called %d times for unauthenticated requests", registrar.calls)
	}
}

func TestKYCSessionRegistersAttemptForVerifiedUserBeforeReturningWidgetConfig(t *testing.T) {
	registrar := &fakeKycRegistrar{}
	router := configuredKYCSessionRouter(fakeTokenVerifier{users: map[string]string{"valid": "supabase-user-123"}}, registrar, kyc.EnvironmentSandbox)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/kyc/sessions", nil)
	request.Header.Set("Authorization", "Bearer valid")

	router.ServeHTTP(response, request)

	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	if registrar.calls != 1 || registrar.environment != kyc.EnvironmentSandbox || registrar.userID != "supabase-user-123" {
		t.Fatalf("registered attempt = %+v", registrar)
	}
	if len(registrar.reference) < 10 || !strings.HasPrefix(registrar.reference, "ps_") {
		t.Fatalf("reference is not an opaque generated value: %q", registrar.reference)
	}
	if !strings.Contains(response.Body.String(), `"reference_id":"`+registrar.reference+`"`) ||
		!strings.Contains(response.Body.String(), `"app_id":"sandbox-app"`) ||
		!strings.Contains(response.Body.String(), `"public_key":"public-widget-key"`) ||
		!strings.Contains(response.Body.String(), `"widget_id":"published-widget"`) {
		t.Fatalf("missing widget launch configuration: %s", response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", response.Header().Get("Cache-Control"))
	}
}

func TestKYCSessionNeverAcceptsBrowserSuppliedUserID(t *testing.T) {
	registrar := &fakeKycRegistrar{}
	router := configuredKYCSessionRouter(fakeTokenVerifier{users: map[string]string{"valid": "verified-user"}}, registrar, kyc.EnvironmentSandbox)
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/v1/kyc/sessions", strings.NewReader(`{"user_id":"other-user","metadata":{"user_id":"other-user"}}`))
	request.Header.Set("Authorization", "Bearer valid")

	router.ServeHTTP(response, request)

	if response.Code != http.StatusBadRequest || registrar.calls != 0 {
		t.Fatalf("status/calls = %d/%d, want 400/0", response.Code, registrar.calls)
	}
}

func TestKYCSessionBindsEachAttemptToItsVerifiedUser(t *testing.T) {
	registrar := &fakeKycRegistrar{}
	verifier := fakeTokenVerifier{users: map[string]string{"token-a": "user-a", "token-b": "user-b"}}
	router := configuredKYCSessionRouter(verifier, registrar, kyc.EnvironmentSandbox)
	for _, pair := range []struct{ token, user string }{{"token-a", "user-a"}, {"token-b", "user-b"}} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/kyc/sessions", nil)
		request.Header.Set("Authorization", "Bearer "+pair.token)
		router.ServeHTTP(response, request)
		if response.Code != http.StatusCreated || registrar.userID != pair.user {
			t.Fatalf("token %q status/user = %d/%q, want 201/%q", pair.token, response.Code, registrar.userID, pair.user)
		}
	}
	if registrar.calls != 2 || registrar.reference == "" {
		t.Fatalf("registrar calls = %d", registrar.calls)
	}
}

func TestKYCSessionHidesRegistrationErrors(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		want int
	}{
		{"duplicate", kyc.ErrAttemptExists, http.StatusConflict},
		{"database failure", fmt.Errorf("database password and details"), http.StatusInternalServerError},
	} {
		t.Run(test.name, func(t *testing.T) {
			registrar := &fakeKycRegistrar{err: test.err}
			router := configuredKYCSessionRouter(fakeTokenVerifier{users: map[string]string{"valid": "user-123"}}, registrar, kyc.EnvironmentSandbox)
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/v1/kyc/sessions", nil)
			request.Header.Set("Authorization", "Bearer valid")
			router.ServeHTTP(response, request)
			if response.Code != test.want || strings.Contains(response.Body.String(), "database password") {
				t.Fatalf("unsafe response: %d %s", response.Code, response.Body.String())
			}
		})
	}
}

func TestKYCSessionIsUnavailableOutsideConfiguredSandbox(t *testing.T) {
	registrar := &fakeKycRegistrar{}
	for _, environment := range []string{"", kyc.EnvironmentLive} {
		response := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/v1/kyc/sessions", nil)
		request.Header.Set("Authorization", "Bearer valid")
		configuredKYCSessionRouter(fakeTokenVerifier{users: map[string]string{"valid": "user"}}, registrar, environment).ServeHTTP(response, request)
		if response.Code != http.StatusServiceUnavailable {
			t.Fatalf("environment %q: status = %d, want 503", environment, response.Code)
		}
	}
	if registrar.calls != 0 {
		t.Fatalf("registrar called %d times for disabled environments", registrar.calls)
	}
}

func TestKYCSessionMethodIsPostOnly(t *testing.T) {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/v1/kyc/sessions", nil)
	configuredKYCSessionRouter(fakeTokenVerifier{}, &fakeKycRegistrar{}, kyc.EnvironmentSandbox).ServeHTTP(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", response.Code)
	}
}
