package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type appClient struct {
	appID                               int64
	slug, clientID, secret, callbackURL string
	key                                 *rsa.PrivateKey
	apiURL, oauthURL                    string
	http                                *http.Client
}

var (
	errRegistration = errors.New("GitHub App registration does not match this worker")
	errRepository   = errors.New("GitHub App or user lacks access to the selected repository")
	repoName        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_.-]{1,100}$`)
	pkceChallenge   = regexp.MustCompile(`^[a-zA-Z0-9_-]{43}$`)
	pkceVerifier    = regexp.MustCompile(`^[a-zA-Z0-9._~-]{43,128}$`)
)

func (a appClient) registration() string {
	digest := sha256.Sum256([]byte(a.clientID + "\n" + a.callbackURL))
	return hex.EncodeToString(digest[:])
}

func (a appClient) begin(in *AuthProviderV1GithubBeginIn) (*AuthProviderV1GithubBeginOut, error) {
	if in.Registration != a.registration() {
		return nil, errRegistration
	}
	if in.State == "" || len(in.State) > 4096 || !pkceChallenge.MatchString(in.CodeChallenge) {
		return nil, errors.New("authorization state and S256 PKCE are required")
	}
	params := url.Values{
		"client_id": {a.clientID}, "redirect_uri": {a.callbackURL}, "state": {in.State},
		"code_challenge": {in.CodeChallenge}, "code_challenge_method": {"S256"}, "scope": {"offline_access"},
	}
	return &AuthProviderV1GithubBeginOut{
		URL:        "https://github.com/login/oauth/authorize?" + params.Encode(),
		InstallURL: "https://github.com/apps/" + a.slug + "/installations/new",
	}, nil
}

func validRepo(repo string) bool {
	return repoName.MatchString(repo) && !strings.HasSuffix(repo, "/.") && !strings.HasSuffix(repo, "/..")
}

func (a appClient) exchange(ctx context.Context, in *AuthProviderV1GithubExchangeIn) (*AuthProviderV1GithubExchangeOut, error) {
	if in.Registration != a.registration() {
		return nil, errRegistration
	}
	if !validRepo(in.Repo) || in.Code == "" || len(in.Code) > 2048 || !pkceVerifier.MatchString(in.CodeVerifier) {
		return nil, errors.New("selected repository, authorization code, and PKCE verifier are required")
	}
	tokens, err := a.userTokens(ctx, url.Values{"code": {in.Code}, "code_verifier": {in.CodeVerifier}, "redirect_uri": {a.callbackURL}})
	if err != nil {
		return nil, err
	}
	return a.issue(ctx, tokens, in.Repo, repositoryBinding{})
}

func (a appClient) refresh(ctx context.Context, in *AuthProviderV1GithubRefreshIn) (*AuthProviderV1GithubRefreshOut, error) {
	if in.Registration != a.registration() {
		return nil, errRegistration
	}
	if !validRepo(in.Repo) || !strings.HasPrefix(in.RefreshToken, "ghr_") || len(in.RefreshToken) > 4096 ||
		in.Subject == "" || in.InstallationID == "" || in.RepositoryID == "" {
		return nil, errors.New("a bound user grant and repository are required")
	}
	tokens, err := a.userTokens(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {in.RefreshToken}})
	if err != nil {
		return nil, err
	}
	result, err := a.issue(ctx, tokens, in.Repo, repositoryBinding{in.Subject, in.InstallationID, in.RepositoryID})
	if err != nil {
		return nil, err
	}
	converted := AuthProviderV1GithubRefreshOut(*result)
	return &converted, nil
}

func (a appClient) revoke(ctx context.Context, in *AuthProviderV1GithubRevokeIn) (*AuthProviderV1GithubRevokeOut, error) {
	if in.Registration != a.registration() {
		return nil, errRegistration
	}
	if !strings.HasPrefix(in.AccessToken, "ghs_") || len(in.AccessToken) > 4096 {
		return nil, errors.New("an installation access token is required")
	}
	err := a.api(ctx, http.MethodDelete, "/installation/token", in.AccessToken, nil, http.StatusNoContent, nil)
	// A retry after a successful revocation can reach GitHub with a token it no longer accepts.
	if err != nil && err != githubStatusError(http.StatusUnauthorized) {
		return nil, err
	}
	return &AuthProviderV1GithubRevokeOut{Revoked: true}, nil
}

type userGrant struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Expiry  int    `json:"expires_in"`
	Type    string `json:"token_type"`
}

func (a appClient) userTokens(ctx context.Context, input url.Values) (userGrant, error) {
	input.Set("client_id", a.clientID)
	input.Set("client_secret", a.secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.oauthURL+"/login/oauth/access_token", strings.NewReader(input.Encode()))
	var grant userGrant
	if err != nil {
		return grant, errors.New("invalid GitHub authorization endpoint")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if err := a.readResponse(req, http.StatusOK, 64<<10, &grant); err != nil {
		return grant, err
	}
	if !strings.HasPrefix(grant.Access, "ghu_") || !strings.HasPrefix(grant.Refresh, "ghr_") || grant.Expiry <= 0 || grant.Type != "bearer" {
		return userGrant{}, errors.New("GitHub did not issue an expiring GitHub App user grant")
	}
	return grant, nil
}

type repositoryBinding struct{ subject, installation, repository string }

func (a appClient) issue(ctx context.Context, grant userGrant, repo string, expected repositoryBinding) (*AuthProviderV1GithubExchangeOut, error) {
	var user struct{ ID int64 }
	if err := a.api(ctx, http.MethodGet, "/user", grant.Access, nil, http.StatusOK, &user); err != nil {
		return nil, err
	}
	subject := strconv.FormatInt(user.ID, 10)
	if user.ID <= 0 || (expected.subject != "" && expected.subject != subject) {
		return nil, errRepository
	}
	jwt, err := a.appJWT(time.Now())
	if err != nil {
		return nil, err
	}
	var installation struct {
		ID          int64
		AppID       int64             `json:"app_id"`
		SuspendedAt *time.Time        `json:"suspended_at"`
		Permissions map[string]string `json:"permissions"`
	}
	if err := a.api(ctx, http.MethodGet, "/repos/"+repo+"/installation", jwt, nil, http.StatusOK, &installation); err != nil {
		return nil, err
	}
	installationID := strconv.FormatInt(installation.ID, 10)
	if installation.ID <= 0 || installation.AppID != a.appID || installation.SuspendedAt != nil ||
		(expected.installation != "" && expected.installation != installationID) {
		return nil, errRepository
	}
	repositoryID, err := a.adminRepo(ctx, grant.Access, installationID, repo)
	if err != nil {
		return nil, err
	}
	repository := strconv.FormatInt(repositoryID, 10)
	if expected.repository != "" && expected.repository != repository {
		return nil, errRepository
	}
	permissions := repositoryPermissions(installation.Permissions)
	var issued struct {
		Token       string
		ExpiresAt   time.Time         `json:"expires_at"`
		Permissions map[string]string `json:"permissions"`
	}
	request := struct {
		RepositoryIDs []int64           `json:"repository_ids"`
		Permissions   map[string]string `json:"permissions"`
	}{[]int64{repositoryID}, permissions}
	path := "/app/installations/" + installationID + "/access_tokens"
	if err := a.api(ctx, http.MethodPost, path, jwt, request, http.StatusCreated, &issued); err != nil {
		return nil, err
	}
	expires := time.Until(issued.ExpiresAt)
	if !strings.HasPrefix(issued.Token, "ghs_") || expires < time.Minute || expires > 65*time.Minute {
		return nil, errors.New("GitHub returned an invalid installation token")
	}
	for k, value := range issued.Permissions {
		if permissions[k] != value && !(permissions[k] == "write" && value == "read") {
			return nil, errors.New("GitHub returned additional installation permissions")
		}
	}
	return &AuthProviderV1GithubExchangeOut{AccessToken: issued.Token, RefreshToken: grant.Refresh, ExpiresIn: min(expires.Seconds(), 3600),
		Subject: subject, InstallationID: installationID, RepositoryID: repository, Repo: repo}, nil
}

func repositoryPermissions(offered map[string]string) map[string]string {
	permitted := map[string]string{"metadata": "read"}
	limits := map[string]string{"contents": "write", "issues": "write", "pull_requests": "write", "checks": "read", "statuses": "read", "actions": "read"}
	for name, maximum := range limits {
		if offered[name] == "read" {
			permitted[name] = "read"
		} else if offered[name] == "write" {
			permitted[name] = maximum
		}
	}
	return permitted
}

func (a appClient) adminRepo(ctx context.Context, token, installation, requested string) (int64, error) {
	const pageSize = 100
	const maxPages = 10
	for page := 1; page <= maxPages; page++ {
		var list struct {
			Repositories []struct {
				ID          int64
				FullName    string `json:"full_name"`
				Permissions struct{ Admin bool }
			}
		}
		path := fmt.Sprintf("/user/installations/%s/repositories?per_page=%d&page=%d", installation, pageSize, page)
		if err := a.api(ctx, http.MethodGet, path, token, nil, http.StatusOK, &list); err != nil {
			return 0, err
		}
		for _, repo := range list.Repositories {
			if strings.EqualFold(repo.FullName, requested) {
				if repo.ID <= 0 || !repo.Permissions.Admin {
					return 0, errRepository
				}
				return repo.ID, nil
			}
		}
		if len(list.Repositories) < pageSize {
			return 0, errRepository
		}
	}
	return 0, errors.New("GitHub App repository check exceeded its pagination budget")
}

func (a appClient) api(ctx context.Context, method, path, token string, input any, success int, out any) error {
	var body io.Reader
	if input != nil {
		data, err := json.Marshal(input)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.apiURL+path, body)
	if err != nil {
		return errors.New("invalid GitHub API request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return a.readResponse(req, success, 4<<20, out)
}

type githubStatusError int

func (e githubStatusError) Error() string {
	return fmt.Sprintf("GitHub rejected the authorization request (HTTP %d)", e)
}

func (a appClient) readResponse(req *http.Request, success int, limit int64, out any) error {
	client := *a.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("could not contact GitHub")
	}
	defer resp.Body.Close()
	if resp.StatusCode != success {
		return githubStatusError(resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || int64(len(data)) > limit || json.Unmarshal(data, out) != nil {
		return errors.New("GitHub returned an invalid authorization response")
	}
	return nil
}

func (a appClient) appJWT(now time.Time) (string, error) {
	claims := struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}{a.clientID, now.Add(-time.Minute).Unix(), now.Add(8 * time.Minute).Unix()}
	data, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	header := encode([]byte(`{"alg":"RS256","typ":"JWT"}`))
	unsigned := header + "." + encode(data)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", errors.New("could not sign the GitHub App request")
	}
	return unsigned + "." + encode(signature), nil
}
