package app

import (
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/orgresolve"
)

func normalizeJobSelector(config orgconfig.File, selector, explicit string) (string, error) {
	return normalizeJenkinsURL(config, selector, explicit, false)
}

func normalizeBuildSelector(config orgconfig.File, selector, explicit string) (string, error) {
	return normalizeJenkinsURL(config, selector, explicit, true)
}

func normalizeJenkinsURL(config orgconfig.File, selector, explicit string, build bool) (string, error) {
	lower := strings.ToLower(selector)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return selector, nil
	}
	target, err := url.Parse(selector)
	if err != nil || target.Host == "" || (!strings.EqualFold(target.Scheme, "http") && !strings.EqualFold(target.Scheme, "https")) || target.User != nil || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" {
		return "", errs.InvalidArgument("Jenkins selector must be an HTTP(S) job or build URL without query or fragment")
	}

	targetPath := target.EscapedPath()
	type match struct {
		name     string
		basePath string
	}
	matches := make([]match, 0, len(config.Orgs))
	longest := -1
	for name, org := range config.Orgs {
		base, parseErr := url.Parse(org.Normalized().URL)
		if parseErr != nil || !strings.EqualFold(target.Host, base.Host) {
			continue
		}
		basePath := strings.TrimRight(base.EscapedPath(), "/")
		if basePath != "" && targetPath != basePath && !strings.HasPrefix(targetPath, basePath+"/") {
			continue
		}
		if len(basePath) > longest {
			matches = matches[:0]
			longest = len(basePath)
		}
		if len(basePath) == longest {
			matches = append(matches, match{name: name, basePath: basePath})
		}
	}
	if len(matches) == 0 {
		return "", selectorURLMismatch(config)
	}
	selected := -1
	for i := range matches {
		if matches[i].name == explicit {
			selected = i
			break
		}
	}
	if selected < 0 && len(matches) == 1 {
		selected = 0
	}
	if selected < 0 {
		return "", selectorURLAmbiguous(config)
	}
	org := matches[selected]
	route := strings.TrimPrefix(targetPath, org.basePath)
	if route == "" {
		return "", errs.InvalidArgument("Jenkins URL does not identify a job or build")
	}
	segments := strings.Split(strings.Trim(route, "/"), "/")
	if build {
		if len(segments) < 3 {
			return "", errs.InvalidArgument("Jenkins build URL must end in a build number after its job path")
		}
	}
	var number int
	if build {
		var parseErr error
		number, parseErr = strconv.Atoi(segments[len(segments)-1])
		if parseErr != nil || number <= 0 {
			return "", errs.InvalidArgument("Jenkins build URL must end in a positive build number")
		}
		segments = segments[:len(segments)-1]
	}
	if len(segments) == 0 || len(segments)%2 != 0 {
		return "", errs.InvalidArgument("Jenkins URL must contain repeated /job/<name> path segments")
	}
	jobs := make([]string, 0, len(segments)/2)
	for i := 0; i < len(segments); i += 2 {
		if segments[i] != "job" || segments[i+1] == "" {
			return "", errs.InvalidArgument("Jenkins URL must contain repeated /job/<name> path segments")
		}
		name, unescapeErr := url.PathUnescape(segments[i+1])
		if unescapeErr != nil || name == "" {
			return "", errs.InvalidArgument("Jenkins URL contains an invalid job path")
		}
		jobs = append(jobs, name)
	}
	job := strings.Join(jobs, "/")
	if build {
		return domain.BuildRef{Org: org.name, Job: job, Number: number}.String(), nil
	}
	return domain.JobRef{Org: org.name, Path: job}.String(), nil
}

func selectorURLMismatch(config orgconfig.File) error {
	if len(config.Orgs) == 0 {
		return errs.OrgNotConfigured()
	}
	orgURLs := configuredOrgURLs(config)
	err := errs.New(errs.Input, "ORG_URL_NOT_CONFIGURED", "Jenkins URL does not match a configured organization URL; configured org URLs: "+strings.Join(orgURLs, ", "))
	err.Details = map[string]any{"configuredOrgs": orgURLs}
	return err
}

func selectorURLAmbiguous(config orgconfig.File) error {
	orgURLs := configuredOrgURLs(config)
	err := errs.New(errs.Input, "ORG_URL_AMBIGUOUS", "Jenkins URL matches multiple configured organizations; configured org URLs: "+strings.Join(orgURLs, ", "))
	err.Details = map[string]any{"configuredOrgs": orgURLs}
	return err
}

func configuredOrgURLs(config orgconfig.File) []string {
	orgURLs := make([]string, 0, len(config.Orgs))
	for name, org := range config.Orgs {
		orgURLs = append(orgURLs, name+"="+org.Normalized().URL)
	}
	sort.Strings(orgURLs)
	return orgURLs
}

func (s *Service) ResolveBuildRef(selector, explicit string) (domain.BuildRef, error) {
	config := s.Config().Config
	normalized, err := normalizeBuildSelector(config, selector, explicit)
	if err != nil {
		return domain.BuildRef{}, err
	}
	parsed, err := domain.ParseBuildSelector(normalized)
	if err != nil {
		return domain.BuildRef{}, errs.InvalidArgument(err.Error())
	}
	name, _, err := orgresolve.Resolve(config, s.Directory, explicit, parsed.Org)
	if err != nil {
		return domain.BuildRef{}, err
	}
	return domain.BuildRef{Org: name, Job: parsed.Job, Number: parsed.Number}, nil
}
