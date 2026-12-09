package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

const signalSHA = "0123456789abcdef0123456789abcdef01234567"

func TestPRSignalsPreserveCommitAndPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer fixture" || r.URL.Query().Get("page") != "2" || r.URL.Query().Get("per_page") != "50" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
		}
		w.Header().Set("Link", `<https://api.github.example/paged?page=3>; rel="next"`)
		switch r.URL.Path {
		case "/api/v3/repos/sokel/fixture/pulls/42/reviews":
			_, _ = w.Write([]byte(`[{"id":9007199254740993,"state":"DISMISSED","commit_id":"older","user":{"login":"reviewer"}},{"id":2,"state":"PENDING","submitted_at":null}]`))
		case "/api/v3/repos/sokel/fixture/commits/" + signalSHA + "/check-runs":
			if r.URL.Query().Get("filter") != "latest" {
				t.Errorf("missing filter on %s", r.URL)
			}
			_, _ = w.Write([]byte(`{"total_count":77,"check_runs":[{"id":11,"name":"build","status":"in_progress","conclusion":null,"app":{"id":30,"slug":"builder"}}]}`))
		case "/api/v3/repos/sokel/fixture/commits/" + signalSHA + "/statuses":
			_, _ = w.Write([]byte(`[{"id":9,"context":"ci","state":"failure","creator":{"login":"builder"}},{"id":8,"context":"ci","state":"success"}]`))
		default:
			t.Errorf("unexpected path: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := newFake(map[string]string{"token": "fixture", "base_url": srv.URL})
	const repo = "sokel/fixture"
	t.Run("reviews retain dismissal and exact ID", func(t *testing.T) {
		got, err := opPrReviewsList(ctx, &PrReviewsListIn{Repo: repo, Number: 42, Page: 2})
		if err != nil || !got.HasMore || got.Count != 2 || got.Reviews[0].ID != "9007199254740993" || got.Reviews[0].Reviewer != "reviewer" || got.Reviews[0].State != "DISMISSED" || got.Reviews[0].CommitSHA != "older" || got.Reviews[1].SubmittedAt != "" {
			t.Fatalf("reviews = %+v, %v", got, err)
		}
	})
	t.Run("checks keep pending conclusion and app", func(t *testing.T) {
		got, err := opCommitChecksList(ctx, &CommitChecksListIn{Repo: repo, SHA: signalSHA, Page: 2})
		if err != nil || !got.HasMore || got.Count != 1 || got.Checks[0].Conclusion != "" || got.Checks[0].Status != "in_progress" || got.Checks[0].AppID != 30 || got.Checks[0].AppSlug != "builder" {
			t.Fatalf("checks = %+v, %v", got, err)
		}
	})
	t.Run("statuses preserve duplicates in upstream order", func(t *testing.T) {
		got, err := opCommitStatusesList(ctx, &CommitStatusesListIn{Repo: repo, SHA: signalSHA, Page: 2})
		if err != nil || !got.HasMore || got.Count != 2 || got.Statuses[0].State != "failure" || got.Statuses[0].Creator != "builder" || got.Statuses[1].State != "success" {
			t.Fatalf("statuses = %+v, %v", got, err)
		}
	})
}

func TestPRSignalsDistinguishEmptyAndMissingData(t *testing.T) {
	for _, tc := range []struct {
		body string
		ok   bool
	}{{`{"check_runs":[]}`, true}, {`{}`, false}, {`{"check_runs":null}`, false}, {`{"check_runs":[null]}`, false}, {`{"check_runs":[{"id":1}]}`, false}} {
		t.Run(tc.body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			ctx := newFake(map[string]string{"token": "fixture", "base_url": srv.URL})
			out, err := opCommitChecksList(ctx, &CommitChecksListIn{Repo: "sokel/fixture", SHA: signalSHA})
			if tc.ok {
				b, _ := json.Marshal(out)
				if err != nil || string(b) != `{"checks":[],"count":0,"has_more":false}` {
					t.Fatalf("empty result = %s, %v", b, err)
				}
			} else if err == nil {
				t.Fatalf("accepted invalid response %+v", out)
			}
		})
	}
}

func TestPRSignalsRejectInvalidRequestsAndPayloads(t *testing.T) {
	ctx := newFake(map[string]string{"token": "fixture", "base_url": "http://unused.invalid"})
	if _, err := opPrReviewsList(ctx, &PrReviewsListIn{Repo: "sokel/fixture"}); err == nil {
		t.Fatal("accepted a missing PR number")
	}
	if _, err := opCommitChecksList(ctx, &CommitChecksListIn{Repo: "invalid", SHA: signalSHA}); err == nil {
		t.Fatal("accepted an invalid repository")
	}
	if _, err := opCommitStatusesList(ctx, &CommitStatusesListIn{Repo: "sokel/fixture", SHA: "main"}); err == nil {
		t.Fatal("accepted a branch in place of the exact SHA")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "1" {
			t.Errorf("default page: %s", r.URL)
		}
		_, _ = w.Write([]byte(`[{"id":1}]`))
	}))
	defer srv.Close()
	ctx = newFake(map[string]string{"token": "fixture", "base_url": srv.URL})
	if _, err := opPrReviewsList(ctx, &PrReviewsListIn{Repo: "sokel/fixture", Number: 42}); err == nil {
		t.Fatal("accepted a review without its state")
	}
	if _, err := opCommitStatusesList(ctx, &CommitStatusesListIn{Repo: "sokel/fixture", SHA: signalSHA}); err == nil {
		t.Fatal("accepted a status without its context and state")
	}
}
