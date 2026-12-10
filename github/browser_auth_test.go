package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type githubBrowserTestTransport func(*http.Request) (*http.Response, error)

func (f githubBrowserTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestBrowserGitHubAppUsesInstallationRepositoryEndpoints(t *testing.T) {
	ctx := newFake(map[string]string{
		"token": "ghs_fixture", "github_app_repository": "example/demo", "base_url": "https://other.invalid",
	})
	old := httpClient
	requests := 0
	httpClient = &http.Client{Transport: githubBrowserTestTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.URL.Path != "/installation/repositories" {
			t.Errorf("unexpected GitHub endpoint %s", r.URL)
		}
		if r.Header.Get("Authorization") != "Bearer ghs_fixture" {
			t.Error("request did not use the platform-issued installation token")
		}
		return &http.Response{
			StatusCode: http.StatusOK, Header: http.Header{},
			Body: io.NopCloser(strings.NewReader(`{"repositories":[{"full_name":"example/demo"}]}`)),
		}, nil
	})}
	t.Cleanup(func() { httpClient = old })
	health, err := opHealthCheck(ctx, &HealthCheckIn{})
	if err != nil || !health.OK {
		t.Errorf("installation health check failed: %v", err)
	}
	list, err := opReposList(ctx, &ReposListIn{})
	if err != nil || len(list.Repos) != 1 || list.Repos[0].FullName != "example/demo" || requests != 2 {
		t.Fatalf("scoped repository listing failed: %v", err)
	}
}
