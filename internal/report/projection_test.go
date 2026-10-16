package report

import (
	"testing"

	"github.com/ygrip/jendral/internal/domain"
)

func TestProjectSelectsNestedJobFields(t *testing.T) {
	result := "SUCCESS"
	job := domain.JobDetail{
		JobSummary:        domain.JobSummary{Name: "demo", LastBuild: &domain.BuildState{Number: 7, Status: domain.BuildSuccess, Result: &result, Duration: 42}},
		EstimatedDuration: 99,
	}
	got, err := Project(job, []string{"name", "lastBuild.number", "lastBuild.result", "estimatedDuration"}, false)
	if err != nil {
		t.Fatal(err)
	}
	data := got.(map[string]any)
	if data["name"] != "demo" || data["estimatedDuration"] != float64(99) {
		t.Fatalf("data=%#v", data)
	}
	last := data["lastBuild"].(map[string]any)
	if last["number"] != float64(7) || last["result"] != "SUCCESS" || len(last) != 2 {
		t.Fatalf("last=%#v", last)
	}
}

func TestProjectBuildListRetainsCursor(t *testing.T) {
	result := "FAILURE"
	cursor := "next"
	page := domain.BuildPage{Builds: []domain.BuildSummary{{Number: 3, Status: domain.BuildFailure, Result: &result, Building: false, Duration: 12}}, NextCursor: &cursor}
	got, err := Project(page, []string{"number", "result", "duration"}, true)
	if err != nil {
		t.Fatal(err)
	}
	data := got.(map[string]any)
	if data["nextCursor"] != "next" {
		t.Fatalf("data=%#v", data)
	}
	build := data["builds"].([]any)[0].(map[string]any)
	if build["number"] != float64(3) || build["result"] != "FAILURE" || build["duration"] != float64(12) || len(build) != 3 {
		t.Fatalf("build=%#v", build)
	}
}

func TestProjectRejectsUnknownAndDuplicateFields(t *testing.T) {
	job := domain.JobDetail{}
	for _, fields := range [][]string{{"missing"}, {"name", "name"}, {"lastBuild.missing"}} {
		if _, err := Project(job, fields, false); err == nil {
			t.Fatalf("fields=%v accepted", fields)
		}
	}
}
