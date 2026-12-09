package schema

import (
	"github.com/sokel-dev/sokel-plugin-sdk/contract"
	"github.com/sokel-dev/sokel-plugin-sdk/contract/field"
)

type PrReviewsList struct{}

func (PrReviewsList) Meta() contract.Meta {
	return contract.Meta{ID: "pr_reviews_list", Label: "List pull request reviews", Desc: "Read submitted, dismissed, and pending review records in GitHub order."}
}

func (PrReviewsList) Inputs() []contract.FieldSpec {
	return []contract.FieldSpec{repoField(), numberField("Pull request number", "The pull request number in the repository."), pageField()}
}

func (PrReviewsList) Outputs() []contract.FieldSpec {
	return []contract.FieldSpec{field.Array("reviews", []PRReview{}).Label("Reviews"), countField(), hasMoreField()}
}

type PRReview struct {
	ID          string `sokel:"id" label:"Review ID" desc:"Stable upstream ID as a decimal string, preserving full precision."`
	Reviewer    string `sokel:"reviewer" label:"Reviewer" desc:"Login of the reviewer, empty if unavailable."`
	State       string `sokel:"state" label:"Review state" desc:"GitHub state, such as APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, or PENDING."`
	CommitSHA   string `sokel:"commit_sha" label:"Reviewed commit" desc:"Commit associated with this review."`
	SubmittedAt string `sokel:"submitted_at" label:"Submitted at" desc:"GitHub timestamp, empty for a pending review."`
	URL         string `sokel:"url" label:"Review URL" desc:"Link to the review on GitHub."`
}

type CommitChecksList struct{}

func (CommitChecksList) Meta() contract.Meta {
	return contract.Meta{ID: "commit_checks_list", Label: "List commit check runs", Desc: "Read check runs for one exact commit, including GitHub Actions and external check providers."}
}

func (CommitChecksList) Inputs() []contract.FieldSpec {
	return []contract.FieldSpec{repoField(), commitSHAField(), pageField()}
}

func (CommitChecksList) Outputs() []contract.FieldSpec {
	return []contract.FieldSpec{field.Array("checks", []CommitCheck{}).Label("Check runs"), countField(), hasMoreField()}
}

type CommitCheck struct {
	ID          string `sokel:"id" label:"Check ID" desc:"Stable upstream ID as a decimal string, preserving full precision."`
	Name        string `sokel:"name" label:"Check name" desc:"Display name defined by the check provider."`
	AppID       int    `sokel:"app_id" label:"App ID" desc:"ID of the GitHub App reporting the check, or zero if unavailable."`
	AppSlug     string `sokel:"app_slug" label:"App slug" desc:"Slug of the GitHub App that reported the check."`
	Status      string `sokel:"status" label:"Progress" desc:"GitHub execution state, for example queued, in_progress, or completed."`
	Conclusion  string `sokel:"conclusion" label:"Conclusion" desc:"GitHub result, empty while a check is pending. The repository decides whether each result satisfies its protection rules."`
	CompletedAt string `sokel:"completed_at" label:"Completed at" desc:"GitHub timestamp, empty until completion."`
	URL         string `sokel:"url" label:"Check URL" desc:"Link to the check run on GitHub."`
}

type CommitStatusesList struct{}

func (CommitStatusesList) Meta() contract.Meta {
	return contract.Meta{ID: "commit_statuses_list", Label: "List commit statuses", Desc: "Read legacy status contexts for one exact commit, newest first."}
}

func (CommitStatusesList) Inputs() []contract.FieldSpec {
	return []contract.FieldSpec{repoField(), commitSHAField(), pageField()}
}

func (CommitStatusesList) Outputs() []contract.FieldSpec {
	return []contract.FieldSpec{field.Array("statuses", []CommitStatus{}).Label("Commit statuses"), countField(), hasMoreField()}
}

type CommitStatus struct {
	ID        string `sokel:"id" label:"Status ID" desc:"Stable upstream ID as a decimal string, preserving full precision."`
	Context   string `sokel:"context" label:"Context" desc:"Status context named by its publisher. Several entries may report the same context."`
	State     string `sokel:"state" label:"State" desc:"GitHub state, such as pending, success, error, or failure."`
	Creator   string `sokel:"creator" label:"Publisher" desc:"Login of the user or bot that reported the status."`
	CreatedAt string `sokel:"created_at" label:"Created at" desc:"GitHub timestamp when the record was created."`
	TargetURL string `sokel:"target_url" label:"Status link" desc:"Details link supplied by the status publisher, if present."`
}

func commitSHAField() contract.FieldSpec {
	return field.String("sha").Label("Commit SHA").Desc("Full 40-character commit SHA, such as head_sha from pr_get.")
}
