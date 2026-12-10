package authn

import "testing"

func TestSupabaseIssuer(t *testing.T) {
	issuer, err := supabaseIssuer("https://example.supabase.co/")
	if err != nil {
		t.Fatal(err)
	}
	if issuer != "https://example.supabase.co/auth/v1" {
		t.Fatalf("issuer = %q", issuer)
	}
}

func TestSupabaseIssuerRejectsUnsafeOrMalformedURLs(t *testing.T) {
	for _, raw := range []string{
		"http://example.supabase.co",
		"https://example.supabase.co/auth/v1",
		"https://user:pass@example.supabase.co",
		"https://example.supabase.co?token=secret",
		"https://example.supabase.co/#fragment",
		"not a URL",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := supabaseIssuer(raw); err == nil {
				t.Fatalf("supabaseIssuer(%q) unexpectedly succeeded", raw)
			}
		})
	}
}

func TestNilVerifierRejectsToken(t *testing.T) {
	var verifier *SupabaseVerifier
	if _, err := verifier.Verify(t.Context(), "token"); err == nil {
		t.Fatal("nil verifier unexpectedly accepted a token")
	}
}
