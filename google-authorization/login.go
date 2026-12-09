package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
)

const (
	googleLoginIssuer = "https://accounts.google.com"
	googleLoginKeys   = "https://www.googleapis.com/oauth2/v3/certs"
)

var errGoogleIdentity = errors.New("Google sign-in did not return a verified identity for this attempt")

func (g googleOAuth) loginBegin(in *AuthProviderV1LoginBeginIn) (*AuthProviderV1LoginBeginOut, error) {
	if !g.matchesRegistration(in.Registration) {
		return nil, errOAuthRegistration
	}
	if in.State == "" || in.Nonce == "" || in.CodeChallenge == "" {
		return nil, errGoogleIdentity
	}
	q := url.Values{
		"client_id": {g.clientID}, "redirect_uri": {g.redirectURI}, "response_type": {"code"},
		"scope": {"openid email profile"}, "state": {in.State}, "nonce": {in.Nonce},
		"code_challenge": {in.CodeChallenge}, "code_challenge_method": {"S256"},
	}
	return &AuthProviderV1LoginBeginOut{URL: googleConsentURL + "?" + q.Encode()}, nil
}

func (g googleOAuth) loginExchange(ctx context.Context, in *AuthProviderV1LoginExchangeIn) (*AuthProviderV1LoginExchangeOut, error) {
	if !g.matchesRegistration(in.Registration) {
		return nil, errOAuthRegistration
	}
	if in.Code == "" || in.CodeVerifier == "" || in.Nonce == "" || g.loginVerifier == nil {
		return nil, errGoogleIdentity
	}
	data, err := g.postTokenForm(ctx, g.codeForm(in.Code, in.CodeVerifier))
	if err != nil {
		return nil, err
	}
	var response struct {
		IDToken string `json:"id_token"`
	}
	if json.Unmarshal(data, &response) != nil || response.IDToken == "" {
		return nil, errGoogleIdentity
	}
	token, err := g.loginVerifier.Verify(ctx, response.IDToken)
	if err != nil || token.Subject == "" || token.Nonce != in.Nonce {
		return nil, errGoogleIdentity
	}
	var claims struct {
		Email     string          `json:"email"`
		Verified  json.RawMessage `json:"email_verified"`
		Hosted    string          `json:"hd"`
		Presenter string          `json:"azp"`
		Name      string          `json:"name"`
	}
	if token.Claims(&claims) != nil || len(token.Audience) != 1 || claims.Presenter != "" && claims.Presenter != g.clientID || claims.Email == "" {
		return nil, errGoogleIdentity
	}
	if in.HostedDomain != "" && !strings.EqualFold(in.HostedDomain, claims.Hosted) {
		return nil, errGoogleIdentity
	}
	_, domain, _ := strings.Cut(strings.ToLower(claims.Email), "@")
	// Google is authoritative for Gmail and for email addresses in the verified Workspace.
	verified := (string(claims.Verified) == "true" || string(claims.Verified) == `"true"`) &&
		(domain == "gmail.com" || domain != "" && strings.EqualFold(domain, claims.Hosted))
	return &AuthProviderV1LoginExchangeOut{Subject: token.Subject, Email: claims.Email, Name: claims.Name, EmailVerified: verified}, nil
}
