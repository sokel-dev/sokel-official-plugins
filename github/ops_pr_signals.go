package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/sokel-dev/sokel-official-plugins/github/schema"
	"github.com/sokel-dev/sokel-plugin-sdk/plugin"
)

func opPrReviewsList(ctx plugin.Ctx, in *PrReviewsListIn) (*PrReviewsListOut, error) {
	if in.Number < 1 {
		return nil, fmt.Errorf("pull request number must be positive")
	}
	repo, err := repoPath(in.Repo)
	if err != nil {
		return nil, err
	}
	raw, headers, err := ghCall(ctx, http.MethodGet, repo+"/pulls/"+strconv.Itoa(in.Number)+"/reviews", perPage(in.Page))
	if err != nil {
		return nil, err
	}
	var reviews []struct {
		ID          json.Number `json:"id"`
		State       string      `json:"state"`
		CommitID    string      `json:"commit_id"`
		SubmittedAt string      `json:"submitted_at"`
		HTMLURL     string      `json:"html_url"`
		User        struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if err := json.Unmarshal(raw, &reviews); err != nil || reviews == nil {
		return nil, fmt.Errorf("GitHub returned an invalid pull request review list")
	}
	out := &PrReviewsListOut{Reviews: make([]schema.PRReview, 0, len(reviews)), Count: len(reviews), HasMore: hasNext(headers)}
	for _, review := range reviews {
		if review.ID == "" || review.State == "" {
			return nil, fmt.Errorf("GitHub returned an incomplete pull request review")
		}
		out.Reviews = append(out.Reviews, schema.PRReview{
			ID: review.ID.String(), Reviewer: review.User.Login, State: review.State,
			CommitSHA: review.CommitID, SubmittedAt: review.SubmittedAt, URL: review.HTMLURL,
		})
	}
	return out, nil
}

func opCommitChecksList(ctx plugin.Ctx, in *CommitChecksListIn) (*CommitChecksListOut, error) {
	path, err := exactCommitPath(in.Repo, in.SHA)
	if err != nil {
		return nil, err
	}
	query := perPage(in.Page)
	query["filter"] = "latest"
	raw, headers, err := ghCall(ctx, http.MethodGet, path+"/check-runs", query)
	if err != nil {
		return nil, err
	}
	var result struct {
		Checks []struct {
			ID          json.Number `json:"id"`
			Name        string      `json:"name"`
			Status      string      `json:"status"`
			Conclusion  string      `json:"conclusion"`
			CompletedAt string      `json:"completed_at"`
			HTMLURL     string      `json:"html_url"`
			App         struct {
				ID   int    `json:"id"`
				Slug string `json:"slug"`
			} `json:"app"`
		} `json:"check_runs"`
	}
	if err := json.Unmarshal(raw, &result); err != nil || result.Checks == nil {
		return nil, fmt.Errorf("GitHub returned an invalid check run list")
	}
	out := &CommitChecksListOut{Checks: make([]schema.CommitCheck, 0, len(result.Checks)), Count: len(result.Checks), HasMore: hasNext(headers)}
	for _, check := range result.Checks {
		if check.ID == "" || check.Name == "" || check.Status == "" {
			return nil, fmt.Errorf("GitHub returned an incomplete check run")
		}
		out.Checks = append(out.Checks, schema.CommitCheck{
			ID: check.ID.String(), Name: check.Name, AppID: check.App.ID, AppSlug: check.App.Slug,
			Status: check.Status, Conclusion: check.Conclusion, CompletedAt: check.CompletedAt, URL: check.HTMLURL,
		})
	}
	return out, nil
}

func opCommitStatusesList(ctx plugin.Ctx, in *CommitStatusesListIn) (*CommitStatusesListOut, error) {
	path, err := exactCommitPath(in.Repo, in.SHA)
	if err != nil {
		return nil, err
	}
	raw, headers, err := ghCall(ctx, http.MethodGet, path+"/statuses", perPage(in.Page))
	if err != nil {
		return nil, err
	}
	var statuses []struct {
		ID        json.Number `json:"id"`
		Context   string      `json:"context"`
		State     string      `json:"state"`
		CreatedAt string      `json:"created_at"`
		TargetURL string      `json:"target_url"`
		Creator   struct {
			Login string `json:"login"`
		} `json:"creator"`
	}
	if err := json.Unmarshal(raw, &statuses); err != nil || statuses == nil {
		return nil, fmt.Errorf("GitHub returned an invalid commit status list")
	}
	out := &CommitStatusesListOut{Statuses: make([]schema.CommitStatus, 0, len(statuses)), Count: len(statuses), HasMore: hasNext(headers)}
	for _, status := range statuses {
		if status.ID == "" || status.Context == "" || status.State == "" {
			return nil, fmt.Errorf("GitHub returned an incomplete commit status")
		}
		out.Statuses = append(out.Statuses, schema.CommitStatus{
			ID: status.ID.String(), Context: status.Context, State: status.State, Creator: status.Creator.Login,
			CreatedAt: status.CreatedAt, TargetURL: status.TargetURL,
		})
	}
	return out, nil
}

func exactCommitPath(repo, sha string) (string, error) {
	rp, err := repoPath(repo)
	if err != nil {
		return "", err
	}
	if len(sha) != 40 {
		return "", fmt.Errorf("commit SHA must be a full 40-character hexadecimal value")
	}
	if _, err := hex.DecodeString(sha); err != nil {
		return "", fmt.Errorf("commit SHA must be a full 40-character hexadecimal value")
	}
	return rp + "/commits/" + sha, nil
}
