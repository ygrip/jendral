package provider

import (
	"context"
	"github.com/ygrip/jendral/internal/domain"
	"io"
)

type Provider interface {
	Health(context.Context) (domain.ProviderInfo, error)
	ListJobs(context.Context, domain.ListJobsInput) (domain.JobPage, error)
	SearchJobs(context.Context, domain.SearchJobsInput) (domain.SearchPage, error)
	GetJob(context.Context, domain.JobRef) (domain.JobDetail, error)
	GetJobParameters(context.Context, domain.JobRef) ([]domain.JobParameter, error)
	ListBuilds(context.Context, domain.ListBuildsInput) (domain.BuildPage, error)
	GetBuild(context.Context, domain.BuildRef) (domain.BuildDetail, error)
	GetBuildLog(context.Context, domain.BuildLogInput) (domain.BuildLogChunk, error)
	GetBuildStages(context.Context, domain.BuildRef) (domain.BuildStages, error)
	OpenBuildLog(context.Context, domain.BuildRef) (io.ReadCloser, error)
	GetBuildStageLog(context.Context, domain.BuildStageLogInput) (domain.BuildStageLog, error)
	ListArtifacts(context.Context, domain.BuildRef) ([]domain.Artifact, error)
	GetArtifact(context.Context, domain.ArtifactInput) (domain.ArtifactStream, error)
	StartBuild(context.Context, domain.ValidatedStartBuildInput) (domain.BuildStartResult, error)
	StopBuild(context.Context, domain.BuildRef) (domain.BuildStopResult, error)
	Scan(context.Context, domain.ScanInput) (domain.ScanResult, error)
	GetScanLog(context.Context, domain.ScanLogInput) (domain.ScanLog, error)
}
