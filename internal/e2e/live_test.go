//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/jenkins"
)

func TestLiveControllerHealth(t *testing.T) {
	client := liveClient(t)
	health, err := client.Health(context.Background())
	if err != nil || !health.Reachable || !health.Authenticated {
		t.Fatalf("health %#v %v", health, err)
	}
}

func TestLiveDiscoveryArtifactAndStop(t *testing.T) {
	client := liveClient(t)
	ctx := context.Background()
	jobs, err := client.ListJobs(ctx, domain.ListJobsInput{Org: "work", Recursive: true})
	if err != nil || len(jobs.Jobs) < 4 {
		t.Fatalf("jobs %#v %v", jobs, err)
	}
	started, err := client.StartBuild(ctx, domain.ValidatedStartBuildInput{Ref: domain.JobRef{Org: "work", Path: "artifacts"}})
	if err != nil {
		t.Fatalf("artifact build %#v %v", started, err)
	}
	artifactRef, err := waitForBuild(ctx, client, "artifacts", started.Build)
	if err != nil {
		t.Fatal(err)
	}
	var detail domain.BuildDetail
	for deadline := time.Now().Add(45 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		detail, err = client.GetBuild(ctx, artifactRef)
		if err == nil && !detail.Building {
			break
		}
	}
	if err != nil || detail.Building {
		t.Fatalf("artifact build did not finish: %#v %v", detail, err)
	}
	artifacts, err := client.ListArtifacts(ctx, artifactRef)
	if err != nil || len(artifacts) != 2 {
		t.Fatalf("artifacts %#v %v", artifacts, err)
	}
	stream, err := client.GetArtifact(ctx, domain.ArtifactInput{Ref: artifactRef, Path: "out.txt"})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Reader.Close()
	if data, _ := io.ReadAll(stream.Reader); string(data) != "hello\n" {
		t.Fatalf("text artifact %q", data)
	}
	running, err := client.StartBuild(ctx, domain.ValidatedStartBuildInput{Ref: domain.JobRef{Org: "work", Path: "stoppable"}})
	if err != nil {
		t.Fatalf("stoppable build %#v %v", running, err)
	}
	stoppableRef, err := waitForBuild(ctx, client, "stoppable", running.Build)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.StopBuild(ctx, stoppableRef); err != nil {
		t.Fatal(err)
	}
}

func TestLiveComputedFolderScans(t *testing.T) {
	client := liveClient(t)
	ctx := context.Background()
	for _, test := range []struct {
		path   string
		target domain.ScanTarget
	}{
		{path: "org-scan", target: domain.ScanOrganization},
		{path: "repository-scan", target: domain.ScanRepository},
	} {
		ref := domain.JobRef{Org: "work", Path: test.path}
		result, err := client.Scan(ctx, domain.ScanInput{Ref: ref, Target: test.target})
		if err != nil || result.Ref != ref || result.Target != test.target || result.Status != "scan_requested" {
			t.Fatalf("scan %#v %v", result, err)
		}
		log, err := waitForScanLog(ctx, client, ref, test.target)
		if err != nil || log.Ref != ref || log.Target != test.target || log.Text == "" {
			t.Fatalf("scan log %#v %v", log, err)
		}
		if test.target == domain.ScanRepository {
			jobs, err := waitForMultibranchJobs(ctx, client, ref.Path)
			if err != nil {
				t.Fatalf("multibranch jobs %#v %v", jobs, err)
			}
		}
	}
}

func waitForScanLog(ctx context.Context, client *jenkins.Client, ref domain.JobRef, target domain.ScanTarget) (domain.ScanLog, error) {
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		log, err := client.GetScanLog(ctx, domain.ScanLogInput{Ref: ref, Target: target})
		if err == nil && log.Text != "" {
			return log, nil
		}
		time.Sleep(time.Second)
	}
	return domain.ScanLog{}, fmt.Errorf("scan log for %s did not become available", ref)
}

func waitForMultibranchJobs(ctx context.Context, client *jenkins.Client, path string) (domain.JobPage, error) {
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		jobs, err := client.ListJobs(ctx, domain.ListJobsInput{Org: "work", Folder: path, Recursive: true, Types: []domain.JobType{domain.JobPipeline}})
		if err == nil && len(jobs.Jobs) > 0 {
			return jobs, nil
		}
		time.Sleep(time.Second)
	}
	return domain.JobPage{}, fmt.Errorf("multibranch jobs for %s did not become available", path)
}

func waitForBuild(ctx context.Context, client *jenkins.Client, job string, ref *domain.BuildRef) (domain.BuildRef, error) {
	if ref != nil {
		return *ref, nil
	}
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		builds, err := client.ListBuilds(ctx, domain.ListBuildsInput{Ref: domain.JobRef{Org: "work", Path: job}, Limit: 1})
		if err == nil && len(builds.Builds) > 0 {
			return builds.Builds[0].Ref, nil
		}
		time.Sleep(time.Second)
	}
	return domain.BuildRef{}, fmt.Errorf("queued %s build did not start", job)
}

func liveClient(t *testing.T) *jenkins.Client {
	t.Helper()
	if os.Getenv("JENDRAL_E2E") != "1" {
		t.Skip("set JENDRAL_E2E=1 to run live controller test")
	}
	url, username, token := os.Getenv("JENDRAL_E2E_URL"), os.Getenv("JENDRAL_E2E_USERNAME"), os.Getenv("JENDRAL_E2E_TOKEN")
	if url == "" || username == "" || token == "" {
		t.Fatal("JENDRAL_E2E_URL, JENDRAL_E2E_USERNAME, and JENDRAL_E2E_TOKEN are required")
	}
	client, err := jenkins.New(url, username, token, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client
}
