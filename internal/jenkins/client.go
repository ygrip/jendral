package jenkins

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

// 64MiB: real orgs can return >19MB for the deep job-tree fetch (job search / job list --recursive).
const maxJSON = 64 << 20
const maxDiagnostic = 4 << 10

type Client struct {
	base                              *url.URL
	username, token                   string
	http                              *http.Client
	now                               func() time.Time
	timeout, healthTimeout, queueWait time.Duration
}

type closeWithCancel struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r closeWithCancel) Close() error {
	err := r.ReadCloser.Close()
	r.cancel()
	return err
}

func New(rawURL, username, token string, client *http.Client) (*Client, error) {
	base, err := url.Parse(rawURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("invalid Jenkins URL")
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{base: base, username: username, token: token, http: client, now: time.Now, timeout: 30 * time.Second, healthTimeout: 10 * time.Second, queueWait: 10 * time.Second}, nil
}
func (c *Client) endpoint(parts ...string) *url.URL {
	u := *c.base
	raw := strings.TrimRight(c.base.EscapedPath(), "/")
	decoded := strings.TrimRight(c.base.Path, "/")
	for _, part := range parts {
		raw += "/" + url.PathEscape(part)
		decoded += "/" + part
	}
	u.Path = decoded
	u.RawPath = raw
	u.RawQuery = ""
	u.Fragment = ""
	return &u
}
func (c *Client) jobEndpoint(ref domain.JobRef, tail ...string) *url.URL {
	parts := make([]string, 0, len(strings.Split(ref.Path, "/"))*2+len(tail))
	for _, segment := range strings.Split(ref.Path, "/") {
		parts = append(parts, "job", segment)
	}
	parts = append(parts, tail...)
	return c.endpoint(parts...)
}
func (c *Client) buildEndpoint(ref domain.BuildRef, tail ...string) *url.URL {
	return c.jobEndpoint(domain.JobRef{Org: ref.Org, Path: ref.Job}, append([]string{strconv.Itoa(ref.Number)}, tail...)...)
}
func (c *Client) request(ctx context.Context, method string, target *url.URL, body io.Reader) (*http.Response, error) {
	var cancel context.CancelFunc
	if _, ok := ctx.Deadline(); !ok {
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		if cancel != nil {
			cancel()
		}
		return nil, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "create Jenkins request", err)
	}
	request.SetBasicAuth(c.username, c.token)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "jendral/1")
	if body != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	response, err := c.http.Do(request)
	if err != nil {
		ctxErr := ctx.Err()
		if cancel != nil {
			cancel()
		}
		if ctxErr != nil {
			return nil, errs.Wrap(errs.Provider, "PROVIDER_TIMEOUT", "Jenkins request timed out", ctxErr)
		}
		return nil, errs.Wrap(errs.Provider, "ORG_UNREACHABLE", "Jenkins request failed", err)
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		if cancel != nil {
			response.Body = closeWithCancel{ReadCloser: response.Body, cancel: cancel}
		}
		return response, nil
	}
	if cancel != nil {
		cancel()
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		response.Body.Close()
		return nil, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned an unsafe redirect")
	}
	defer response.Body.Close()
	io.CopyN(io.Discard, response.Body, maxDiagnostic)
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return nil, errs.New(errs.Provider, "AUTH_FAILED", "Jenkins authentication failed")
	case http.StatusForbidden:
		return nil, errs.New(errs.Provider, "PERMISSION_DENIED", "Jenkins denied permission")
	case http.StatusNotFound:
		return nil, errs.New(errs.Provider, "RESOURCE_NOT_FOUND", "Jenkins resource was not found")
	default:
		return nil, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned an error response")
	}
}

func (c *Client) doNoRedirect(request *http.Request) (*http.Response, error) {
	client := *c.http
	client.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		if request.Context().Err() != nil {
			return nil, errs.Wrap(errs.Provider, "PROVIDER_TIMEOUT", "Jenkins request timed out", request.Context().Err())
		}
		return nil, errs.Wrap(errs.Provider, "ORG_UNREACHABLE", "Jenkins request failed", err)
	}
	return response, nil
}
func (c *Client) json(ctx context.Context, method string, target *url.URL, output any) (http.Header, error) {
	response, err := c.request(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(response.Body, maxJSON+1))
	if err := decoder.Decode(output); err != nil {
		return nil, errs.Wrap(errs.Provider, "PROVIDER_ERROR", "Jenkins returned malformed JSON", err)
	}
	return response.Header, nil
}
func (c *Client) Health(ctx context.Context) (domain.ProviderInfo, error) {
	start := c.now()
	healthCtx, cancel := context.WithTimeout(ctx, c.healthTimeout)
	defer cancel()
	var root struct{}
	headers, err := c.json(healthCtx, http.MethodGet, c.endpoint("api", "json"), &root)
	if err != nil {
		return domain.ProviderInfo{Name: "jenkins", Reachable: false}, err
	}
	var who struct {
		Authenticated bool `json:"authenticated"`
	}
	if _, err := c.json(healthCtx, http.MethodGet, c.endpoint("whoAmI", "api", "json"), &who); err != nil {
		return domain.ProviderInfo{Name: "jenkins", Reachable: true}, err
	}
	if !who.Authenticated {
		return domain.ProviderInfo{Name: "jenkins", Reachable: true, Version: headers.Get("X-Jenkins"), LatencyMS: c.now().Sub(start).Milliseconds()}, errs.New(errs.Provider, "AUTH_FAILED", "Jenkins authentication failed")
	}
	return domain.ProviderInfo{Name: "jenkins", Reachable: true, Authenticated: true, Version: headers.Get("X-Jenkins"), LatencyMS: c.now().Sub(start).Milliseconds()}, nil
}
func statusColor(color string, disabled bool) domain.JobStatus {
	if disabled || strings.HasSuffix(color, "_disabled") {
		return domain.JobDisabled
	}
	if strings.HasSuffix(color, "_anime") {
		return domain.JobRunning
	}
	switch strings.TrimSuffix(color, "_anime") {
	case "blue", "green":
		return domain.JobSuccess
	case "red":
		return domain.JobFailure
	case "yellow":
		return domain.JobUnstable
	case "aborted":
		return domain.JobFailure
	case "notbuilt", "grey", "disabled":
		return domain.JobNeverBuilt
	default:
		return domain.JobUnknown
	}
}
func statusResult(result string, building bool) domain.BuildStatus {
	if building {
		return domain.BuildRunning
	}
	switch strings.ToUpper(result) {
	case "SUCCESS":
		return domain.BuildSuccess
	case "FAILURE":
		return domain.BuildFailure
	case "UNSTABLE":
		return domain.BuildUnstable
	case "ABORTED":
		return domain.BuildAborted
	case "NOT_BUILT":
		return domain.BuildNotBuilt
	case "":
		return domain.BuildQueued
	default:
		return domain.BuildUnknown
	}
}
func jobType(class string) domain.JobType {
	switch {
	case strings.Contains(class, "Folder"):
		return domain.JobFolder
	case strings.Contains(class, "WorkflowJob"):
		return domain.JobPipeline
	case strings.Contains(class, "FreeStyleProject"):
		return domain.JobFreestyle
	case strings.Contains(class, "MultiBranch"):
		return domain.JobMultibranch
	default:
		return domain.JobOther
	}
}
func sameOrigin(base, candidate *url.URL) bool {
	return candidate.Scheme == base.Scheme && candidate.Host == base.Host
}
func cleanArtifactPath(value string) (string, error) {
	if value == "" || strings.HasPrefix(value, "/") || path.Clean(value) != value || strings.Contains(value, "\\") {
		return "", fmt.Errorf("invalid artifact path")
	}
	return value, nil
}
