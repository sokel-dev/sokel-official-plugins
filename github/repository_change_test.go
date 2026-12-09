package main

import (
	"encoding/json"
	"testing"

	"github.com/sokel-dev/sokel-plugin-sdk/sokel"
)

func TestRepositoryChangeWebhook(t *testing.T) {
	for _, tc := range []struct {
		name, event, action, payload string
		number                       float64
		sha                          string
	}{
		{"new commit", "pull_request", "synchronize", `"pull_request":{"number":7,"head":{"sha":"changed"}}`, 7, "changed"},
		{"review dismissal", "pull_request_review", "dismissed", `"pull_request":{"number":7,"head":{"sha":"reviewed"}}`, 7, "reviewed"},
		{"CI succeeds", "workflow_run", "completed", `"workflow_run":{"head_sha":"tested","conclusion":"success"}`, 0, "tested"},
		{"fork check without PR array", "check_run", "completed", `"check_run":{"head_sha":"tested","pull_requests":[]}`, 0, "tested"},
		{"legacy status without action", "status", "", `"sha":"tested"`, 0, "tested"},
		{"close without merge", "pull_request", "closed", `"pull_request":{"number":7,"head":{"sha":"current"},"merged":false}`, 7, "current"},
		{"issue assignment", "issues", "assigned", `"issue":{"number":3}`, 3, ""},
		{"merge queue checks", "merge_group", "checks_requested", `"merge_group":{"head_sha":"group"}`, 0, "group"},
		{"deployment updated", "deployment_status", "created", `"deployment":{"sha":"deployed"}`, 0, "deployed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := newSource(map[string]string{"repository_changes": "true", "webhook_secret": "test-secret"})
			body := []byte(`{"repository":{"full_name":"sokel/example"},"action":"` + tc.action + `",` + tc.payload + `}`)
			resp := handleWebhook(ctx, &sokel.WebhookRequest{Body: body, Headers: map[string]string{
				"X-GitHub-Event": tc.event, "X-GitHub-Delivery": "delivery-1", "X-Hub-Signature-256": sign("test-secret", body),
			}})
			if resp.Status != 200 || ctx.ids["repository_changed"] != "change:delivery-1" {
				t.Fatalf("delivery response: %d, emitted IDs: %v", resp.Status, ctx.ids)
			}
			if _, merged := ctx.fired["pr_merged"]; merged && tc.action == "closed" {
				t.Fatal("closing without merge emitted the legacy merged event")
			}
			if _, failed := ctx.fired["workflow_failed"]; failed && tc.event == "workflow_run" {
				t.Fatal("success emitted the legacy workflow_failed event")
			}
			raw, _ := json.Marshal(ctx.fired["repository_changed"])
			var change struct {
				Repo, Kind, Action string
				Number             float64 `json:"number"`
				HeadSHA            string  `json:"head_sha"`
				DeliveryID         string  `json:"delivery_id"`
			}
			if err := json.Unmarshal(raw, &change); err != nil || change.Repo != "sokel/example" || change.Kind != tc.event || change.Action != tc.action || change.Number != tc.number || change.HeadSHA != tc.sha || change.DeliveryID != "delivery-1" {
				t.Fatalf("event payload: %s, %v", raw, err)
			}
		})
	}
}

func TestRepositoryChangeNeedsDeliveryAndSignature(t *testing.T) {
	body := []byte(`{"action":"closed","repository":{"full_name":"sokel/example"},"pull_request":{"number":7}}`)
	for _, tc := range []struct {
		secret, delivery string
		status           int
	}{{"", "d1", 401}, {"secret", "", 400}} {
		ctx := newSource(map[string]string{"repository_changes": "true", "webhook_secret": tc.secret})
		resp := handleWebhook(ctx, &sokel.WebhookRequest{Body: body, Headers: map[string]string{
			"X-GitHub-Event": "pull_request", "X-GitHub-Delivery": tc.delivery, "X-Hub-Signature-256": sign(tc.secret, body),
		}})
		if resp.Status != tc.status || len(ctx.fired) != 0 {
			t.Errorf("invalid delivery response: %d events=%v", resp.Status, ctx.ids)
		}
	}
}
