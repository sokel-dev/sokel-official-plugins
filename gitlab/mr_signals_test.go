package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMergeRequestSignals(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("PRIVATE-TOKEN") != "glpat-test" {
			t.Errorf("unexpected GitLab request %s %s", r.Method, r.URL)
		}
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/team%2Fwork/merge_requests/7":
			_, _ = w.Write([]byte(`{"iid":7,"title":"Change","state":"opened","sha":"source","detailed_merge_status":"ci_still_running","head_pipeline":{"id":91,"sha":"merged-result","status":"running"}}`))
		case "/api/v4/projects/team%2Fwork/merge_requests/7/approvals":
			_, _ = w.Write([]byte(`{"approved":false,"approved_by":[{"user":{"username":"reviewer"}}]}`))
		case "/api/v4/projects/team%2Fwork/merge_requests/7/pipelines":
			if r.URL.Query().Get("page") != "2" || r.URL.Query().Get("per_page") != "50" {
				t.Errorf("wrong page request: %s", r.URL)
			}
			w.Header().Set("X-Next-Page", "3")
			_, _ = w.Write([]byte(`[{"id":90,"sha":"older","status":"success","ref":"refs/merge-requests/7/merge"}]`))
		default:
			t.Errorf("unexpected path %s", r.URL)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	ctx := newFake(credFor(srv))
	const project = "team/work"
	if out, err := opMrGet(ctx, &MrGetIn{Project: project, Iid: 7}); err != nil || out.Mr.HeadSHA != "source" || out.Mr.HeadPipelineSHA != "merged-result" || out.Mr.DetailedMergeStatus != "ci_still_running" {
		t.Errorf("MR details = %+v, %v", out, err)
	}
	if out, err := opMrApprovalsGet(ctx, &MrApprovalsGetIn{Project: project, Iid: 7}); err != nil || out.Approved || len(out.ApprovedBy) != 1 || out.ApprovedBy[0] != "reviewer" {
		t.Errorf("approval state = %+v, %v", out, err)
	}
	if out, err := opMrPipelinesList(ctx, &MrPipelinesListIn{Project: project, Iid: 7, Page: 2}); err != nil || !out.HasMore || out.Count != 1 || out.Pipelines[0].ID != 90 || out.Pipelines[0].SHA != "older" {
		t.Errorf("pipeline page = %+v, %v", out, err)
	}
}
