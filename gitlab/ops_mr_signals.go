package main

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/sokel-dev/sokel-official-plugins/gitlab/schema"
	"github.com/sokel-dev/sokel-plugin-sdk/plugin"
)

func opMrGet(ctx plugin.Ctx, in *MrGetIn) (*MrGetOut, error) {
	path, err := mergeRequestPath(in.Project, in.Iid)
	if err != nil {
		return nil, err
	}
	raw, _, err := glCall(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var response struct {
		IID                 int    `json:"iid"`
		Title               string `json:"title"`
		State               string `json:"state"`
		SHA                 string `json:"sha"`
		Draft               bool   `json:"draft"`
		WorkInProgress      bool   `json:"work_in_progress"`
		DetailedMergeStatus string `json:"detailed_merge_status"`
		SourceBranch        string `json:"source_branch"`
		TargetBranch        string `json:"target_branch"`
		WebURL              string `json:"web_url"`
		DiffRefs            struct {
			HeadSHA string `json:"head_sha"`
		} `json:"diff_refs"`
		HeadPipeline struct {
			ID     int    `json:"id"`
			SHA    string `json:"sha"`
			Status string `json:"status"`
		} `json:"head_pipeline"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.IID != in.Iid || response.State == "" {
		return nil, fmt.Errorf("GitLab returned incomplete merge request details")
	}
	return &MrGetOut{Mr: schema.MergeRequestDetails{
		IID: response.IID, Title: response.Title, State: response.State,
		HeadSHA: defStr(response.SHA, response.DiffRefs.HeadSHA), Draft: response.Draft || response.WorkInProgress,
		DetailedMergeStatus: response.DetailedMergeStatus, SourceBranch: response.SourceBranch, TargetBranch: response.TargetBranch,
		HeadPipelineID: response.HeadPipeline.ID, HeadPipelineSHA: response.HeadPipeline.SHA,
		HeadPipelineStatus: response.HeadPipeline.Status, WebURL: response.WebURL,
	}}, nil
}

func opMrApprovalsGet(ctx plugin.Ctx, in *MrApprovalsGetIn) (*MrApprovalsGetOut, error) {
	path, err := mergeRequestPath(in.Project, in.Iid)
	if err != nil {
		return nil, err
	}
	raw, _, err := glCall(ctx, http.MethodGet, path+"/approvals", nil)
	if err != nil {
		return nil, err
	}
	var response struct {
		Approved   *bool `json:"approved"`
		ApprovedBy []struct {
			User struct {
				Username string `json:"username"`
			} `json:"user"`
		} `json:"approved_by"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || response.Approved == nil {
		return nil, fmt.Errorf("GitLab did not report a merge request approval state")
	}
	out := &MrApprovalsGetOut{Approved: *response.Approved, ApprovedBy: make([]string, 0, len(response.ApprovedBy))}
	for _, approver := range response.ApprovedBy {
		if approver.User.Username != "" {
			out.ApprovedBy = append(out.ApprovedBy, approver.User.Username)
		}
	}
	return out, nil
}

func opMrPipelinesList(ctx plugin.Ctx, in *MrPipelinesListIn) (*MrPipelinesListOut, error) {
	path, err := mergeRequestPath(in.Project, in.Iid)
	if err != nil {
		return nil, err
	}
	raw, hdr, err := glCall(ctx, http.MethodGet, path+"/pipelines", map[string]any{"per_page": 50, "page": pageOf(in.Page)})
	if err != nil {
		return nil, err
	}
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("GitLab returned an invalid merge request pipeline list")
	}
	total, hasMore := pageInfo(hdr)
	out := &MrPipelinesListOut{Pipelines: make([]schema.Pipeline, 0, len(rows)), Count: len(rows), Total: total, HasMore: hasMore}
	for _, row := range rows {
		item := pipelineFrom(row)
		if item.ID <= 0 || item.Status == "" {
			return nil, fmt.Errorf("GitLab returned an incomplete merge request pipeline")
		}
		out.Pipelines = append(out.Pipelines, item)
	}
	return out, nil
}

func mergeRequestPath(project string, iid int) (string, error) {
	p, err := pid(project)
	if err != nil {
		return "", err
	}
	if iid <= 0 {
		return "", fmt.Errorf("merge request number must be positive")
	}
	return fmt.Sprintf("/projects/%s/merge_requests/%d", p, iid), nil
}
