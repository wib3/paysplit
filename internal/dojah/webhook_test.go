package dojah

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func sign(raw []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	body := []byte(`{"reference_id":"ref-1234567890","verification_status":"Completed","status":true}`)
	secret := "test-webhook-secret"

	if !VerifySignature(body, sign(body, secret), secret) {
		t.Fatal("expected valid signature to verify")
	}
	if VerifySignature(body, sign(body, "wrong-secret"), secret) {
		t.Fatal("wrong secret was accepted")
	}
	if VerifySignature(append(body, ' '), sign(body, secret), secret) {
		t.Fatal("signature over re-serialized/changed body was accepted")
	}
	for _, signature := range []string{"", "not-hex", strings.Repeat("0", 64)} {
		if VerifySignature(body, signature, secret) {
			t.Errorf("signature %q was accepted", signature)
		}
	}
	if VerifySignature(body, sign(body, secret), "") {
		t.Fatal("empty secret was accepted")
	}
}

func TestParseAndApproveOnlyAllRequiredChecks(t *testing.T) {
	body := []byte(`{
		"reference_id":"  ref-1234567890 ",
		"verification_status":"Completed",
		"status":true,
		"data":{
			"government_data":{"status":true,"data":{"nin":"do-not-retain"}},
			"selfie":{"status":true,"data":{"selfie_url":"https://temporary.invalid/file"}}
		},
		"metadata":{"email":"not-retained@example.invalid"}
	}`)
	event, err := ParseEvent(body)
	if err != nil {
		t.Fatal(err)
	}
	if event.ReferenceID != "ref-1234567890" || event.VerificationStatus != StatusCompleted {
		t.Fatalf("event identity = %+v", event)
	}
	if event.InternalStatus() != KYCApproved {
		t.Fatalf("status = %q, want approved", event.InternalStatus())
	}
	if strings.Contains(event.ReferenceID, "do-not-retain") || event.IdentityPassed == nil || !*event.IdentityPassed {
		t.Fatalf("unexpected extracted summary: %+v", event)
	}
}

func TestCompletedDoesNotApproveMissingOrFailedChecks(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"failed overall", `{"reference_id":"ref-1234567890","verification_status":"Completed","status":false,"data":{"government_data":{"status":true},"selfie":{"status":true}}}`},
		{"failed identity", `{"reference_id":"ref-1234567890","verification_status":"Completed","status":true,"data":{"government_data":{"status":false},"selfie":{"status":true}}}`},
		{"missing liveness", `{"reference_id":"ref-1234567890","verification_status":"Completed","status":true,"data":{"government_data":{"status":true}}}`},
		{"missing overall", `{"reference_id":"ref-1234567890","verification_status":"Completed","data":{"government_data":{"status":true},"liveness":{"status":true}}}`},
		{"unknown provider status", `{"reference_id":"ref-1234567890","verification_status":"reviewing","status":true,"data":{"government_data":{"status":true},"liveness":{"status":true}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event, err := ParseEvent([]byte(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if event.InternalStatus() == KYCApproved {
				t.Fatal("non-positive or unknown result was approved")
			}
		})
	}
}

func TestParseLifecycleAndTerminalRules(t *testing.T) {
	cases := []struct {
		provider string
		internal string
		rank     int
		terminal bool
	}{
		{StatusOngoing, KYCInProgress, 1, false},
		{StatusPending, KYCPendingReview, 2, false},
		{StatusFailed, KYCActionRequired, 3, true},
		{StatusAbandoned, KYCActionRequired, 3, true},
		{"future_status", KYCPendingReview, 0, false},
	}
	for _, tc := range cases {
		event := Event{VerificationStatus: tc.provider}
		if got := event.InternalStatus(); got != tc.internal {
			t.Errorf("%s internal status = %q, want %q", tc.provider, got, tc.internal)
		}
		if got := StatusRank(tc.provider); got != tc.rank {
			t.Errorf("%s rank = %d, want %d", tc.provider, got, tc.rank)
		}
		if got := IsTerminal(tc.provider); got != tc.terminal {
			t.Errorf("%s terminal = %v, want %v", tc.provider, got, tc.terminal)
		}
	}
	if !IsTerminal(StatusCompleted) {
		t.Fatal("Completed must be terminal")
	}
}

func TestParseRejectsMissingRequiredFields(t *testing.T) {
	for _, raw := range []string{
		`{`,
		`{}`,
		`{"verification_status":"Completed"}`,
		`{"reference_id":"ref-1234567890"}`,
	} {
		if _, err := ParseEvent([]byte(raw)); err == nil {
			t.Errorf("ParseEvent(%q) unexpectedly succeeded", raw)
		}
	}
}
