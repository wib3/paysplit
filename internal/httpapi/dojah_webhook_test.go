package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wib3/paysplit/internal/dojah"
	"github.com/wib3/paysplit/internal/kyc"
)

type fakeDojahRecorder struct {
	result      kyc.RecordResult
	err         error
	calls       int
	environment string
	event       dojah.Event
	fingerprint string
}

func (f *fakeDojahRecorder) RecordDojahEvent(_ context.Context, environment string, event dojah.Event, fingerprint string) (kyc.RecordResult, error) {
	f.calls++
	f.environment, f.event, f.fingerprint = environment, event, fingerprint
	return f.result, f.err
}

func webhookSignature(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func configuredDojahRouter(secret, environment string, recorder DojahEventRecorder) http.Handler {
	return NewRouterWithOptions(fakeDB{}, testLogger(), RouterOptions{
		Dojah: DojahWebhookOptions{Secret: secret, Environment: environment, Recorder: recorder},
	})
}

func TestDojahWebhookAcceptsSignedEventAndStoresOnlySummary(t *testing.T) {
	body := []byte(`{"reference_id":"ref-1234567890","verification_status":"Completed","status":true,"data":{"government_data":{"status":true,"data":{"nin":"sensitive-number"}},"selfie":{"status":true,"data":{"selfie_url":"sensitive-link"}}}}`)
	const secret = "sandbox-webhook-secret"
	recorder := &fakeDojahRecorder{}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/webhooks/dojah", strings.NewReader(string(body)))
	request.Header.Set("x-dojah-signature", webhookSignature(body, secret))

	configuredDojahRouter(secret, kyc.EnvironmentSandbox, recorder).ServeHTTP(response, request)

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"accepted"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if recorder.calls != 1 || recorder.environment != kyc.EnvironmentSandbox {
		t.Fatalf("recorder calls/environment = %d/%q", recorder.calls, recorder.environment)
	}
	if recorder.event.ReferenceID != "ref-1234567890" || recorder.event.InternalStatus() != dojah.KYCApproved {
		t.Fatalf("recorded event summary = %+v", recorder.event)
	}
	if recorder.fingerprint != dojah.Fingerprint(body) {
		t.Fatalf("fingerprint = %q", recorder.fingerprint)
	}
	if strings.Contains(response.Body.String(), "sensitive-number") || strings.Contains(response.Body.String(), "sensitive-link") {
		t.Fatal("response leaked a sensitive provider field")
	}
}

func TestDojahWebhookRequiresConfiguration(t *testing.T) {
	body := []byte(`{"reference_id":"ref-1234567890","verification_status":"Ongoing"}`)
	recorder := &fakeDojahRecorder{}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/webhooks/dojah", strings.NewReader(string(body)))
	request.Header.Set("x-dojah-signature", webhookSignature(body, "secret"))

	configuredDojahRouter("", kyc.EnvironmentSandbox, recorder).ServeHTTP(response, request)

	if response.Code != http.StatusServiceUnavailable || recorder.calls != 0 {
		t.Fatalf("response/calls = %d/%d, want 503/0", response.Code, recorder.calls)
	}
}

func TestDojahWebhookRejectsInvalidSignatureBeforeParsingOrRecording(t *testing.T) {
	body := []byte(`{"reference_id":"ref-1234567890","verification_status":"Completed","data":{"nin":"sensitive-number"}}`)
	recorder := &fakeDojahRecorder{}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/webhooks/dojah", strings.NewReader(string(body)))
	request.Header.Set("x-dojah-signature", webhookSignature(body, "wrong-secret"))

	configuredDojahRouter("expected-secret", kyc.EnvironmentSandbox, recorder).ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized || recorder.calls != 0 {
		t.Fatalf("response/calls = %d/%d, want 401/0", response.Code, recorder.calls)
	}
	if strings.Contains(response.Body.String(), "sensitive-number") {
		t.Fatal("response leaked provider data")
	}
}

func TestDojahWebhookRejectsMalformedAndOversizedPayloads(t *testing.T) {
	const secret = "sandbox-webhook-secret"
	recorder := &fakeDojahRecorder{}
	tests := []struct {
		name string
		body []byte
		want int
	}{
		{"malformed", []byte(`{"reference_id":"ref-1234567890","verification_status":"Completed"`), http.StatusBadRequest},
		{"oversized", []byte(strings.Repeat("x", maxDojahWebhookBytes+1)), http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/webhooks/dojah", strings.NewReader(string(tt.body)))
			request.Header.Set("x-dojah-signature", webhookSignature(tt.body, secret))
			configuredDojahRouter(secret, kyc.EnvironmentSandbox, recorder).ServeHTTP(response, request)
			if response.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", response.Code, tt.want, response.Body.String())
			}
		})
	}
	if recorder.calls != 0 {
		t.Fatalf("recorder called %d times for invalid bodies", recorder.calls)
	}
}

func TestDojahWebhookHidesStorageErrors(t *testing.T) {
	body := []byte(`{"reference_id":"ref-1234567890","verification_status":"Pending"}`)
	const secret = "sandbox-webhook-secret"
	recorder := &fakeDojahRecorder{err: errors.New("database password and private details")}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/webhooks/dojah", strings.NewReader(string(body)))
	request.Header.Set("x-dojah-signature", webhookSignature(body, secret))

	configuredDojahRouter(secret, kyc.EnvironmentSandbox, recorder).ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError || strings.Contains(response.Body.String(), "database password") {
		t.Fatalf("unsafe storage error response = %d %s", response.Code, response.Body.String())
	}
}

func TestDojahWebhookMethodIsPostOnly(t *testing.T) {
	recorder := &fakeDojahRecorder{}
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/webhooks/dojah", io.NopCloser(strings.NewReader("")))
	configuredDojahRouter("secret", kyc.EnvironmentSandbox, recorder).ServeHTTP(response, request)
	if response.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", response.Code)
	}
}
