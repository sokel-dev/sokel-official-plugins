package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const installationCacheSize = 128

type installationKey struct {
	base, issuer, id string
	privateKey       [32]byte
}

type installationToken struct {
	Token  string    `json:"token"`
	Expiry time.Time `json:"expires_at"`
}

type installationRefresh struct {
	done chan struct{}
	installationToken
	err error
}

var appTokens = struct {
	sync.Mutex
	entries map[installationKey]*installationRefresh
}{entries: make(map[installationKey]*installationRefresh)}

func usesGitHubApp(cred Cred) bool {
	return strings.TrimSpace(cred.AppIssuer) != "" || strings.TrimSpace(cred.InstallationID) != "" || strings.TrimSpace(cred.AppPrivateKey) != ""
}

func appKey(cred Cred) installationKey {
	return installationKey{
		base: restBase(cred), issuer: strings.TrimSpace(cred.AppIssuer), id: strings.TrimSpace(cred.InstallationID),
		privateKey: sha256.Sum256([]byte(strings.TrimSpace(cred.AppPrivateKey))),
	}
}

func getInstallationToken(ctx context.Context, cred Cred) (string, error) {
	k := appKey(cred)
	id, err := strconv.ParseUint(k.id, 10, 64)
	if err != nil || id == 0 || k.issuer == "" || strings.TrimSpace(cred.AppPrivateKey) == "" {
		return "", fmt.Errorf("GitHub App credentials need an issuer, a numeric installation ID and a private key")
	}
	if strings.TrimSpace(cred.Token) != "" {
		return "", fmt.Errorf("configure either a personal access token or a GitHub App installation")
	}
	base, err := url.Parse(k.base)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return "", fmt.Errorf("GitHub App authentication requires an HTTPS GitHub API address")
	}
	k.id = strconv.FormatUint(id, 10)
	appTokens.Lock()
	if entry := appTokens.entries[k]; entry != nil {
		if entry.done != nil {
			wait := entry.done
			appTokens.Unlock()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-wait:
				return entry.Token, entry.err
			}
		}
		if entry.Expiry.After(time.Now().Add(time.Minute)) {
			token := entry.Token
			appTokens.Unlock()
			return token, nil
		}
		delete(appTokens.entries, k)
	}
	if len(appTokens.entries) >= installationCacheSize {
		var earliest installationKey
		var expiry time.Time
		for key, entry := range appTokens.entries {
			if entry.done == nil && (expiry.IsZero() || entry.Expiry.Before(expiry)) {
				earliest, expiry = key, entry.Expiry
			}
		}
		if expiry.IsZero() {
			appTokens.Unlock()
			return "", fmt.Errorf("GitHub App authentication is busy; retry shortly")
		}
		delete(appTokens.entries, earliest)
	}
	entry := &installationRefresh{done: make(chan struct{})}
	appTokens.entries[k] = entry
	appTokens.Unlock()

	result, err := exchangeInstallationToken(ctx, k, cred.AppPrivateKey)
	appTokens.Lock()
	entry.installationToken, entry.err = result, err
	close(entry.done)
	entry.done = nil
	if err != nil {
		delete(appTokens.entries, k)
	}
	appTokens.Unlock()
	return result.Token, err
}

// Invalidate only the token that GitHub rejected. Other installations and tokens refreshed
// by a concurrent request keep their cache entries. The caller decides whether to retry.
func invalidateInstallationToken(cred Cred, token string) {
	if !usesGitHubApp(cred) {
		return
	}
	k := appKey(cred)
	id, _ := strconv.ParseUint(k.id, 10, 64)
	k.id = strconv.FormatUint(id, 10)
	appTokens.Lock()
	defer appTokens.Unlock()
	if entry := appTokens.entries[k]; entry != nil && entry.done == nil && entry.Token == token {
		delete(appTokens.entries, k)
	}
}

func exchangeInstallationToken(ctx context.Context, k installationKey, privateKey string) (installationToken, error) {
	var out installationToken
	jwt, err := signAppJWT(k.issuer, privateKey, time.Now())
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.base+"/app/installations/"+k.id+"/access_tokens", nil)
	if err != nil {
		return out, fmt.Errorf("invalid GitHub App token endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", githubAPIVersion)
	client := *httpClient
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("request GitHub App installation token: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return out, fmt.Errorf("GitHub rejected the installation token exchange (HTTP %d)", resp.StatusCode)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out)
	if err != nil || strings.TrimSpace(out.Token) == "" || !out.Expiry.After(time.Now().Add(time.Minute)) {
		return installationToken{}, fmt.Errorf("GitHub returned an invalid or expiring installation token")
	}
	return out, nil
}

func signAppJWT(issuer, privateKey string, now time.Time) (string, error) {
	keyText := strings.TrimSpace(privateKey)
	block, _ := pem.Decode([]byte(keyText))
	if block == nil {
		if decoded, err := base64.StdEncoding.DecodeString(keyText); err == nil {
			block, _ = pem.Decode(decoded)
		}
	}
	if block == nil {
		return "", fmt.Errorf("GitHub App private key must be PEM or base64-encoded PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
		if err != nil || key == nil {
			return "", fmt.Errorf("GitHub App private key must be an RSA key")
		}
	}
	encode := base64.RawURLEncoding.EncodeToString
	claims, err := json.Marshal(struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}{issuer, now.Add(-time.Minute).Unix(), now.Add(9 * time.Minute).Unix()})
	if err != nil {
		return "", err
	}
	unsigned := encode([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + encode(claims)
	digest := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign GitHub App JWT: %w", err)
	}
	return unsigned + "." + encode(sig), nil
}
