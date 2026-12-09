package schema

import (
	"github.com/sokel-dev/sokel-plugin-sdk/contract"
	"github.com/sokel-dev/sokel-plugin-sdk/contract/field"
)

type MrGet struct{}

func (MrGet) Meta() contract.Meta {
	return contract.Meta{ID: "mr_get", Label: "Get merge request", Desc: "Read a merge request's current head commit, pipeline and detailed merge status."}
}

func (MrGet) Inputs() []contract.FieldSpec { return mrIdentityFields() }

func (MrGet) Outputs() []contract.FieldSpec {
	return []contract.FieldSpec{field.Json("mr", MergeRequestDetails{}).Label("Merge request")}
}

type MergeRequestDetails struct {
	IID                 int    `sokel:"iid" label:"Merge request number" desc:"Merge request number in this project."`
	Title               string `sokel:"title" label:"Title" desc:"Current merge request title."`
	State               string `sokel:"state" label:"State" desc:"GitLab state, such as opened, closed or merged."`
	HeadSHA             string `sokel:"head_sha" label:"Source commit" desc:"Current source commit. Use it as expect_sha when requesting a merge."`
	Draft               bool   `sokel:"draft" label:"Draft" desc:"Whether the merge request is still a draft."`
	DetailedMergeStatus string `sokel:"detailed_merge_status" label:"Detailed merge status" desc:"GitLab's merge result or blocker. An empty value means the instance did not provide it."`
	SourceBranch        string `sokel:"source_branch" label:"Source branch" desc:"Name of the source branch."`
	TargetBranch        string `sokel:"target_branch" label:"Target branch" desc:"Name of the destination branch."`
	HeadPipelineID      int    `sokel:"head_pipeline_id" label:"Head pipeline ID" desc:"GitLab's pipeline for this merge request. Zero means it has not reported one."`
	HeadPipelineSHA     string `sokel:"head_pipeline_sha" label:"Pipeline commit" desc:"The pipeline's commit can differ from the source commit for merged-result pipelines."`
	HeadPipelineStatus  string `sokel:"head_pipeline_status" label:"Head pipeline status" desc:"GitLab's pipeline status or an empty value if unavailable."`
	WebURL              string `sokel:"web_url" label:"Merge request URL" desc:"Link to the merge request in GitLab."`
}

type MrApprovalsGet struct{}

func (MrApprovalsGet) Meta() contract.Meta {
	return contract.Meta{ID: "mr_approvals_get", Label: "Get merge request approvals", Desc: "Read GitLab's reported approval state and reviewer identities."}
}

func (MrApprovalsGet) Inputs() []contract.FieldSpec { return mrIdentityFields() }

func (MrApprovalsGet) Outputs() []contract.FieldSpec {
	return []contract.FieldSpec{
		field.Bool("approved").Label("Reported approval state").Desc("Approval state reported by the GitLab instance. Editions differ, and branch protection continues to apply."),
		field.Strings("approved_by").Label("Approving users").Desc("GitLab usernames listed as having approved the merge request."),
	}
}

type MrPipelinesList struct{}

func (MrPipelinesList) Meta() contract.Meta {
	return contract.Meta{ID: "mr_pipelines_list", Label: "List merge request pipelines", Desc: "Read pipelines explicitly associated with a merge request, including merged-result pipelines."}
}

func (MrPipelinesList) Inputs() []contract.FieldSpec {
	return append(mrIdentityFields(), pageField())
}

func (MrPipelinesList) Outputs() []contract.FieldSpec { return PipelinesList{}.Outputs() }

func mrIdentityFields() []contract.FieldSpec {
	return []contract.FieldSpec{projectField(), field.Int("iid").Label("Merge request number").Desc("Project-local number, for example 42 for !42.")}
}
