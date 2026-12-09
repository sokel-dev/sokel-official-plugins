package main

import (
	_ "embed"
	"log"
	"os"

	"github.com/sokel-dev/sokel-plugin-sdk/plugin"
	"github.com/sokel-dev/sokel-plugin-sdk/sokel"
)

//go:embed docs/google-authorization.md
var usageDoc string

func main() {
	worker, err := newGoogleOAuth(
		os.Getenv("SOKEL_GOOGLE_AUTH_CLIENT_ID"),
		os.Getenv("SOKEL_GOOGLE_AUTH_CLIENT_SECRET"),
		os.Getenv("SOKEL_GOOGLE_AUTH_REDIRECT_URI"),
	)
	if err != nil {
		log.Fatal(err)
	}
	if err := runWorker(worker); err != nil {
		log.Fatal(err)
	}
}

func runWorker(worker googleOAuth) error {
	p := sokel.New(sokel.Config{Endpoint: sokel.EnvOr("ENDPOINT", "http://localhost:8088"), Token: sokel.Env("TOKEN"), Name: "google-authorization"})
	p.SetVersion("0.2.0")
	p.SetDoc(usageDoc, "")
	OnAuthProviderV1Describe(p, func(plugin.Ctx, *AuthProviderV1DescribeIn) (*AuthProviderV1DescribeOut, error) {
		return &AuthProviderV1DescribeOut{Provider: "google", Login: true, Credentials: true}, nil
	})
	OnAuthProviderV1Check(p, func(ctx plugin.Ctx, in *AuthProviderV1CheckIn) (*AuthProviderV1CheckOut, error) {
		return worker.check(ctx, in.Registration), nil
	})
	OnAuthProviderV1Begin(p, func(_ plugin.Ctx, in *AuthProviderV1BeginIn) (*AuthProviderV1BeginOut, error) {
		return worker.begin(in)
	})
	OnAuthProviderV1Exchange(p, func(ctx plugin.Ctx, in *AuthProviderV1ExchangeIn) (*AuthProviderV1ExchangeOut, error) {
		return worker.exchange(ctx, in)
	})
	OnAuthProviderV1Refresh(p, func(ctx plugin.Ctx, in *AuthProviderV1RefreshIn) (*AuthProviderV1RefreshOut, error) {
		return worker.refresh(ctx, in)
	})
	OnAuthProviderV1Revoke(p, func(ctx plugin.Ctx, in *AuthProviderV1RevokeIn) (*AuthProviderV1RevokeOut, error) {
		return worker.revoke(ctx, in)
	})
	OnAuthProviderV1LoginBegin(p, func(_ plugin.Ctx, in *AuthProviderV1LoginBeginIn) (*AuthProviderV1LoginBeginOut, error) {
		return worker.loginBegin(in)
	})
	OnAuthProviderV1LoginExchange(p, func(ctx plugin.Ctx, in *AuthProviderV1LoginExchangeIn) (*AuthProviderV1LoginExchangeOut, error) {
		return worker.loginExchange(ctx, in)
	})
	return p.Run()
}
