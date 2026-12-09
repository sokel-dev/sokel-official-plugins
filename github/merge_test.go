package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMergePreservesUpstreamOutcome(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		name    string
		status  int
		body    string
		merged  bool
		wantErr bool
	}{
		{"merged", 200, `{"merged":true,"sha":"merge-commit","message":"Merged"}`, true, false},
		{"stale head", 409, `{"message":"Head branch was modified"}`, false, false},
		{"blocked by repository", 405, `{"message":"Required checks are pending"}`, false, false},
		{"permission error contains PR number", 403, `{"message":"You cannot merge PR 409"}`, false, true},
		{"indeterminate response", 200, `{"message":"Gateway returned an incomplete response"}`, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.URL.Path != "/api/v3/repos/sokel/fixture/pulls/409/merge" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}
				var body map[string]string
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["sha"] != sha {
					t.Errorf("missing expected SHA: %v, %v", body, err)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			ctx := newFake(map[string]string{"token": "fixture", "base_url": srv.URL})
			out, err := opPrMerge(ctx, &PrMergeIn{Repo: "sokel/fixture", Number: 409, ExpectSHA: sha})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected an error for status %d and body %s, got %+v", tc.status, tc.body, out)
				}
				return
			}
			if err != nil || out == nil || out.Merged != tc.merged || strings.TrimSpace(out.Message) == "" {
				t.Fatalf("merge result = %+v, %v", out, err)
			}
			if out.Merged && out.SHA != "merge-commit" {
				t.Fatalf("merge SHA = %q", out.SHA)
			}
		})
	}
}
