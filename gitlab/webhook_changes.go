package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/sokel-dev/sokel-plugin-sdk/sokel"
)

func validWebhookSignature(req *sokel.WebhookRequest, signingToken string) bool {
	encodedKey, prefixed := strings.CutPrefix(signingToken, "whsec_")
	key, keyErr := base64.StdEncoding.DecodeString(encodedKey)
	delivery := req.Header("webhook-id")
	timestamp := req.Header("webhook-timestamp")
	seconds, timeErr := strconv.ParseInt(timestamp, 10, 64)
	if !prefixed || keyErr != nil || len(key) == 0 || delivery == "" || len(delivery) > 128 || timeErr != nil {
		return false
	}
	if age := time.Since(time.Unix(seconds, 0)); age < -5*time.Minute || age > 5*time.Minute {
		return false
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(delivery + "." + timestamp + "."))
	mac.Write(req.Body)
	digest := mac.Sum(nil)
	for _, signature := range strings.Fields(req.Header("webhook-signature")) {
		if encoded, known := strings.CutPrefix(signature, "v1,"); known {
			if decoded, err := base64.StdEncoding.DecodeString(encoded); err == nil && hmac.Equal(decoded, digest) {
				return true
			}
		}
	}
	return false
}

func emitRepositoryChange(ctx sokel.WebhookCtx, req *sokel.WebhookRequest, event, project string, authenticated bool, body map[string]any) *sokel.WebhookResponse {
	attrs, _ := body["object_attributes"].(map[string]any)
	change := RepositoryChangedEvent{Project: project, Action: str(attrs, "action")}
	switch event {
	case "Issue Hook":
		change.Kind = "issue"
		change.Iid = num(attrs, "iid")
	case "Merge Request Hook":
		change.Kind = "merge_request"
		change.Iid = num(attrs, "iid")
		change.HeadSHA = nestedStr(attrs, "last_commit", "id")
	case "Pipeline Hook":
		change.Kind = "pipeline"
		change.Action = str(attrs, "status")
		change.HeadSHA = str(attrs, "sha")
		mr, _ := body["merge_request"].(map[string]any)
		change.Iid = num(mr, "iid")
	case "Release Hook":
		change.Kind = "release"
		change.Action = defStr(str(body, "action"), change.Action)
	case "Deployment Hook":
		change.Kind = "deployment"
		change.Action = str(body, "status")
		change.HeadSHA = str(body, "commit_sha")
	default:
		return nil
	}
	if !authenticated {
		response := sokel.Text(401, "project change signals require webhook authentication")
		return &response
	}
	change.DeliveryID = defStr(strings.TrimSpace(req.Header("webhook-id")), strings.TrimSpace(req.Header("Idempotency-Key")))
	if len(change.DeliveryID) > 128 || project == "" {
		response := sokel.Text(400, "project change signals require a project and a valid delivery ID")
		return &response
	}
	if change.DeliveryID == "" {
		// Older GitLab releases authenticate the webhook with a shared secret but
		// send no stable delivery ID. Identical payloads signal the same reread.
		digest := sha256.New()
		digest.Write([]byte(event + "\x00"))
		digest.Write(req.Body)
		change.DeliveryID = "legacy-sha256:" + hex.EncodeToString(digest.Sum(nil))
	}
	if err := TriggerRepositoryChanged(ctx, "change:"+change.DeliveryID, &change); err != nil {
		response := sokel.Text(503, "project change could not be accepted; redeliver the event")
		return &response
	}
	return nil
}
