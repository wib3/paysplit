package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wib3/paysplit/internal/squad"
)

type payInCheckerFunc func(context.Context, string) (squad.PayInCheck, error)

func (f payInCheckerFunc) CheckPayIn(ctx context.Context, reference string) (squad.PayInCheck, error) {
	return f(ctx, reference)
}

func TestSquadPayInCheckRequiresConfigurationAndAuthorization(t *testing.T) {
	const path = "/v1/sandbox/squad/pay-in-check"
	base := NewRouter(fakeDB{}, testLogger())
	response := httptest.NewRecorder()
	base.ServeHTTP(response, httptest.NewRequest(http.MethodPost, path, nil))
	if response.Code != http.StatusNotFound {
		t.Fatalf("disabled route HTTP %d, want 404", response.Code)
	}

	token := strings.Repeat("a", 32)
	router := NewRouterWithOptions(fakeDB{}, testLogger(), RouterOptions{
		SquadPayInCheck: SquadPayInCheckOptions{
			Token: token,
			Checker: payInCheckerFunc(func(_ context.Context, _ string) (squad.PayInCheck, error) {
				t.Error("invalid request reached Squad")
				return squad.PayInCheck{}, nil
			}),
		},
	})
	for _, tt := range []struct {
		name        string
		token       string
		contentType string
		body        string
		status      int
	}{
		{"no token", "", "application/json", `{"reference":"REFEXAMPLE1"}`, 401},
		{"no JSON header", token, "", `{"reference":"REFEXAMPLE1"}`, 415},
		{"unrecognized field", token, "application/json", `{"reference":"REFEXAMPLE1","amount_kobo":1}`, 400},
		{"trailing JSON", token, "application/json", `{"reference":"REFEXAMPLE1"}{}`, 400},
		{"body too large", token, "application/json", strings.Repeat(" ", 1025), 413},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", tt.contentType)
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != tt.status {
				t.Fatalf("HTTP %d, want %d: %s", res.Code, tt.status, res.Body)
			}
		})
	}
}

func TestSquadPayInCheckReportsSafeResults(t *testing.T) {
	const path = "/v1/sandbox/squad/pay-in-check"
	for _, tt := range []struct {
		name   string
		err    error
		status int
		text   string
	}{
		{"matched", nil, 200, `"net_kobo":"997500"`},
		{"missing", squad.ErrPayInNotFound, 404, "PAY_IN_NOT_FOUND"},
		{"unverified", squad.ErrCreditUnverified, 409, "CREDIT_UNVERIFIED"},
		{"upstream", errors.New("sensitive provider detail"), 502, "SQUAD_UNAVAILABLE"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			token := strings.Repeat("b", 32)
			router := NewRouterWithOptions(fakeDB{}, testLogger(), RouterOptions{
				SquadPayInCheck: SquadPayInCheckOptions{
					Token: token,
					Checker: payInCheckerFunc(func(_ context.Context, reference string) (squad.PayInCheck, error) {
						if reference != "REFEXAMPLE1" {
							t.Errorf("reference = %q", reference)
						}
						return squad.PayInCheck{NetKobo: 997500}, tt.err
					}),
				},
			})
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"reference":"REFEXAMPLE1"}`))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != tt.status || !strings.Contains(res.Body.String(), tt.text) ||
				strings.Contains(res.Body.String(), "sensitive provider detail") {
				t.Fatalf("unexpected response HTTP %d: %s", res.Code, res.Body)
			}
		})
	}
}
