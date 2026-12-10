package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func testRegistration(worker googleOAuth) string {
	digest := sha256.Sum256([]byte(worker.clientID + "\n" + worker.redirectURI))
	return hex.EncodeToString(digest[:])
}

func TestOAuthConnectivityCheckSendsNoSecretsOrUserGrant(t *testing.T) {
	worker, err := newGoogleOAuth("client", "secret", "https://hub.example/callback")
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if err := r.ParseForm(); err != nil || r.Method != http.MethodPost || r.PostForm.Get("grant_type") != "authorization_code" || len(r.PostForm) != 1 || r.Header.Get("Authorization") != "" {
			t.Error("connectivity check did not use a credential-free token request")
		}
		http.Error(w, `{"error":"invalid_request"}`, http.StatusBadRequest)
	}))
	worker.tokenURL = upstream.URL
	if out := worker.check(t.Context(), "different"); out.RegistrationMatches || out.UpstreamReachable || requests.Load() != 0 {
		t.Fatalf("mismatched registration reached the token service: %+v", out)
	}
	if out := worker.check(t.Context(), testRegistration(worker)); !out.RegistrationMatches || !out.UpstreamReachable || requests.Load() != 1 {
		t.Fatalf("expected reachable Google endpoint: %+v", out)
	}
	upstream.Close()
	if out := worker.check(t.Context(), testRegistration(worker)); !out.RegistrationMatches || out.UpstreamReachable {
		t.Fatalf("offline token endpoint reported reachable: %+v", out)
	}
}

func TestOAuthWorkerRejectsDifferentRegistration(t *testing.T) {
	worker := googleOAuth{clientID: "client", redirectURI: "https://platform.example/callback"}
	if out, err := worker.begin(&AuthProviderV1BeginIn{Registration: "different", State: "state", Scopes: "read"}); err == nil || out != nil {
		t.Fatal("worker built the authorization URL for a different registration")
	}
	if _, err := worker.exchange(t.Context(), &AuthProviderV1ExchangeIn{Registration: "different"}); err != errOAuthRegistration {
		t.Fatal("worker accepted an authorization code for a different registration")
	}
	if _, err := worker.refresh(t.Context(), &AuthProviderV1RefreshIn{Registration: "different"}); err != errOAuthRegistration {
		t.Fatal("worker accepted a refresh request for a different registration")
	}
	if _, err := worker.revoke(t.Context(), &AuthProviderV1RevokeIn{Registration: "different"}); err != errOAuthRegistration {
		t.Fatal("worker accepted a revocation request for a different registration")
	}
}

func TestOAuthWorkerRejectsInsecureCallbacksAndDoesNotFollowRedirects(t *testing.T) {
	for _, unsafe := range []string{"http://hub.example/callback", "https://user@hub.example/callback", "https://hub.example/callback#anchor"} {
		if _, err := newGoogleOAuth("client", "secret", unsafe); err == nil {
			t.Errorf("accepted unsupported callback %q", unsafe)
		}
	}
	if _, err := newGoogleOAuth("client", "secret", "http://127.0.0.1:8088/callback"); err != nil {
		t.Fatalf("loopback callback rejected: %v", err)
	}
	worker, err := newGoogleOAuth("client", "secret", "https://hub.example/callback")
	if err != nil {
		t.Fatal(err)
	}
	var redirected atomic.Int32
	receiver := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	defer receiver.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, receiver.URL, http.StatusTemporaryRedirect)
	}))
	defer upstream.Close()
	worker.tokenURL = upstream.URL
	_, err = worker.refresh(t.Context(), &AuthProviderV1RefreshIn{Registration: testRegistration(worker), RefreshToken: "refresh"})
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") || redirected.Load() != 0 {
		t.Errorf("token request followed an upstream redirect: %v", err)
	}
}

func TestConsentURLRequestsOnlyDeclaredScopes(t *testing.T) {
	worker := googleOAuth{clientID: "test-client", clientSecret: "test-secret", redirectURI: "https://hub.example.com/api/v1/auth/oauth/callback"}
	out, err := worker.begin(&AuthProviderV1BeginIn{Registration: testRegistration(worker), State: "signed-state", Scopes: " files.read  profile ", CodeChallenge: "challenge"})
	if err != nil {
		t.Fatal(err)
	}
	consent, err := url.Parse(out.URL)
	if err != nil {
		t.Fatal(err)
	}
	if consent.Scheme != "https" || consent.Host != "accounts.google.com" || consent.Path != "/o/oauth2/v2/auth" {
		t.Fatalf("incorrect consent endpoint: %s", consent)
	}
	expected := url.Values{
		"client_id": {worker.clientID}, "redirect_uri": {worker.redirectURI}, "state": {"signed-state"},
		"scope": {"files.read profile"}, "access_type": {"offline"}, "prompt": {"consent"}, "response_type": {"code"},
		"code_challenge": {"challenge"}, "code_challenge_method": {"S256"},
	}
	if got := consent.Query(); !reflect.DeepEqual(got, expected) {
		t.Errorf("consent URL parameters differ: %v", got)
	}
	if _, err := worker.begin(&AuthProviderV1BeginIn{Registration: testRegistration(worker), State: "signed-state", Scopes: "  "}); err == nil {
		t.Error("missing OAuth scopes were accepted")
	}
}

func TestGoogleOAuthUsesExactTokenAndRevokeForms(t *testing.T) {
	worker := googleOAuth{clientID: "test-client", clientSecret: "test-secret", redirectURI: "https://hub.example.com/api/v1/auth/oauth/callback"}
	exchanges := make(chan url.Values, 1)
	refreshes := make(chan url.Values, 1)
	revocations := make(chan url.Values, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.ParseForm() != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/token" && r.PostForm.Get("grant_type") == "authorization_code":
			exchanges <- r.PostForm
			_, _ = fmt.Fprint(w, `{"access_token":"access","refresh_token":"refresh","expires_in":3600,"scope":"files.read","token_type":"Bearer"}`)
		case r.URL.Path == "/token" && r.PostForm.Get("grant_type") == "refresh_token":
			refreshes <- r.PostForm
			_, _ = fmt.Fprint(w, `{"access_token":"fresh","expires_in":3600,"token_type":"Bearer"}`)
		case r.URL.Path == "/revoke":
			revocations <- r.PostForm
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()
	worker.client, worker.tokenURL, worker.revokeURL = srv.Client(), srv.URL+"/token", srv.URL+"/revoke"

	result, err := worker.exchange(t.Context(), &AuthProviderV1ExchangeIn{Registration: testRegistration(worker), Code: "one-time-code", CodeVerifier: "verifier"})
	if err != nil || result.AccessToken != "access" || result.RefreshToken != "refresh" || result.ExpiresIn != 3600 || result.Scopes != "files.read" {
		t.Fatalf("exchange did not normalize the token response: %v", err)
	}
	if got := <-exchanges; !reflect.DeepEqual(got, url.Values{
		"client_id": {worker.clientID}, "client_secret": {worker.clientSecret}, "redirect_uri": {worker.redirectURI},
		"grant_type": {"authorization_code"}, "code": {"one-time-code"}, "code_verifier": {"verifier"},
	}) {
		t.Error("exchange did not send the expected form")
	}

	refreshed, err := worker.refresh(t.Context(), &AuthProviderV1RefreshIn{Registration: testRegistration(worker), RefreshToken: "refresh"})
	if err != nil || refreshed.AccessToken != "fresh" || refreshed.RefreshToken != "" || refreshed.ExpiresIn != 3600 {
		t.Fatalf("refresh did not preserve the existing grant: %v", err)
	}
	if got := <-refreshes; !reflect.DeepEqual(got, url.Values{
		"client_id": {worker.clientID}, "client_secret": {worker.clientSecret}, "grant_type": {"refresh_token"}, "refresh_token": {"refresh"},
	}) {
		t.Error("refresh did not send the expected form")
	}

	revoked, err := worker.revoke(t.Context(), &AuthProviderV1RevokeIn{Registration: testRegistration(worker), RefreshToken: "refresh"})
	if err != nil || !revoked.Revoked {
		t.Fatalf("successful revocation was not reported: %v", err)
	}
	if got := <-revocations; !reflect.DeepEqual(got, url.Values{"token": {"refresh"}}) {
		t.Error("revocation did not send the expected form")
	}
}

func TestOAuthFailuresHideUpstreamDetails(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"invalid grant", `{"error":"invalid_grant","error_description":"sensitive diagnostic"}`, "Connect the Google account again", http.StatusBadRequest},
		{"missing refresh token", `{"access_token":"sensitive diagnostic","expires_in":3600}`, "did not return a refresh token", http.StatusOK},
		{"invalid response", `sensitive diagnostic`, "invalid token response", http.StatusOK},
		{"oversize response", strings.Repeat("x", maxResponseBytes+1), "could not read the Google OAuth response", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			worker := googleOAuth{client: srv.Client(), tokenURL: srv.URL}
			_, err := worker.exchange(t.Context(), &AuthProviderV1ExchangeIn{Registration: testRegistration(worker), Code: "one-time-code"})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "sensitive diagnostic") {
				t.Errorf("unexpected worker error: %v", err)
			}
			if tc.status != http.StatusOK {
				worker.revokeURL = srv.URL
				if result, err := worker.revoke(t.Context(), &AuthProviderV1RevokeIn{Registration: testRegistration(worker), RefreshToken: "refresh"}); err == nil || result != nil {
					t.Error("failed revocation was reported as successful")
				}
			}
		})
	}
}
