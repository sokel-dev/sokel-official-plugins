package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGitHubAppInstallationAuthentication(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encodedKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	var requestsA, requestsB atomic.Int32
	var failA atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/app/installations/41/access_tokens", "/api/v3/app/installations/42/access_tokens":
			if r.Method != http.MethodPost {
				t.Errorf("unexpected method %s", r.Method)
			}
			verifyAppJWT(t, &key.PublicKey, r.Header.Get("Authorization"))
			counter, pref := &requestsA, "installation-a"
			if strings.Contains(r.URL.Path, "/42/") {
				counter, pref = &requestsB, "installation-b"
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{
				"token": fmt.Sprintf("%s-%d", pref, counter.Add(1)), "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
			})
		case "/api/v3/repos/test/fixture-a":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer installation-a-") {
				t.Errorf("repo A used a different installation")
			}
			if failA.Swap(false) {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		case "/api/v3/repos/test/fixture-b":
			if r.Header.Get("Authorization") != "Bearer installation-b-1" {
				t.Errorf("repo B used a different installation")
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	prev := httpClient
	httpClient = server.Client()
	t.Cleanup(func() { httpClient = prev })

	credential := func(installationID string) *fakeCtx {
		return newFake(map[string]string{
			"base_url": server.URL, "app_issuer": "example-client", "installation_id": installationID, "app_private_key": base64.StdEncoding.EncodeToString(encodedKey),
		})
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := ghCall(credential("41"), http.MethodGet, "/repos/test/fixture-a", nil); err != nil {
				t.Errorf("installation A call failed: %v", err)
			}
		}()
	}
	wg.Wait()
	if requestsA.Load() != 1 {
		t.Errorf("concurrent calls should exchange a single installation token, got %d", requestsA.Load())
	}
	if _, _, err := ghCall(credential("42"), http.MethodGet, "/repos/test/fixture-b", nil); err != nil || requestsB.Load() != 1 {
		t.Errorf("separate installation: exchanges=%d error=%v", requestsB.Load(), err)
	}
	failA.Store(true)
	if _, _, err := ghCall(credential("41"), http.MethodPost, "/repos/test/fixture-a", nil); err == nil || requestsA.Load() != 1 {
		t.Errorf("failed write should invalidate its token without replay: exchanges=%d error=%v", requestsA.Load(), err)
	}
	if _, _, err := ghCall(credential("41"), http.MethodGet, "/repos/test/fixture-a", nil); err != nil || requestsA.Load() != 2 {
		t.Errorf("next call should exchange a fresh token: exchanges=%d error=%v", requestsA.Load(), err)
	}
}

func verifyAppJWT(t *testing.T, key *rsa.PublicKey, authorization string) {
	t.Helper()
	header, _ := strings.CutPrefix(authorization, "Bearer ")
	token := strings.Split(header, ".")
	if len(token) != 3 {
		t.Error("installation exchange did not use an app JWT")
		return
	}
	decode := base64.RawURLEncoding.DecodeString
	claims, _ := decode(token[1])
	var parsed struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
		Expiry int64  `json:"exp"`
	}
	now := time.Now().Unix()
	if err := json.Unmarshal(claims, &parsed); err != nil || parsed.Issuer != "example-client" || parsed.Issued > now || parsed.Expiry <= now || parsed.Expiry > now+600 {
		t.Error("invalid GitHub App claims")
	}
	signature, _ := decode(token[2])
	digest := sha256.Sum256([]byte(token[0] + "." + token[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		t.Errorf("invalid RS256 signature: %v", err)
	}
}
