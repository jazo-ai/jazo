// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package auth_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"jazo.ai/platform/internal/api/auth"
	"jazo.ai/platform/internal/api/auth/authtest"
)

func newVerifier(t *testing.T, iss *authtest.Issuer) auth.Verifier {
	t.Helper()
	v, err := auth.NewOIDCVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVerify_accepts(t *testing.T) {
	iss := authtest.New(t)
	v := newVerifier(t, iss)
	for name, aud := range map[string]any{"array": []string{"jazo-api", "account"}, "string": "jazo-api"} {
		t.Run("aud "+name, func(t *testing.T) {
			id, err := v.Verify(context.Background(), iss.Token(
				authtest.Audience(aud), authtest.Subject("u-1"), authtest.Username("alice"),
				authtest.Groups(authtest.PlatformAdminGroup, authtest.AdminGroup("a"), authtest.ViewerGroup("b"), "/tenants/c"),
			))
			if err != nil {
				t.Fatal(err)
			}
			if id.Subject != "u-1" || id.Username != "alice" || !id.PlatformAdmin ||
				!reflect.DeepEqual(id.Tenants(), []string{"a", "b"}) || !id.Admin["a"] || !id.Viewer["b"] {
				t.Errorf("identity = %+v", id)
			}
		})
	}
}

func TestVerify_rejects(t *testing.T) {
	iss := authtest.New(t)
	other := authtest.New(t) // a second realm: same issuer shape, other keys and URL
	v := newVerifier(t, iss)
	signed := iss.Token()
	unsigned := signed[:strings.LastIndex(signed, ".")+1]
	tests := []struct {
		name  string
		token string
	}{
		{"ID token of the console", iss.Token(authtest.Type("ID"), authtest.Audience("jazo-console"))},
		{"ID token with the audience of the API", iss.Token(authtest.Type("ID"))},
		{"missing typ", iss.Token(authtest.Without("typ"))},
		{"typ not Bearer", iss.Token(authtest.Type("Refresh"))},
		{"access token for grafana", iss.Token(authtest.Audience("grafana"), authtest.AuthorizedParty("grafana"))},
		{"access token for open-webui", iss.Token(authtest.Audience([]string{"open-webui", "account"}), authtest.AuthorizedParty("open-webui"))},
		{"audience of the API but azp of grafana", iss.Token(authtest.AuthorizedParty("grafana"))},
		{"azp missing", iss.Token(authtest.Without("azp"))},
		{"azp not a string", iss.Token(authtest.Claim("azp", 7))},
		{"audience missing", iss.Token(authtest.Without("aud"))},
		{"audience without the API", iss.Token(authtest.Audience([]string{"account"}))},
		{"audience of another type", iss.Token(authtest.Audience(42))},
		{"expired", iss.Token(authtest.Expires(time.Now().Add(-time.Minute)))},
		{"no exp", iss.Token(authtest.Without("exp"))},
		{"exp not a number", iss.Token(authtest.Claim("exp", "tomorrow"))},
		{"not yet valid", iss.Token(authtest.Claim("nbf", time.Now().Add(time.Hour).Unix()))},
		{"different issuer", iss.Token(authtest.IssuerClaim("https://evil.example/realms/jazo"))},
		{"issuer missing", iss.Token(authtest.Without("iss"))},
		{"subject missing", iss.Token(authtest.Without("sub"))},
		{"alg none", iss.Token(authtest.AlgNone())},
		{"HS256 with the public key as secret", iss.Token(authtest.AlgHS256())},
		{"signed by an unknown key", iss.Token(authtest.SignedBy(authtest.NewKey(t)))},
		{"valid token of another realm", other.Token(authtest.IssuerClaim(iss.URL()))},
		{"groups is a string", iss.Token(authtest.Claim("groups", "/platform-admins"))},
		{"groups is an object", iss.Token(authtest.Claim("groups", map[string]string{"a": "b"}))},
		{"groups is a number", iss.Token(authtest.Claim("groups", 1))},
		{"groups is null", iss.Token(authtest.Claim("groups", nil))},
		{"groups holds a non-string", iss.Token(authtest.Claim("groups", []any{"/platform-admins", 3}))},
		{"groups holds a list", iss.Token(authtest.Claim("groups", []any{[]string{"/platform-admins"}}))},
		{"empty", ""},
		{"garbage", "not-a-token"},
		{"two parts", "a.b"},
		{"four parts", "a.b.c.d"},
		{"empty signature", unsigned},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := v.Verify(context.Background(), tt.token)
			if err == nil {
				t.Fatalf("token accepted: %+v", id)
			}
			if id.PlatformAdmin || len(id.Admin) != 0 || len(id.Viewer) != 0 || id.Subject != "" {
				t.Errorf("a refused token returned an identity: %+v", id)
			}
			if tt.token != "" && strings.Contains(err.Error(), tt.token) {
				t.Errorf("the error contains the token: %v", err)
			}
		})
	}
}

func TestVerify_noGroupsIsRoleless(t *testing.T) {
	iss := authtest.New(t)
	v := newVerifier(t, iss)
	for name, tok := range map[string]string{
		"absent":     iss.Token(),
		"empty list": iss.Token(authtest.Groups()),
		"unrelated":  iss.Token(authtest.Groups("/tenants/a", "/x/platform-admins")),
	} {
		id, err := v.Verify(context.Background(), tok)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if id.PlatformAdmin || len(id.Tenants()) != 0 || id.Subject == "" {
			t.Errorf("%s: identity = %+v, want a role-less identity", name, id)
		}
		if id.Admin == nil || id.Viewer == nil {
			t.Errorf("%s: nil role maps", name)
		}
	}
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newClockedVerifier(t *testing.T, iss *authtest.Issuer, clock *fakeClock) auth.Verifier {
	t.Helper()
	v, err := auth.NewTestVerifier(context.Background(), iss.URL(), iss.JWKSURL(), "jazo-api", "jazo-console",
		5*time.Second, 10*time.Second, clock.now)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestVerify_keyRotation(t *testing.T) {
	iss := authtest.New(t)
	clock := &fakeClock{t: time.Now()}
	v := newClockedVerifier(t, iss, clock)
	if iss.KeyFetches() != 0 {
		t.Fatalf("building the verifier fetched the keys (%d)", iss.KeyFetches())
	}
	for i := 0; i < 2; i++ {
		if _, err := v.Verify(context.Background(), iss.Token()); err != nil {
			t.Fatal(err)
		}
	}
	if n := iss.KeyFetches(); n != 1 {
		t.Fatalf("keys fetched %d times for two tokens of the same key, want 1", n)
	}
	old := iss.Token()
	iss.Rotate(t)
	// Within the replay interval the old keys are replayed: the new key is not
	// known yet (the documented cost of the interval), and Keycloak is not asked.
	if _, err := v.Verify(context.Background(), iss.Token()); err == nil {
		t.Fatal("token of the new key accepted within the replay interval")
	}
	if n := iss.KeyFetches(); n != 1 {
		t.Fatalf("keys fetched %d times within the interval, want 1", n)
	}
	clock.advance(11 * time.Second)
	if _, err := v.Verify(context.Background(), iss.Token()); err != nil {
		t.Fatalf("token of the new key after the interval: %v", err)
	}
	if n := iss.KeyFetches(); n != 2 {
		t.Fatalf("keys fetched %d times after the rotation, want 2 (one re-read)", n)
	}
	if _, err := v.Verify(context.Background(), old); err == nil {
		t.Error("token signed by the retired key accepted")
	}
}

// TestVerify_forgedTokensDoNotHammerKeycloak: go-oidc re-reads the keys after
// any signature failure; the replay transport keeps that to one read per interval.
func TestVerify_forgedTokensDoNotHammerKeycloak(t *testing.T) {
	iss := authtest.New(t)
	clock := &fakeClock{t: time.Now()}
	v := newClockedVerifier(t, iss, clock)
	if _, err := v.Verify(context.Background(), iss.Token()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		if _, err := v.Verify(context.Background(), iss.Token(authtest.SignedBy(authtest.NewKey(t)))); err == nil {
			t.Fatal("forged token accepted")
		}
	}
	if n := iss.KeyFetches(); n != 1 {
		t.Fatalf("keys fetched %d times for 20 forged tokens, want 1", n)
	}
	clock.advance(11 * time.Second)
	if _, err := v.Verify(context.Background(), iss.Token(authtest.SignedBy(authtest.NewKey(t)))); err == nil {
		t.Fatal("forged token accepted")
	}
	if n := iss.KeyFetches(); n != 2 {
		t.Fatalf("keys fetched %d times, want one more read after the interval", n)
	}
}

func TestVerify_failedKeyReadsAreNotReplayed(t *testing.T) {
	iss := authtest.New(t)
	clock := &fakeClock{t: time.Now()}
	v := newClockedVerifier(t, iss, clock)
	iss.Unavailable(true)
	// go-oidc signals the end of a fetch before it frees its in-flight slot,
	// so a call made right after a failure may still receive that failure
	// without a new fetch. A cached failure would never fetch again: each
	// failure must lead to a new fetch within a few calls.
	for want := 1; want <= 3; want++ {
		deadline := time.Now().Add(2 * time.Second)
		for iss.KeyFetches() < want {
			if _, err := v.Verify(context.Background(), iss.Token()); err == nil {
				t.Fatal("accepted while down")
			}
			if time.Now().After(deadline) {
				t.Fatalf("keys fetched %d times, want %d (failures are not cached)", iss.KeyFetches(), want)
			}
			time.Sleep(time.Millisecond)
		}
	}
	iss.Unavailable(false)
	if _, err := v.Verify(context.Background(), iss.Token()); err != nil {
		t.Fatalf("no recovery: %v", err)
	}
}

// TestVerify_hangingKeyEndpoint: an endpoint that accepts and never answers
// must end in an error within the timeout, without a deadline on the request
// context, and verification must work again once it answers.
func TestVerify_hangingKeyEndpoint(t *testing.T) {
	iss := authtest.New(t)
	// First a hanging endpoint, then the real one at the same configured URL
	// through a switchable proxy handler.
	var healthy atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !healthy.Load() {
			select { // never answers (until the client gives up)
			case <-r.Context().Done():
			case <-time.After(30 * time.Second):
			}
			return
		}
		resp, err := http.Get(iss.JWKSURL())
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(proxy.Close)

	const timeout = 300 * time.Millisecond
	v, err := auth.NewTestVerifier(context.Background(), iss.URL(), proxy.URL+"/certs", "jazo-api", "jazo-console",
		timeout, time.Second, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := v.Verify(context.Background(), iss.Token()); err == nil {
		t.Fatal("accepted while the key endpoint hangs")
	}
	if d := time.Since(start); d > timeout+2*time.Second {
		t.Fatalf("Verify took %v with a %v timeout", d, timeout)
	}
	healthy.Store(true)
	if _, err := v.Verify(context.Background(), iss.Token()); err != nil {
		t.Fatalf("no recovery once the key endpoint answers: %v", err)
	}
}

func TestVerify_issuerIsComparedInCanonicalForm(t *testing.T) {
	iss := authtest.New(t)
	// The configured issuer is a public https URL, as in the cluster; the keys
	// come from the fake realm.
	check := func(t *testing.T, configured, claim string, want bool) {
		t.Helper()
		v, err := auth.NewOIDCVerifier(context.Background(), configured, iss.JWKSURL(), "jazo-api", "jazo-console")
		if err != nil {
			t.Fatal(err)
		}
		opts := []authtest.Option{authtest.IssuerClaim(claim)}
		if claim == "<missing>" {
			opts = []authtest.Option{authtest.Without("iss")}
		}
		_, err = v.Verify(context.Background(), iss.Token(opts...))
		if (err == nil) != want {
			t.Errorf("issuer %q, iss %q: err = %v, accepted should be %v", configured, claim, err, want)
		}
	}
	const base = "https://auth.example.test/realms/jazo"
	for name, c := range map[string][2]string{
		"same":                  {base, base},
		":443 in the claim":     {base, "https://auth.example.test:443/realms/jazo"},
		":443 in the flag":      {"https://auth.example.test:443/realms/jazo", base},
		"upper-case host":       {base, "https://AUTH.Example.TEST/realms/jazo"},
		"upper-case scheme":     {base, "HTTPS://auth.example.test/realms/jazo"},
		"explicit port both":    {"https://auth.example.test:8443/realms/jazo", "https://auth.example.test:8443/realms/jazo"},
		"http :80 against none": {"http://auth.example.test/realms/jazo", "http://auth.example.test:80/realms/jazo"},
	} {
		t.Run("accepts "+name, func(t *testing.T) { check(t, c[0], c[1], true) })
	}
	for name, c := range map[string][2]string{
		":8443 against :443":     {"https://auth.example.test:443/realms/jazo", "https://auth.example.test:8443/realms/jazo"},
		":8443 against none":     {base, "https://auth.example.test:8443/realms/jazo"},
		":0443":                  {base, "https://auth.example.test:0443/realms/jazo"},
		":80 on https":           {base, "https://auth.example.test:80/realms/jazo"},
		"http against https":     {base, "http://auth.example.test/realms/jazo"},
		"trailing slash":         {base, base + "/"},
		"other case in the path": {base, "https://auth.example.test/realms/Jazo"},
		"percent-encoded path":   {base, "https://auth.example.test/realms/%6Aazo"},
		"another host":           {base, "https://evil.example.test/realms/jazo"},
		"query":                  {base, base + "?x"},
		"userinfo":               {base, "https://user@auth.example.test/realms/jazo"},
		"fragment":               {base, base + "#x"},
		"empty port":             {base, "https://auth.example.test:/realms/jazo"},
		"not a URL":              {base, "auth.example.test/realms/jazo"},
		"missing":                {base, "<missing>"},
	} {
		t.Run("refuses "+name, func(t *testing.T) { check(t, c[0], c[1], false) })
	}
}

// TestVerify_issuerCheckIsOurs proves that the library would let another
// issuer in (the check is switched off there): only our comparison refuses it.
func TestVerify_issuerCheckIsOurs(t *testing.T) {
	iss := authtest.New(t)
	tok := iss.Token(authtest.IssuerClaim("https://evil.example/realms/jazo"))
	lib := oidc.NewVerifier(iss.URL(), oidc.NewRemoteKeySet(context.Background(), iss.JWKSURL()),
		&oidc.Config{ClientID: "jazo-api", SupportedSigningAlgs: []string{"RS256"}, SkipIssuerCheck: true})
	if _, err := lib.Verify(context.Background(), tok); err != nil {
		t.Fatalf("the library alone should accept (issuer check off): %v", err)
	}
	if _, err := newVerifier(t, iss).Verify(context.Background(), tok); err == nil {
		t.Fatal("another issuer accepted: the own comparison is missing")
	}
}

func TestVerify_keysUnreachable(t *testing.T) {
	iss := authtest.New(t)
	v := newVerifier(t, iss)
	iss.Unavailable(true)
	if _, err := v.Verify(context.Background(), iss.Token()); err == nil {
		t.Fatal("token accepted while the keys are unreachable")
	}
	iss.Unavailable(false)
	if _, err := v.Verify(context.Background(), iss.Token()); err != nil {
		t.Fatalf("no recovery once the keys are back: %v", err)
	}
}

func TestNewOIDCVerifier_doesNotNeedTheNetwork(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens any more
	v, err := auth.NewOIDCVerifier(context.Background(), "https://auth.example.test/realms/jazo", url+"/certs", "jazo-api", "jazo-console")
	if err != nil {
		t.Fatalf("construction needs the network: %v", err)
	}
	if _, err := v.Verify(context.Background(), "a.b.c"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestNewOIDCVerifier_refusesBadConfiguration(t *testing.T) {
	ctx := context.Background()
	const good = "https://auth.example.test/realms/jazo"
	for name, args := range map[string][4]string{
		"issuer with userinfo":  {"https://u:p@auth.example.test/realms/jazo", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"issuer with query":     {good + "?x=1", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"issuer with fragment":  {good + "#f", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"issuer with escapes":   {"https://auth.example.test/realms/%6Aazo", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"opaque issuer":         {"https:auth.example.test", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"empty issuer":          {"", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"empty jwks":            {good, "", "jazo-api", "jazo-console"},
		"relative issuer":       {"/realms/jazo", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"relative jwks":         {good, "certs", "jazo-api", "jazo-console"},
		"no host":               {"https://", "http://kc:8080/certs", "jazo-api", "jazo-console"},
		"jwks with file scheme": {good, "file:///etc/passwd", "jazo-api", "jazo-console"},
		"empty audience":        {good, "http://kc:8080/certs", "", "jazo-console"},
		"empty azp":             {good, "http://kc:8080/certs", "jazo-api", ""},
	} {
		if v, err := auth.NewOIDCVerifier(ctx, args[0], args[1], args[2], args[3]); err == nil || v != nil {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
}
