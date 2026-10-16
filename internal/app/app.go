package app

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/credentials"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/orgresolve"
	"github.com/ygrip/jendral/internal/provider"
)

type ProviderFactory func(org string, config orgconfig.Org, token string) (provider.Provider, error)
type Service struct {
	Config      func() *configstore.Snapshot
	Directory   string
	Credentials credentials.Store
	NewProvider ProviderFactory
}

func New(config func() *configstore.Snapshot, directory string, store credentials.Store, factory ProviderFactory) *Service {
	return &Service{Config: config, Directory: directory, Credentials: store, NewProvider: factory}
}
func (s *Service) selected(explicit, canonical string) (string, provider.Provider, error) {
	snapshot := s.Config()
	name, org, err := orgresolve.Resolve(snapshot.Config, s.Directory, explicit, canonical)
	if err != nil {
		return "", nil, err
	}
	token, err := credentials.Resolve(name, org.Token, s.Credentials)
	if err != nil {
		return "", nil, err
	}
	client, err := s.NewProvider(name, org, token)
	if err != nil {
		return "", nil, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "create Jenkins provider", err)
	}
	return name, client, nil
}
func (s *Service) job(selector, explicit string) (domain.JobRef, provider.Provider, error) {
	selector, err := normalizeJobSelector(s.Config().Config, selector, explicit)
	if err != nil {
		return domain.JobRef{}, nil, err
	}
	parsed, err := domain.ParseJobSelector(selector)
	if err != nil {
		return domain.JobRef{}, nil, errs.InvalidArgument(err.Error())
	}
	name, client, err := s.selected(explicit, parsed.Org)
	if err != nil {
		return domain.JobRef{}, nil, err
	}
	return domain.JobRef{Org: name, Path: parsed.Path}, client, nil
}
func (s *Service) build(selector, explicit string) (domain.BuildRef, provider.Provider, error) {
	ref, err := s.ResolveBuildRef(selector, explicit)
	if err != nil {
		return domain.BuildRef{}, nil, err
	}
	name, client, err := s.selected(explicit, ref.Org)
	if err != nil {
		return domain.BuildRef{}, nil, err
	}
	ref.Org = name
	return ref, client, nil
}
func (s *Service) Health(ctx context.Context, org string) (domain.ProviderInfo, error) {
	_, client, err := s.selected(org, "")
	if err != nil {
		return domain.ProviderInfo{}, err
	}
	return client.Health(ctx)
}
func (s *Service) ListJobs(ctx context.Context, org, folder string, recursive bool, types []domain.JobType, limit int, cursor string) (domain.JobPage, error) {
	canonical := ""
	if folder != "" {
		normalized, err := normalizeJobSelector(s.Config().Config, folder, org)
		if err != nil {
			return domain.JobPage{}, err
		}
		parsed, err := domain.ParseJobSelector(normalized)
		if err != nil {
			return domain.JobPage{}, errs.InvalidArgument(err.Error())
		}
		if parsed.Org != "" && org != "" && parsed.Org != org {
			return domain.JobPage{}, errs.OrgConflict()
		}
		canonical, folder = parsed.Org, parsed.Path
	}
	name, client, err := s.selected(org, canonical)
	if err != nil {
		return domain.JobPage{}, err
	}
	return client.ListJobs(ctx, domain.ListJobsInput{Org: name, Folder: folder, Recursive: recursive, Types: types, Limit: limit, Cursor: cursor})
}

type SearchInput struct {
	Query, Org, Cursor string
	AllOrgs            bool
	Limit              int
}

func (s *Service) SearchJobs(ctx context.Context, input SearchInput) (domain.SearchPage, error) {
	if input.AllOrgs && input.Org != "" {
		return domain.SearchPage{}, errs.InvalidArgument("allOrgs cannot be combined with org")
	}
	if !input.AllOrgs {
		name, client, err := s.selected(input.Org, "")
		if err != nil {
			return domain.SearchPage{}, err
		}
		return client.SearchJobs(ctx, domain.SearchJobsInput{Org: name, Query: input.Query, Limit: input.Limit, Cursor: input.Cursor})
	}
	snapshot := s.Config()
	names := make([]string, 0, len(snapshot.Config.Orgs))
	for name := range snapshot.Config.Orgs {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		return domain.SearchPage{}, errs.OrgNotConfigured()
	}
	if input.Cursor != "" {
		return domain.SearchPage{}, errs.InvalidCursor()
	}
	matches := []domain.SearchMatch{}
	failed := []string{}
	var lock sync.Mutex
	semaphore := make(chan struct{}, 4)
	var group sync.WaitGroup
	for _, name := range names {
		name := name
		group.Add(1)
		go func() {
			defer group.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			_, client, err := s.selected(name, "")
			if err == nil {
				var page domain.SearchPage
				page, err = client.SearchJobs(ctx, domain.SearchJobsInput{Org: name, Query: input.Query, Limit: 200})
				lock.Lock()
				if err == nil {
					matches = append(matches, page.Matches...)
				} else {
					failed = append(failed, name+":"+errs.PublicError(err).Code)
				}
				lock.Unlock()
				return
			}
			lock.Lock()
			failed = append(failed, name+":"+errs.PublicError(err).Code)
			lock.Unlock()
		}()
	}
	group.Wait()
	if len(failed) > 0 {
		sort.Strings(failed)
		err := errs.New(errs.Provider, "PROVIDER_ERROR", "one or more organizations failed search")
		err.Details = map[string]any{"orgs": failed}
		return domain.SearchPage{}, err
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Ref.String() < matches[j].Ref.String()
	})
	limit, err := domain.Limit(input.Limit, 20)
	if err != nil {
		return domain.SearchPage{}, errs.InvalidArgument(err.Error())
	}
	if len(matches) > limit {
		matches = matches[:limit]
	}
	return domain.SearchPage{Matches: matches}, nil
}
func (s *Service) GetJob(ctx context.Context, selector, org string) (domain.JobDetail, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.JobDetail{}, err
	}
	return client.GetJob(ctx, ref)
}
func (s *Service) JobParameters(ctx context.Context, selector, org string) ([]domain.JobParameter, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return nil, err
	}
	return client.GetJobParameters(ctx, ref)
}

func (s *Service) ScanOrganization(ctx context.Context, selector, org string) (domain.ScanResult, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.ScanResult{}, err
	}
	return client.Scan(ctx, domain.ScanInput{Ref: ref, Target: domain.ScanOrganization})
}
func (s *Service) ScanOrganizationLog(ctx context.Context, selector, org string, limitBytes int64) (domain.ScanLog, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.ScanLog{}, err
	}
	return client.GetScanLog(ctx, domain.ScanLogInput{Ref: ref, Target: domain.ScanOrganization, LimitBytes: limitBytes})
}
func (s *Service) ScanRepository(ctx context.Context, selector, org string) (domain.ScanResult, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.ScanResult{}, err
	}
	return client.Scan(ctx, domain.ScanInput{Ref: ref, Target: domain.ScanRepository})
}
func (s *Service) ScanRepositoryLog(ctx context.Context, selector, org string, limitBytes int64) (domain.ScanLog, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.ScanLog{}, err
	}
	return client.GetScanLog(ctx, domain.ScanLogInput{Ref: ref, Target: domain.ScanRepository, LimitBytes: limitBytes})
}
func (s *Service) ListBuilds(ctx context.Context, selector, org string, statuses []domain.BuildStatus, limit int, cursor string) (domain.BuildPage, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.BuildPage{}, err
	}
	return client.ListBuilds(ctx, domain.ListBuildsInput{Ref: ref, Statuses: statuses, Limit: limit, Cursor: cursor})
}
func (s *Service) GetBuild(ctx context.Context, selector, org string) (domain.BuildDetail, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return domain.BuildDetail{}, err
	}
	return client.GetBuild(ctx, ref)
}
func (s *Service) Log(ctx context.Context, selector, org string, offset, limit int64) (domain.BuildLogChunk, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return domain.BuildLogChunk{}, err
	}
	return client.GetBuildLog(ctx, domain.BuildLogInput{Ref: ref, Offset: offset, LimitBytes: limit})
}
func (s *Service) BuildStages(ctx context.Context, selector, org string) (domain.BuildStages, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return domain.BuildStages{}, err
	}
	return client.GetBuildStages(ctx, ref)
}
func (s *Service) OpenLog(ctx context.Context, selector, org string) (io.ReadCloser, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return nil, err
	}
	return client.OpenBuildLog(ctx, ref)
}
func (s *Service) BuildStageLog(ctx context.Context, selector, org, stageID string) (domain.BuildStageLog, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return domain.BuildStageLog{}, err
	}
	return client.GetBuildStageLog(ctx, domain.BuildStageLogInput{Ref: ref, StageID: stageID})
}
func (s *Service) Artifacts(ctx context.Context, selector, org string) ([]domain.Artifact, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return nil, err
	}
	return client.ListArtifacts(ctx, ref)
}
func (s *Service) Artifact(ctx context.Context, selector, path, org string) (domain.ArtifactStream, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return domain.ArtifactStream{}, err
	}
	return client.GetArtifact(ctx, domain.ArtifactInput{Ref: ref, Path: path})
}
func (s *Service) Start(ctx context.Context, selector, org string, values map[string]any) (domain.BuildStartResult, error) {
	ref, client, err := s.job(selector, org)
	if err != nil {
		return domain.BuildStartResult{}, err
	}
	job, err := client.GetJob(ctx, ref)
	if err != nil {
		return domain.BuildStartResult{}, err
	}
	if !job.Buildable {
		return domain.BuildStartResult{}, errs.New(errs.Refusal, "JOB_NOT_BUILDABLE", "job is not buildable")
	}
	definitions, err := client.GetJobParameters(ctx, ref)
	if err != nil {
		return domain.BuildStartResult{}, err
	}
	validated, err := validateParameters(definitions, values)
	if err != nil {
		return domain.BuildStartResult{}, err
	}
	return client.StartBuild(ctx, domain.ValidatedStartBuildInput{Ref: ref, Parameters: validated})
}
func (s *Service) Stop(ctx context.Context, selector, org string) (domain.BuildStopResult, error) {
	ref, client, err := s.build(selector, org)
	if err != nil {
		return domain.BuildStopResult{}, err
	}
	return client.StopBuild(ctx, ref)
}
func validateParameters(definitions []domain.JobParameter, values map[string]any) (map[string]any, error) {
	if len(definitions) == 0 && len(values) > 0 {
		return nil, errs.New(errs.Input, "PARAMETER_UNKNOWN", "job does not accept parameters")
	}
	byName := map[string]domain.JobParameter{}
	for _, definition := range definitions {
		byName[definition.Name] = definition
	}
	result := map[string]any{}
	for name, value := range values {
		definition, ok := byName[name]
		if !ok {
			return nil, errs.ParameterUnknown(name)
		}
		if value == nil {
			return nil, errs.ParameterInvalid(name, "parameter cannot be null: "+name, nil)
		}
		switch definition.Type {
		case "string", "text", "password":
			if _, ok := value.(string); !ok {
				return nil, errs.ParameterInvalid(name, "parameter must be string: "+name, nil)
			}
		case "boolean":
			if _, ok := value.(bool); !ok {
				return nil, errs.ParameterInvalid(name, "parameter must be boolean: "+name, nil)
			}
		case "choice":
			stringValue, ok := value.(string)
			if !ok || !contains(definition.Choices, stringValue) {
				return nil, errs.ParameterInvalid(name, "parameter choice is invalid: "+name, definition.Choices)
			}
		case "file", "unknown":
			return nil, errs.New(errs.Refusal, "PARAMETER_TYPE_UNSUPPORTED", "parameter type is unsupported: "+name)
		default:
			return nil, errs.New(errs.Refusal, "PARAMETER_TYPE_UNSUPPORTED", "parameter type is unsupported: "+name)
		}
		result[name] = value
	}
	for _, definition := range definitions {
		if _, ok := result[definition.Name]; ok {
			continue
		}
		if definition.Required && !definition.HasDefault {
			return nil, errs.ParameterRequired(definition.Name)
		}
		if definition.HasDefault && definition.Type != "password" {
			result[definition.Name] = definition.DefaultValue
		}
	}
	return result, nil
}
func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
func ParametersFromPairs(definitions []domain.JobParameter, pairs []string) (map[string]any, error) {
	values := map[string]any{}
	for _, pair := range pairs {
		parts := strings.SplitN(pair, "=", 2)
		if len(parts) != 2 || parts[0] == "" {
			return nil, errs.InvalidArgument("parameter must be NAME=value")
		}
		if _, exists := values[parts[0]]; exists {
			return nil, errs.InvalidArgument("duplicate parameter: " + parts[0])
		}
		values[parts[0]] = parts[1]
	}
	for _, definition := range definitions {
		if value, ok := values[definition.Name]; ok && definition.Type == "boolean" {
			switch value.(string) {
			case "true":
				values[definition.Name] = true
			case "false":
				values[definition.Name] = false
			default:
				return nil, errs.InvalidArgument(fmt.Sprintf("parameter must be boolean: %s", definition.Name))
			}
		}
	}
	return values, nil
}
