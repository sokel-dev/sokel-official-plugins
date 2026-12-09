package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

func TestGoogleLoginConsentUsesIdentityScopes(t *testing.T) {
	worker, err := newGoogleOAuth("client", "secret", "https://hub.example/callback")
	if err != nil {
		t.Fatal(err)
	}
	out, err := worker.loginBegin(&AuthProviderV1LoginBeginIn{Registration: testRegistration(worker), State: "state", Nonce: "nonce", CodeChallenge: "challenge"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(out.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("scope") != "openid email profile" || q.Get("state") != "state" || q.Get("nonce") != "nonce" ||
		q.Get("code_challenge") != "challenge" || q.Get("code_challenge_method") != "S256" || q.Has("access_type") || q.Has("include_granted_scopes") {
		t.Fatal("consent did not request sign-in only")
	}
}

func TestGoogleLoginExchangeVerifiesSignedIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	worker, err := newGoogleOAuth("client", "secret", "https://hub.example/callback")
	if err != nil {
		t.Fatal(err)
	}
	worker.loginVerifier = oidc.NewVerifier(googleLoginIssuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}, &oidc.Config{ClientID: "client"})
	for _, tc := range []struct {
		name, field, hostedDomain string
		value                     any
		invalid, unverified       bool
	}{
		{name: "Gmail identity"},
		{name: "another audience", field: "aud", value: "another-client", invalid: true},
		{name: "another issuer", field: "iss", value: "https://unrelated.example", invalid: true},
		{name: "expired", field: "exp", value: time.Now().Add(-time.Hour).Unix(), invalid: true},
		{name: "another attempt", field: "nonce", value: "other", invalid: true},
		{name: "another presenter", field: "azp", value: "another-client", invalid: true},
		{name: "unverified Gmail", field: "email_verified", value: false, unverified: true},
		{name: "third-party mailbox", field: "email", value: "account@example.net", unverified: true},
		{name: "required Workspace mismatch", hostedDomain: "company.example", invalid: true},
		{name: "invalid signature", invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := map[string]any{"aud": "client", "iss": googleLoginIssuer, "sub": "subject", "nonce": "nonce",
				"exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix(), "email": "account@gmail.com", "email_verified": true}
			if tc.field != "" {
				claims[tc.field] = tc.value
			}
			payload, err := json.Marshal(claims)
			if err != nil {
				t.Fatal(err)
			}
			encode := base64.RawURLEncoding.EncodeToString
			unsigned := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(payload)
			hash := sha256.Sum256([]byte(unsigned))
			sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "invalid signature" {
				sig[0] ^= 1
			}
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ParseForm() != nil || r.PostForm.Get("code_verifier") != "verifier" || r.PostForm.Get("client_secret") != "secret" || r.PostForm.Get("code") != "code" {
					t.Error("token exchange did not bind the code to the registered client and PKCE verifier")
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"id_token": unsigned + "." + encode(sig), "access_token": "never-return-to-sokel"})
			}))
			defer upstream.Close()
			candidate := worker
			candidate.tokenURL = upstream.URL
			result, err := candidate.loginExchange(t.Context(), &AuthProviderV1LoginExchangeIn{
				Registration: testRegistration(candidate), Code: "code", CodeVerifier: "verifier", Nonce: "nonce", HostedDomain: tc.hostedDomain,
			})
			if tc.invalid {
				if !errors.Is(err, errGoogleIdentity) || result != nil {
					t.Fatal("invalid claims passed identity verification")
				}
				return
			}
			if err != nil || result.Subject != "subject" || result.EmailVerified == tc.unverified {
				t.Fatalf("unexpected verified identity: %v", err)
			}
		})
	}
}
