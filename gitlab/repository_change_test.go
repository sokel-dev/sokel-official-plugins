package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/sokel-dev/sokel-plugin-sdk/sokel"
)

func TestGitLabRepositoryChangeSignedDelivery(t *testing.T) {
	body := []byte(`{"project":{"path_with_namespace":"team/work"},"object_attributes":{"status":"success","sha":"commit"},"merge_request":{"iid":5}}`)
	key := []byte("test signing material")
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, key)
	mac.Write(append([]byte("receipt-1."+timestamp+"."), body...))
	signature := "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	for _, tc := range []struct {
		name, sig, id string
		status        int
	}{
		{"signed", signature, "receipt-1", 200},
		{"same id redelivery", signature, "receipt-1", 200},
		{"tampered id", signature, "receipt-2", 401},
		{"no signing header downgrades nothing", "", "receipt-1", 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotID string
			var payload any
			ctx := &fakeSourceCtx{fakeCtx: newFake(map[string]string{
				"repository_changes": "true", "webhook_signing_token": "whsec_" + base64.StdEncoding.EncodeToString(key), "webhook_secret": "legacy",
			}), onTrigger: func(event, id string) {
				if event == "repository_changed" {
					gotID = id
				}
			}, onPayload: func(event string, value any) {
				if event == "repository_changed" {
					payload = value
				}
			}}
			resp := handleWebhook(ctx, &sokel.WebhookRequest{Body: body, Headers: map[string]string{
				"X-Gitlab-Event": "Pipeline Hook", "X-Gitlab-Token": "legacy", "webhook-id": tc.id, "webhook-timestamp": timestamp, "webhook-signature": tc.sig,
			}})
			if resp.Status != tc.status {
				t.Fatalf("HTTP status = %d, want %d", resp.Status, tc.status)
			}
			if tc.status == 200 {
				raw, _ := json.Marshal(payload)
				var change map[string]any
				if err := json.Unmarshal(raw, &change); err != nil || gotID != "change:receipt-1" || change["project"] != "team/work" || change["iid"] != float64(5) || change["head_sha"] != "commit" {
					t.Errorf("change = %s, event id = %q, error = %v", raw, gotID, err)
				}
			} else if gotID != "" {
				t.Errorf("invalid signature emitted %q", gotID)
			}
		})
	}
}

func TestGitLabLegacyRepositoryChangeDeliveryIdentity(t *testing.T) {
	body := []byte(`{"project":{"path_with_namespace":"team/work"},"object_attributes":{"iid":5,"action":"reopen"}}`)
	changed := []byte(`{"project":{"path_with_namespace":"team/work"},"object_attributes":{"iid":5,"action":"update"}}`)
	deliver := func(payload []byte, secret, header, event string) (int, string) {
		t.Helper()
		var eventID string
		ctx := &fakeSourceCtx{fakeCtx: newFake(map[string]string{
			"repository_changes": "true",
			"webhook_secret":     "test-secret",
		}), onTrigger: func(kind, id string) {
			if kind == "repository_changed" {
				eventID = id
			}
		}}
		response := handleWebhook(ctx, &sokel.WebhookRequest{Body: payload, Headers: map[string]string{
			"X-Gitlab-Event": event, "X-Gitlab-Token": secret, "Idempotency-Key": header,
		}})
		return response.Status, eventID
	}

	status, id := deliver(body, "test-secret", "", "Issue Hook")
	if status != 200 || id == "" {
		t.Fatalf("authenticated legacy delivery = %d, %q; want 200 and a delivery identity", status, id)
	}
	if status, repeat := deliver(body, "test-secret", "", "Issue Hook"); status != 200 || repeat != id {
		t.Errorf("legacy redelivery = %d, %q; want 200 and %q", status, repeat, id)
	}
	if _, different := deliver(changed, "test-secret", "", "Issue Hook"); different == "" || different == id {
		t.Errorf("changed payload reused delivery identity %q", different)
	}
	if _, different := deliver(body, "test-secret", "", "Merge Request Hook"); different == "" || different == id {
		t.Errorf("different event type reused delivery identity %q", different)
	}
	if status, upstreamID := deliver(body, "test-secret", "provider-id", "Issue Hook"); status != 200 || upstreamID != "change:provider-id" {
		t.Errorf("upstream delivery identity = %d, %q", status, upstreamID)
	}
	if status, invalid := deliver(body, "wrong-secret", "", "Issue Hook"); status != 401 || invalid != "" {
		t.Errorf("unauthenticated legacy delivery = %d, %q", status, invalid)
	}
}
