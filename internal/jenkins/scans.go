package jenkins

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
)

const (
	defaultScanLogLimit int64 = 64 << 10
	maxScanLogLimit     int64 = 1 << 20
)

type scanTargetWire struct {
	Class     string `json:"_class"`
	Buildable bool   `json:"buildable"`
	Disabled  bool   `json:"disabled"`
}

func validScanTarget(target domain.ScanTarget) bool {
	return target == domain.ScanOrganization || target == domain.ScanRepository
}

func repositoryScanClass(class string) bool {
	return strings.HasSuffix(class, "MultiBranchProject")
}

func (c *Client) scanTarget(ctx context.Context, input domain.ScanInput) error {
	if !validScanTarget(input.Target) {
		return errs.InvalidArgument("scan target is invalid")
	}
	target := c.jobEndpoint(input.Ref, "api", "json")
	target.RawQuery = "tree=" + url.QueryEscape("_class,buildable,disabled")
	var wire scanTargetWire
	if _, err := c.json(ctx, http.MethodGet, target, &wire); err != nil {
		return err
	}
	matches := input.Target == domain.ScanOrganization && wire.Class == "jenkins.branch.OrganizationFolder" || input.Target == domain.ScanRepository && repositoryScanClass(wire.Class)
	if !matches {
		err := errs.New(errs.Input, "SCAN_TARGET_TYPE_MISMATCH", "job type does not match scan target")
		err.Details = map[string]string{"ref": input.Ref.String(), "expected": string(input.Target)}
		return err
	}
	if !wire.Buildable || wire.Disabled {
		err := errs.New(errs.Refusal, "SCAN_NOT_BUILDABLE", "computed folder cannot be scanned")
		err.Details = map[string]string{"ref": input.Ref.String(), "expected": string(input.Target)}
		return err
	}
	return nil
}

func (c *Client) Scan(ctx context.Context, input domain.ScanInput) (domain.ScanResult, error) {
	if err := c.scanTarget(ctx, input); err != nil {
		return domain.ScanResult{}, err
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	target := c.jobEndpoint(input.Ref, "build")
	target.RawQuery = "delay=0sec"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), nil)
	if err != nil {
		return domain.ScanResult{}, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "create Jenkins request", err)
	}
	request.SetBasicAuth(c.username, c.token)
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "jendral/1")
	response, err := c.doNoRedirect(request)
	if err != nil {
		return domain.ScanResult{}, err
	}
	defer response.Body.Close()
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return domain.ScanResult{Ref: input.Ref, Target: input.Target, Status: "scan_requested"}, nil
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		location := response.Header.Get("Location")
		redirect, parseErr := target.Parse(location)
		if location != "" && parseErr == nil && sameOrigin(c.base, redirect) {
			return domain.ScanResult{Ref: input.Ref, Target: input.Target, Status: "scan_requested"}, nil
		}
		return domain.ScanResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned an unsafe redirect")
	}
	io.CopyN(io.Discard, response.Body, maxDiagnostic)
	switch response.StatusCode {
	case http.StatusUnauthorized:
		return domain.ScanResult{}, errs.New(errs.Provider, "AUTH_FAILED", "Jenkins authentication failed")
	case http.StatusForbidden:
		return domain.ScanResult{}, errs.New(errs.Provider, "PERMISSION_DENIED", "Jenkins denied permission")
	case http.StatusNotFound:
		return domain.ScanResult{}, errs.New(errs.Provider, "RESOURCE_NOT_FOUND", "Jenkins resource was not found")
	default:
		return domain.ScanResult{}, errs.New(errs.Provider, "PROVIDER_ERROR", "Jenkins returned an error response")
	}
}

func trimIncompleteUTF8(value []byte) []byte {
	for len(value) > 0 && !utf8.Valid(value) {
		_, size := utf8.DecodeLastRune(value)
		value = value[:len(value)-size]
	}
	return value
}

func (c *Client) GetScanLog(ctx context.Context, input domain.ScanLogInput) (domain.ScanLog, error) {
	if input.LimitBytes == 0 {
		input.LimitBytes = defaultScanLogLimit
	}
	if input.LimitBytes < 1 || input.LimitBytes > maxScanLogLimit {
		return domain.ScanLog{}, errs.InvalidArgument("scan log limit must be between 1 and 1048576 bytes")
	}
	if err := c.scanTarget(ctx, domain.ScanInput{Ref: input.Ref, Target: input.Target}); err != nil {
		return domain.ScanLog{}, err
	}
	response, err := c.request(ctx, http.MethodGet, c.jobEndpoint(input.Ref, "computation", "consoleText"), nil)
	if err != nil {
		var coded *errs.Error
		if errors.As(err, &coded) && coded.Code == "RESOURCE_NOT_FOUND" {
			return domain.ScanLog{}, errs.New(errs.Input, "SCAN_LOG_NOT_FOUND", "scan log was not found")
		}
		return domain.ScanLog{}, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, input.LimitBytes+1))
	if err != nil {
		return domain.ScanLog{}, errs.Wrap(errs.Provider, "PROVIDER_ERROR", "read Jenkins scan log", err)
	}
	truncated := int64(len(data)) > input.LimitBytes
	if truncated {
		data = data[:input.LimitBytes]
	}
	return domain.ScanLog{Ref: input.Ref, Target: input.Target, Text: string(trimIncompleteUTF8(data)), Truncated: truncated}, nil
}
