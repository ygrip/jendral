package orgresolve

import (
	"sort"
	"strings"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/projectbind"
)

func Resolve(config orgconfig.File, directory, explicit, canonical string) (string, orgconfig.Org, error) {
	if canonical != "" && explicit != "" && canonical != explicit {
		return "", orgconfig.Org{}, errs.OrgConflict()
	}
	name := canonical
	if name == "" {
		name = explicit
	}
	if name == "" && directory != "" {
		binding, err := projectbind.Load(directory)
		if err != nil {
			return "", orgconfig.Org{}, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "read repository binding", err)
		}
		name = binding.Org
	}
	if name == "" {
		name = config.DefaultOrg
	}
	if name == "" {
		if len(config.Orgs) == 0 {
			return "", orgconfig.Org{}, errs.OrgNotConfigured()
		}
		configured := make([]string, 0, len(config.Orgs))
		for orgName, org := range config.Orgs {
			configured = append(configured, orgName+"="+org.Normalized().URL)
		}
		sort.Strings(configured)
		err := errs.New(errs.Input, "ORG_REQUIRED", "pass org; configured Jenkins organizations: "+strings.Join(configured, ", "))
		err.Details = map[string]any{"configuredOrgs": configured}
		return "", orgconfig.Org{}, err
	}
	org, ok := config.Orgs[name]
	if !ok {
		return "", orgconfig.Org{}, errs.OrgNotFound(name)
	}
	return name, org, nil
}
func FromJob(config orgconfig.File, directory, explicit string, selector domain.JobSelector) (string, orgconfig.Org, error) {
	return Resolve(config, directory, explicit, selector.Org)
}
func FromBuild(config orgconfig.File, directory, explicit string, selector domain.BuildSelector) (string, orgconfig.Org, error) {
	return Resolve(config, directory, explicit, selector.Org)
}
