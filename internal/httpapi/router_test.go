package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeDB struct{ err error }

func (db fakeDB) Ping(context.Context) error { return db.err }

func testLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func TestHealthIsLiveWithoutDatabase(t *testing.T) {
	handler := NewRouter(nil, testLogger())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"ok"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
	if response.Header().Get("X-Request-ID") == "" {
		t.Fatal("X-Request-ID header is missing")
	}
}

func TestReadyWhenDatabaseResponds(t *testing.T) {
	handler := NewRouter(fakeDB{}, testLogger())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/ready", nil))

	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"status":"ready"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestReadyReturnsSafeErrorWhenDatabaseUnavailable(t *testing.T) {
	handler := NewRouter(fakeDB{err: errors.New("private database detail")}, testLogger())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/ready", nil))

	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.Code)
	}
	body := response.Body.String()
	for _, expected := range []string{`"code":"NOT_READY"`, `"request_id":`, `"message":"database unavailable"`} {
		if !strings.Contains(body, expected) {
			t.Errorf("body %q does not contain %s", body, expected)
		}
	}
	if strings.Contains(body, "private database detail") {
		t.Fatalf("database error leaked to response: %s", body)
	}
}

func TestUnknownRouteUsesErrorEnvelope(t *testing.T) {
	handler := NewRouter(fakeDB{}, testLogger())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/missing", nil))

	if response.Code != http.StatusNotFound || !strings.Contains(response.Body.String(), `"code":"NOT_FOUND"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}

func TestMethodNotAllowedUsesErrorEnvelope(t *testing.T) {
	handler := NewRouter(fakeDB{}, testLogger())
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/health", nil))

	if response.Code != http.StatusMethodNotAllowed || !strings.Contains(response.Body.String(), `"code":"METHOD_NOT_ALLOWED"`) {
		t.Fatalf("response = %d %s", response.Code, response.Body.String())
	}
}
