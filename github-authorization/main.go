package main

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	_ "embed"
	"encoding/pem"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sokel-dev/sokel-plugin-sdk/plugin"
	"github.com/sokel-dev/sokel-plugin-sdk/sokel"
)

//go:embed plugin.version
var version string

var appSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)

func main() {
	app, err := loadApp()
	if err != nil {
		log.Fatal(err)
	}
	if err := run(app); err != nil {
		log.Fatal(err)
	}
}

func loadApp() (appClient, error) {
	var app appClient
	app.slug = os.Getenv("SOKEL_GITHUB_AUTH_APP_SLUG")
	app.clientID = os.Getenv("SOKEL_GITHUB_AUTH_CLIENT_ID")
	app.secret = os.Getenv("SOKEL_GITHUB_AUTH_CLIENT_SECRET")
	app.callbackURL = os.Getenv("SOKEL_GITHUB_AUTH_REDIRECT_URI")
	appID, err := strconv.ParseInt(os.Getenv("SOKEL_GITHUB_AUTH_APP_ID"), 10, 64)
	if err != nil || appID <= 0 || !appSlug.MatchString(app.slug) || app.clientID == "" || app.secret == "" {
		return app, errors.New("GitHub App ID, slug, client ID and client secret are required")
	}
	callback, err := url.Parse(app.callbackURL)
	if err != nil || callback.Scheme != "https" || callback.Host == "" || callback.User != nil || callback.Path == "" || callback.Fragment != "" || callback.RawQuery != "" {
		return app, errors.New("GitHub App callback must be an HTTPS URL without credentials, query, or fragment")
	}
	app.key, err = parseAppKey(os.Getenv("SOKEL_GITHUB_AUTH_PRIVATE_KEY"))
	if err != nil {
		return app, err
	}
	app.appID = appID
	app.apiURL = "https://api.github.com"
	app.oauthURL = "https://github.com"
	app.http = &http.Client{Timeout: 8 * time.Second}
	return app, nil
}

func parseAppKey(value string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(value))
	if block != nil {
		if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil && key.N.BitLen() >= 2048 {
			return key, nil
		}
		if parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
			if key, ok := parsed.(*rsa.PrivateKey); ok && key.N.BitLen() >= 2048 {
				return key, nil
			}
		}
	}
	return nil, errors.New("GitHub App signing key must be an RSA PEM key of at least 2048 bits")
}

func (a appClient) check(ctx context.Context, in *AuthProviderV1CheckIn) *AuthProviderV1CheckOut {
	result := &AuthProviderV1CheckOut{RegistrationMatches: in.Registration == a.registration()}
	if !result.RegistrationMatches {
		return result
	}
	jwt, err := a.appJWT(time.Now())
	if err != nil {
		return result
	}
	var app struct {
		ID   int64
		Slug string
	}
	result.UpstreamReachable = a.api(ctx, http.MethodGet, "/app", jwt, nil, http.StatusOK, &app) == nil && app.ID == a.appID && app.Slug == a.slug
	return result
}

func run(app appClient) error {
	host := sokel.New(sokel.Config{Endpoint: sokel.EnvOr("ENDPOINT", "http://localhost:8088"), Token: sokel.Env("TOKEN"), Name: "github-authorization"})
	host.SetVersion(strings.TrimSpace(version))
	OnAuthProviderV1Describe(host, func(plugin.Ctx, *AuthProviderV1DescribeIn) (*AuthProviderV1DescribeOut, error) {
		return &AuthProviderV1DescribeOut{Provider: "github", Credentials: true}, nil
	})
	OnAuthProviderV1Check(host, func(ctx plugin.Ctx, in *AuthProviderV1CheckIn) (*AuthProviderV1CheckOut, error) {
		return app.check(ctx, in), nil
	})
	OnAuthProviderV1GithubBegin(host, func(_ plugin.Ctx, in *AuthProviderV1GithubBeginIn) (*AuthProviderV1GithubBeginOut, error) {
		return app.begin(in)
	})
	OnAuthProviderV1GithubExchange(host, func(ctx plugin.Ctx, in *AuthProviderV1GithubExchangeIn) (*AuthProviderV1GithubExchangeOut, error) {
		return app.exchange(ctx, in)
	})
	OnAuthProviderV1GithubRefresh(host, func(ctx plugin.Ctx, in *AuthProviderV1GithubRefreshIn) (*AuthProviderV1GithubRefreshOut, error) {
		return app.refresh(ctx, in)
	})
	OnAuthProviderV1GithubRevoke(host, func(ctx plugin.Ctx, in *AuthProviderV1GithubRevokeIn) (*AuthProviderV1GithubRevokeOut, error) {
		return app.revoke(ctx, in)
	})
	return host.Run()
}
