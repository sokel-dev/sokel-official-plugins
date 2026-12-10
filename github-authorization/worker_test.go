package main

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBeginBindsOAuthToSokelState(t *testing.T) {
	app := appClient{slug: "sokel-test-app", clientID: "test-client", callbackURL: "https://sokel.example/oauth/callback"}
	challenge := strings.Repeat("a", 43)
	result, err := app.begin(&AuthProviderV1GithubBeginIn{Registration: app.registration(), State: "signed-state", CodeChallenge: challenge})
	if err != nil {
		t.Fatal(err)
	}
	link, err := url.Parse(result.URL)
	if err != nil {
		t.Fatal(err)
	}
	q := link.Query()
	if link.Host != "github.com" || link.Path != "/login/oauth/authorize" || q.Get("state") != "signed-state" ||
		q.Get("code_challenge") != challenge || q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != app.callbackURL ||
		q.Get("scope") != "offline_access" || result.InstallURL != "https://github.com/apps/sokel-test-app/installations/new" {
		t.Fatal("unexpected consent or installation URL")
	}
	if _, err := app.begin(&AuthProviderV1GithubBeginIn{Registration: "wrong", State: "signed-state", CodeChallenge: challenge}); err == nil {
		t.Fatal("mismatched client registration reached GitHub authorization")
	}
}

func TestInstallationTokenIsScopedAndPermissionsAreRechecked(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var denied, switchedInstallation, switchedUser atomic.Bool
	var minted atomic.Int64
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login/oauth/access_token":
			if r.Method != http.MethodPost || r.ParseForm() != nil || r.Form.Get("client_secret") != "local-fixture-secret" {
				t.Error("incorrect OAuth exchange request")
			}
			if r.Form.Get("grant_type") == "refresh_token" {
				if r.Form.Get("refresh_token") != "ghr_test" {
					t.Error("wrong rotating user grant")
				}
			} else if r.Form.Get("code") != "fixture-code" || r.Form.Get("code_verifier") != strings.Repeat("b", 43) {
				t.Error("authorization code was not bound to PKCE")
			}
			fmt.Fprint(w, `{"access_token":"ghu_test","refresh_token":"ghr_test","expires_in":28800,"token_type":"bearer"}`)
		case "/repos/example/project/installation":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") {
				t.Error("installation lookup omitted GitHub App signature")
			}
			id := 11
			if switchedInstallation.Load() {
				id = 12
			}
			fmt.Fprintf(w, `{"id":%d,"app_id":101,"permissions":{"contents":"write","checks":"write","secrets":"write"}}`, id)
		case "/user":
			if r.Header.Get("Authorization") != "Bearer ghu_test" {
				t.Error("identity lookup used wrong token")
			}
			if switchedUser.Load() {
				fmt.Fprint(w, `{"id":124}`)
				return
			}
			fmt.Fprint(w, `{"id":123}`)
		case "/user/installations/11/repositories":
			if r.Header.Get("Authorization") != "Bearer ghu_test" {
				t.Error("repository proof must use the user's token")
			}
			fmt.Fprintf(w, `{"repositories":[{"id":12,"full_name":"example/other","permissions":{"admin":true}},{"id":42,"full_name":"example/project","permissions":{"admin":%t}}]}`, !denied.Load())
		case "/app/installations/11/access_tokens":
			var input struct {
				RepositoryIDs []int64           `json:"repository_ids"`
				Permissions   map[string]string `json:"permissions"`
			}
			if r.Method != http.MethodPost || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ey") ||
				json.NewDecoder(r.Body).Decode(&input) != nil || len(input.RepositoryIDs) != 1 || input.RepositoryIDs[0] != 42 ||
				input.Permissions["contents"] != "write" || input.Permissions["checks"] != "read" || input.Permissions["secrets"] != "" {
				t.Errorf("installation token request broadened access: %+v", input)
			}
			minted.Add(1)
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"token":"ghs_test","expires_at":%q,"permissions":{"contents":"write","checks":"read","metadata":"read"}}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
		default:
			t.Errorf("unexpected GitHub API path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer service.Close()
	app := appClient{appID: 101, clientID: "test-client", secret: "local-fixture-secret", callbackURL: "https://sokel.example/oauth/callback",
		apiURL: service.URL, oauthURL: service.URL, key: key, http: service.Client()}
	registration := app.registration()
	grant, err := app.exchange(t.Context(), &AuthProviderV1GithubExchangeIn{Registration: registration, Repo: "example/project", Code: "fixture-code", CodeVerifier: strings.Repeat("b", 43)})
	if err != nil || grant.AccessToken != "ghs_test" || grant.RefreshToken != "ghr_test" || grant.InstallationID != "11" || grant.RepositoryID != "42" || grant.Subject != "123" || minted.Load() != 1 {
		t.Fatalf("expected a verified repository connection, issued %d installations, error %v", minted.Load(), err)
	}
	renewal := &AuthProviderV1GithubRefreshIn{Registration: registration, Repo: grant.Repo, Subject: grant.Subject, RefreshToken: grant.RefreshToken, InstallationID: grant.InstallationID, RepositoryID: grant.RepositoryID}
	if renewalResult, err := app.refresh(t.Context(), renewal); err != nil || renewalResult.AccessToken != "ghs_test" || minted.Load() != 2 {
		t.Fatalf("authorized renewal failed: %v", err)
	}
	for _, change := range []*atomic.Bool{&denied, &switchedInstallation, &switchedUser} {
		change.Store(true)
		if _, err := app.refresh(t.Context(), renewal); err == nil || minted.Load() != 2 {
			t.Fatal("issuer minted an installation token after permission, installation or user changed")
		}
		change.Store(false)
	}
}

func TestRevokeInstallationTokenIsSafeToRetry(t *testing.T) {
	var calls atomic.Int32
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/installation/token" || r.Header.Get("Authorization") != "Bearer ghs_fixture" {
			t.Error("revocation sent the wrong token or request")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer service.Close()
	app := appClient{apiURL: service.URL, http: service.Client()}
	in := &AuthProviderV1GithubRevokeIn{Registration: app.registration(), AccessToken: "ghs_fixture"}
	for i := 0; i < 2; i++ {
		out, err := app.revoke(t.Context(), in)
		if err != nil || !out.Revoked {
			t.Fatalf("disconnect attempt %d: %v", i+1, err)
		}
	}
}
