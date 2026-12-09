package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMergeRequestUsesExpectedSHA(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		name, body, wantState, wantError string
		status                           int
	}{
		{"merged", `{"state":"merged","merge_commit_sha":"merged-sha"}`, "merged", "", 200},
		{"pending", `{"state":"opened","merge_commit_sha":null}`, "opened", "", 200},
		{"stale head", `{"message":"SHA does not match HEAD"}`, "", "409", 409},
		{"forbidden with 405 in message", `{"message":"no merge access to MR 405"}`, "", "403", 403},
		{"ambiguous response", `{"message":"unknown"}`, "", "incomplete", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPut || r.URL.EscapedPath() != "/api/v4/projects/team%2Fwork/merge_requests/405/merge" {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.EscapedPath())
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["sha"] != sha {
					t.Errorf("merge did not send expected SHA: %v, %v", body, err)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			var in MrMergeIn
			if err := json.Unmarshal([]byte(`{"project":"team/work","iid":405,"expect_sha":"`+sha+`"}`), &in); err != nil {
				t.Fatal(err)
			}
			out, err := opMrMerge(newFake(credFor(srv)), &in)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("merge result = %+v, %v, want error containing %q", out, err, tc.wantError)
				}
			} else if err != nil || out.State != tc.wantState {
				t.Fatalf("merge result = %+v, %v, want state %q", out, err, tc.wantState)
			}
		})
	}
}
