package jenkins

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

type buildWire struct {
	Number    int     `json:"number"`
	Result    *string `json:"result"`
	Building  bool    `json:"building"`
	Timestamp int64   `json:"timestamp"`
	Duration  int64   `json:"duration"`
	URL       string  `json:"url"`
}

type jobWire struct {
	Name                string            `json:"name"`
	FullName            string            `json:"fullName"`
	DisplayName         string            `json:"displayName"`
	Description         string            `json:"description"`
	URL                 string            `json:"url"`
	Class               string            `json:"_class"`
	Color               string            `json:"color"`
	Buildable           bool              `json:"buildable"`
	Disabled            bool              `json:"disabled"`
	EstimatedDuration   int64             `json:"estimatedDuration"`
	LastBuild           *buildWire        `json:"lastBuild"`
	LastSuccessfulBuild *buildWire        `json:"lastSuccessfulBuild"`
	LastFailedBuild     *buildWire        `json:"lastFailedBuild"`
	Jobs                []jobWire         `json:"jobs"`
	Actions             []json.RawMessage `json:"actions"`
	Properties          []json.RawMessage `json:"property"`
}
type jobsWire struct {
	Jobs []jobWire `json:"jobs"`
}

const jobFields = "name,fullName,displayName,description,url,_class,color,buildable,disabled,lastBuild[number,result,building]"
const jobTree = "jobs[" + jobFields + "]"
const jobTreeDepth = 6

func buildNestedJobTree(fields string, depth int) string {
	query := fields
	for i := 0; i < depth; i++ {
		query = fields + ",jobs[" + query + "]"
	}
	return "jobs[" + query + "]"
}

var deepJobTree = buildNestedJobTree(jobFields, jobTreeDepth)

func jobCanContainChildren(class string) bool {
	jobTypeValue := jobType(class)
	return jobTypeValue == domain.JobFolder || jobTypeValue == domain.JobMultibranch
}

func (c *Client) jobsAt(ctx context.Context, ref *domain.JobRef, deep bool) ([]jobWire, error) {
	var target *url.URL
	if ref == nil {
		target = c.endpoint("api", "json")
	} else {
		target = c.jobEndpoint(*ref, "api", "json")
	}
	tree := jobTree
	if deep {
		tree = deepJobTree
	}
	target.RawQuery = "tree=" + url.QueryEscape(tree)
	var response jobsWire
	if _, err := c.json(ctx, http.MethodGet, target, &response); err != nil {
		return nil, err
	}
	return response.Jobs, nil
}
func (c *Client) normalizeJob(org, parent string, wire jobWire) domain.JobSummary {
	jobPath := wire.FullName
	if jobPath == "" {
		jobPath = wire.Name
		if parent != "" {
			jobPath = parent + "/" + jobPath
		}
	}
	ref := domain.JobRef{Org: org, Path: jobPath}
	var last *domain.BuildState
	if wire.LastBuild != nil {
		last = buildState(wire.LastBuild)
	}
	return domain.JobSummary{Ref: ref, Org: org, Name: wire.Name, Path: jobPath, Type: jobType(wire.Class), Status: statusColor(wire.Color, wire.Disabled), Buildable: wire.Buildable, LastBuild: last}
}
func (c *Client) jobsUnder(ctx context.Context, org, folder string, recursive bool) ([]jobWire, []string, error) {
	var start *domain.JobRef
	if folder != "" {
		start = &domain.JobRef{Org: org, Path: folder}
	}
	root, err := c.jobsAt(ctx, start, recursive)
	if err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" && folder != "" {
			return nil, nil, errs.JobNotFound(domain.JobRef{Org: org, Path: folder}.String())
		}
		return nil, nil, err
	}
	result := make([]jobWire, 0, len(root))
	paths := make([]string, 0, len(root))
	type queued struct {
		wire jobWire
		path string
	}
	queue := make([]queued, 0)
	var walk func(wires []jobWire, parent string)
	walk = func(wires []jobWire, parent string) {
		for _, wire := range wires {
			jobPath := wire.FullName
			if jobPath == "" {
				jobPath = wire.Name
				if parent != "" {
					jobPath = parent + "/" + jobPath
				}
			}
			result = append(result, wire)
			paths = append(paths, jobPath)
			if recursive && jobCanContainChildren(wire.Class) {
				if wire.Jobs == nil {
					queue = append(queue, queued{wire, jobPath})
				} else {
					walk(wire.Jobs, jobPath)
				}
			}
		}
	}
	walk(root, folder)
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		children, err := c.jobsAt(ctx, &domain.JobRef{Org: org, Path: current.path}, false)
		if err != nil {
			return nil, nil, err
		}
		for _, child := range children {
			childPath := child.FullName
			if childPath == "" {
				childPath = current.path + "/" + child.Name
			}
			result = append(result, child)
			paths = append(paths, childPath)
			if jobCanContainChildren(child.Class) {
				queue = append(queue, queued{child, childPath})
			}
		}
	}
	return result, paths, nil
}
func (c *Client) ListJobs(ctx context.Context, input domain.ListJobsInput) (domain.JobPage, error) {
	limit, err := domain.Limit(input.Limit, 50)
	if err != nil {
		return domain.JobPage{}, errs.InvalidArgument(err.Error())
	}
	folder := input.Folder
	cursorFilter := folder
	if len(input.Types) > 0 {
		cursorFilter += "|" + strings.Join(typeStrings(input.Types), ",")
	}
	wires, paths, err := c.jobsUnder(ctx, input.Org, folder, input.Recursive)
	if err != nil {
		return domain.JobPage{}, err
	}
	jobs := make([]domain.JobSummary, 0, len(wires))
	for i, wire := range wires {
		job := c.normalizeJob(input.Org, "", wire)
		if paths[i] != "" {
			job.Path = paths[i]
			job.Ref.Path = paths[i]
		}
		jobs = append(jobs, job)
	}
	if len(input.Types) > 0 {
		wanted := map[domain.JobType]bool{}
		for _, t := range input.Types {
			wanted[t] = true
		}
		filtered := jobs[:0]
		for _, job := range jobs {
			if wanted[job.Type] {
				filtered = append(filtered, job)
			}
		}
		jobs = filtered
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].Ref.String() < jobs[j].Ref.String() })
	after := ""
	if input.Cursor != "" {
		after, _, err = domain.DecodeCursor(input.Cursor, "jobs", input.Org, "", cursorFilter)
		if err != nil {
			return domain.JobPage{}, errs.InvalidCursor()
		}
	}
	start := 0
	for start < len(jobs) && jobs[start].Ref.String() <= after {
		start++
	}
	end := start + limit
	if end > len(jobs) {
		end = len(jobs)
	}
	page := domain.JobPage{Jobs: jobs[start:end]}
	if end < len(jobs) {
		cursor := domain.EncodeCursor("jobs", input.Org, "", cursorFilter, jobs[end-1].Ref.String(), 0)
		page.NextCursor = &cursor
	}
	return page, nil
}
func (c *Client) SearchJobs(ctx context.Context, input domain.SearchJobsInput) (domain.SearchPage, error) {
	limit, err := domain.Limit(input.Limit, 20)
	if err != nil {
		return domain.SearchPage{}, errs.InvalidArgument(err.Error())
	}
	query := strings.ToLower(strings.TrimSpace(input.Query))
	if query == "" {
		return domain.SearchPage{}, errs.InvalidArgument("query is required")
	}
	wires, paths, err := c.jobsUnder(ctx, input.Org, "", true)
	if err != nil {
		return domain.SearchPage{}, err
	}
	matches := make([]domain.SearchMatch, 0)
	for i, wire := range wires {
		job := c.normalizeJob(input.Org, "", wire)
		job.Path = paths[i]
		job.Ref.Path = paths[i]
		name := strings.ToLower(job.Name)
		full := strings.ToLower(job.Path)
		description := strings.ToLower(wire.Description)
		matched := []string{}
		score := 0.0
		switch {
		case name == query:
			score = 1
			matched = []string{"name"}
		case strings.HasPrefix(name, query):
			score = .9
			matched = []string{"name"}
		case strings.Contains(name, query):
			score = .8
			matched = []string{"name"}
		case strings.Contains(full, query):
			score = .7
			matched = []string{"path"}
		case tokensIn(query, name+" "+full):
			score = .6
			matched = []string{"name", "path"}
		case strings.Contains(description, query):
			score = .4
			matched = []string{"description"}
		}
		if score > 0 {
			matches = append(matches, domain.SearchMatch{JobSummary: job, Score: score, MatchedOn: matched})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Ref.String() < matches[j].Ref.String()
	})
	after := ""
	if input.Cursor != "" {
		after, _, err = domain.DecodeCursor(input.Cursor, "search", input.Org, input.Query, "")
		if err != nil {
			return domain.SearchPage{}, errs.InvalidCursor()
		}
	}
	start := 0
	for start < len(matches) && matches[start].Ref.String() <= after {
		start++
	}
	end := start + limit
	if end > len(matches) {
		end = len(matches)
	}
	page := domain.SearchPage{Matches: matches[start:end]}
	if end < len(matches) {
		cursor := domain.EncodeCursor("search", input.Org, input.Query, "", matches[end-1].Ref.String(), 0)
		page.NextCursor = &cursor
	}
	return page, nil
}
func tokensIn(query, target string) bool {
	for _, token := range strings.Fields(query) {
		if !strings.Contains(target, token) {
			return false
		}
	}
	return true
}
func typeStrings(types []domain.JobType) []string {
	out := make([]string, len(types))
	for i, t := range types {
		out[i] = string(t)
	}
	sort.Strings(out)
	return out
}
func (c *Client) GetJob(ctx context.Context, ref domain.JobRef) (domain.JobDetail, error) {
	target := c.jobEndpoint(ref, "api", "json")
	target.RawQuery = "tree=" + url.QueryEscape("name,fullName,displayName,description,url,_class,color,buildable,disabled,estimatedDuration,lastBuild[number,result,building,duration],lastSuccessfulBuild[number,result,building,duration],lastFailedBuild[number,result,building,duration],property[parameterDefinitions[name,description,type,_class,defaultParameterValue[value],choices]],actions[parameterDefinitions[name,description,type,_class,defaultParameterValue[value],choices]]")
	var wire jobWire
	if _, err := c.json(ctx, http.MethodGet, target, &wire); err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return domain.JobDetail{}, errs.JobNotFound(ref.String())
		}
		return domain.JobDetail{}, err
	}
	summary := c.normalizeJob(ref.Org, "", wire)
	summary.Ref = ref
	summary.Org = ref.Org
	summary.Path = ref.Path
	return domain.JobDetail{JobSummary: summary, Description: wire.Description, Disabled: wire.Disabled, Parameterized: len(c.parameters(wire)) > 0, LastSuccessfulBuild: buildState(wire.LastSuccessfulBuild), LastFailedBuild: buildState(wire.LastFailedBuild), EstimatedDuration: wire.EstimatedDuration, URL: wire.URL}, nil
}
func buildState(wire *buildWire) *domain.BuildState {
	if wire == nil {
		return nil
	}
	return &domain.BuildState{Number: wire.Number, Status: statusResult(resultValue(wire.Result), wire.Building), Result: wire.Result, Building: wire.Building, Duration: wire.Duration}
}
func (c *Client) GetJobParameters(ctx context.Context, ref domain.JobRef) ([]domain.JobParameter, error) {
	target := c.jobEndpoint(ref, "api", "json")
	target.RawQuery = "tree=" + url.QueryEscape("property[parameterDefinitions[name,description,type,_class,defaultParameterValue[value],choices]],actions[parameterDefinitions[name,description,type,_class,defaultParameterValue[value],choices]]")
	var wire jobWire
	if _, err := c.json(ctx, http.MethodGet, target, &wire); err != nil {
		if errs.CodeOf(err) == "RESOURCE_NOT_FOUND" {
			return nil, errs.JobNotFound(ref.String())
		}
		return nil, err
	}
	return c.parameters(wire), nil
}
func (c *Client) parameters(wire jobWire) []domain.JobParameter {
	var parameters []domain.JobParameter
	byName := map[string]struct{}{}
	for _, raw := range append(wire.Properties, wire.Actions...) {
		var action struct {
			Definitions []struct {
				Name        string `json:"name"`
				Description string `json:"description"`
				Type        string `json:"type"`
				Class       string `json:"_class"`
				Default     *struct {
					Value any `json:"value"`
				} `json:"defaultParameterValue"`
				Choices []string `json:"choices"`
			} `json:"parameterDefinitions"`
		}
		if json.Unmarshal(raw, &action) != nil {
			continue
		}
		for _, definition := range action.Definitions {
			if _, exists := byName[definition.Name]; exists {
				continue
			}
			kind := parameterType(definition.Type, definition.Class)
			parameter := domain.JobParameter{Name: definition.Name, Type: kind, Required: definition.Default == nil, Description: definition.Description, Choices: definition.Choices, ProviderType: definition.Class, HasDefault: definition.Default != nil}
			if definition.Default != nil && kind != "password" {
				parameter.DefaultValue = definition.Default.Value
			}
			parameters = append(parameters, parameter)
			byName[definition.Name] = struct{}{}
		}
	}
	sort.Slice(parameters, func(i, j int) bool { return parameters[i].Name < parameters[j].Name })
	return parameters
}
func parameterType(typ, class string) string {
	value := strings.ToLower(typ + " " + class)
	switch {
	case strings.Contains(value, "password"):
		return "password"
	case strings.Contains(value, "boolean"):
		return "boolean"
	case strings.Contains(value, "choice"):
		return "choice"
	case strings.Contains(value, "text"):
		return "text"
	case strings.Contains(value, "string"):
		return "string"
	case strings.Contains(value, "file"):
		return "file"
	default:
		return "unknown"
	}
}
