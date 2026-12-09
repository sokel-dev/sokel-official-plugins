package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

const (
	googleConsentURL = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL   = "https://oauth2.googleapis.com/token"
	googleRevokeURL  = "https://oauth2.googleapis.com/revoke"
	maxResponseBytes = 64 << 10
)

type googleOAuth struct {
	clientID, clientSecret, redirectURI string
	tokenURL, revokeURL                 string
	client                              *http.Client
	loginVerifier                       *oidc.IDTokenVerifier
}

var errOAuthRegistration = errors.New("Google OAuth client registration does not match this worker")

func (g googleOAuth) matchesRegistration(registration string) bool {
	digest := sha256.Sum256([]byte(g.clientID + "\n" + g.redirectURI))
	return registration == hex.EncodeToString(digest[:])
}

func (g googleOAuth) check(ctx context.Context, registration string) *AuthProviderV1CheckOut {
	result := &AuthProviderV1CheckOut{RegistrationMatches: g.matchesRegistration(registration)}
	if !result.RegistrationMatches {
		return result
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, g.tokenURL, strings.NewReader("grant_type=authorization_code"))
	if err != nil {
		return result
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := g.client.Do(request)
	if err != nil {
		return result
	}
	defer response.Body.Close()
	var failure struct{ Error string }
	result.UpstreamReachable = (response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnauthorized) &&
		json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&failure) == nil && failure.Error != ""
	return result
}

func newGoogleOAuth(clientID, clientSecret, redirectURI string) (googleOAuth, error) {
	if strings.TrimSpace(clientID) == "" || strings.TrimSpace(clientSecret) == "" || !validRedirectURI(redirectURI) {
		return googleOAuth{}, errors.New("set the Google OAuth client ID, client secret, and registered callback URL")
	}
	worker := googleOAuth{
		clientID: clientID, clientSecret: clientSecret, redirectURI: redirectURI,
		tokenURL: googleTokenURL, revokeURL: googleRevokeURL,
		client: &http.Client{
			Timeout: 12 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	worker.loginVerifier = oidc.NewVerifier(googleLoginIssuer, oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), worker.client), googleLoginKeys), &oidc.Config{ClientID: clientID})
	return worker, nil
}

func validRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}

func (g googleOAuth) begin(in *AuthProviderV1BeginIn) (*AuthProviderV1BeginOut, error) {
	if !g.matchesRegistration(in.Registration) {
		return nil, errOAuthRegistration
	}
	scopes := strings.Join(strings.Fields(in.Scopes), " ")
	if in.State == "" || scopes == "" {
		return nil, errors.New("authorization state and scopes are required")
	}
	query := url.Values{
		"client_id": {g.clientID}, "redirect_uri": {g.redirectURI}, "response_type": {"code"},
		"scope": {scopes}, "state": {in.State}, "access_type": {"offline"}, "prompt": {"consent"},
	}
	if in.CodeChallenge != "" {
		query.Set("code_challenge", in.CodeChallenge)
		query.Set("code_challenge_method", "S256")
	}
	return &AuthProviderV1BeginOut{URL: googleConsentURL + "?" + query.Encode()}, nil
}

func (g googleOAuth) exchange(ctx context.Context, in *AuthProviderV1ExchangeIn) (*AuthProviderV1ExchangeOut, error) {
	if !g.matchesRegistration(in.Registration) {
		return nil, errOAuthRegistration
	}
	token, err := g.requestToken(ctx, g.codeForm(in.Code, in.CodeVerifier))
	if err != nil {
		return nil, err
	}
	if token.RefreshToken == "" {
		return nil, errors.New("Google did not return a refresh token. Connect the Google account again")
	}
	return &token, nil
}

func (g googleOAuth) refresh(ctx context.Context, in *AuthProviderV1RefreshIn) (*AuthProviderV1RefreshOut, error) {
	if !g.matchesRegistration(in.Registration) {
		return nil, errOAuthRegistration
	}
	token, err := g.requestToken(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {in.RefreshToken}})
	if err != nil {
		return nil, err
	}
	refreshed := AuthProviderV1RefreshOut(token)
	return &refreshed, nil
}

func (g googleOAuth) revoke(ctx context.Context, in *AuthProviderV1RevokeIn) (*AuthProviderV1RevokeOut, error) {
	if !g.matchesRegistration(in.Registration) {
		return nil, errOAuthRegistration
	}
	if _, err := g.postForm(ctx, g.revokeURL, url.Values{"token": {in.RefreshToken}}); err != nil {
		return nil, err
	}
	return &AuthProviderV1RevokeOut{Revoked: true}, nil
}

func (g googleOAuth) requestToken(ctx context.Context, form url.Values) (AuthProviderV1ExchangeOut, error) {
	data, err := g.postTokenForm(ctx, form)
	if err != nil {
		return AuthProviderV1ExchangeOut{}, err
	}
	var response struct {
		AccessToken  string  `json:"access_token"`
		RefreshToken string  `json:"refresh_token"`
		ExpiresIn    float64 `json:"expires_in"`
		Scope        string  `json:"scope"`
	}
	if err := json.Unmarshal(data, &response); err != nil || response.AccessToken == "" || response.ExpiresIn <= 0 {
		return AuthProviderV1ExchangeOut{}, errors.New("Google returned an invalid token response")
	}
	return AuthProviderV1ExchangeOut{
		AccessToken: response.AccessToken, RefreshToken: response.RefreshToken,
		ExpiresIn: response.ExpiresIn, Scopes: response.Scope,
	}, nil
}

func (g googleOAuth) codeForm(code, verifier string) url.Values {
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {g.redirectURI}}
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	return form
}

func (g googleOAuth) postTokenForm(ctx context.Context, form url.Values) ([]byte, error) {
	form.Set("client_id", g.clientID)
	form.Set("client_secret", g.clientSecret)
	return g.postForm(ctx, g.tokenURL, form)
}

func (g googleOAuth) postForm(ctx context.Context, endpoint string, form url.Values) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, errors.New("could not build the Google OAuth request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := g.client.Do(request)
	if err != nil {
		return nil, errors.New("could not reach Google OAuth")
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return nil, errors.New("could not read the Google OAuth response")
	}
	if response.StatusCode != http.StatusOK {
		var failure struct{ Error string }
		if json.Unmarshal(data, &failure) == nil && failure.Error == "invalid_grant" {
			return nil, errors.New("Google rejected this grant. Connect the Google account again")
		}
		return nil, fmt.Errorf("Google OAuth returned HTTP %d", response.StatusCode)
	}
	return data, nil
}
