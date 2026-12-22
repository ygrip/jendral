package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/ygrip/jendral/internal/app"
	"github.com/ygrip/jendral/internal/configstore"
	"github.com/ygrip/jendral/internal/credentials"
	"github.com/ygrip/jendral/internal/domain"
	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/ipc"
	"github.com/ygrip/jendral/internal/jenkins"
	mcpserver "github.com/ygrip/jendral/internal/mcp"
	"github.com/ygrip/jendral/internal/mcpconfig"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/ygrip/jendral/internal/projectbind"
	"github.com/ygrip/jendral/internal/provider"
	"github.com/ygrip/jendral/internal/report"
)

const ipcServerID = "mcp"

func build() (*app.Service, *configstore.Store, error) {
	config, path, err := orgconfig.Load()
	if err != nil {
		return nil, nil, errs.Wrap(errs.Input, "INVALID_ORG_CONFIG", "load Jendral config", err)
	}
	dir, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	store := configstore.New(config, path)
	svc := app.New(store.Load, dir, credentials.Keyring{}, func(_ string, org orgconfig.Org, token string) (provider.Provider, error) {
		return jenkins.New(org.Normalized().URL, org.Username, token, nil)
	})
	return svc, store, nil
}
func service() (*app.Service, error) {
	svc, _, err := build()
	return svc, err
}
func isNoServerRunning(err error) bool {
	return errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED)
}
func reformat(args []string) []string {
	takesValue := map[string]bool{"--url": true, "--username": true, "--token-env": true, "--token-keychain": true, "--token": true, "--org": true, "--limit": true, "--cursor": true, "--status": true, "--type": true, "--offset": true, "--limit-bytes": true, "--tail": true, "--output": true, "--fields": true, "--poll": true, "--stage": true, "--timeout": true, "-p": true, "--param": true}
	flags, pos := []string{}, []string{}
	for i := 0; i < len(args); i++ {
		value := args[i]
		if strings.HasPrefix(value, "-") {
			flags = append(flags, value)
			if takesValue[value] && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			pos = append(pos, value)
		}
	}
	return append(flags, pos...)
}
func parse(name string, _ []string, stderr io.Writer) (*flag.FlagSet, error) {
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.SetOutput(stderr)
	return set, nil
}
func output(stdout, stderr io.Writer, jsonOutput bool, org string, data any, err error) int {
	if err != nil {
		return report.Error(stderr, jsonOutput, err)
	}
	if data == nil {
		return 0
	}
	if jsonOutput {
		_ = report.JSON(stdout, org, data)
		return 0
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(data); err != nil {
		return report.Error(stderr, false, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "render command output", err))
	}
	return 0
}

func projectionFields(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ",")
}

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

type doctorReport struct {
	Ready  bool          `json:"ready"`
	Checks []doctorCheck `json:"checks"`
}

func doctorCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	set, err := parse("doctor", args, stderr)
	if err != nil {
		return 2
	}
	org := set.String("org", "", "")
	jsonOutput := set.Bool("json", false, "")
	if err := set.Parse(reformat(args)); err != nil || len(set.Args()) != 0 {
		return 2
	}
	config, _, err := orgconfig.Load()
	if err != nil {
		report := doctorReport{Checks: []doctorCheck{{Name: "configuration", Status: "error", Code: "INVALID_ORG_CONFIG", Message: "load Jendral config"}}}
		output(stdout, stderr, *jsonOutput, "", report, nil)
		return 2
	}
	names := []string{*org}
	if *org == "" {
		names = make([]string, 0, len(config.Orgs))
		for name := range config.Orgs {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	if len(names) == 0 {
		report := doctorReport{Checks: []doctorCheck{{Name: "organizations", Status: "error", Code: "ORG_NOT_CONFIGURED", Message: "no Jenkins organization is configured"}}}
		output(stdout, stderr, *jsonOutput, "", report, nil)
		return 2
	}
	svc, err := service()
	if err != nil {
		return output(stdout, stderr, *jsonOutput, "", nil, err)
	}
	report := doctorReport{Ready: true, Checks: make([]doctorCheck, 0, len(names))}
	for _, name := range names {
		info, healthErr := svc.Health(ctx, name)
		if healthErr == nil {
			report.Checks = append(report.Checks, doctorCheck{Name: name, Status: "ok", Message: info.Name + " authentication succeeded"})
			continue
		}
		public := errs.PublicError(healthErr)
		report.Ready = false
		report.Checks = append(report.Checks, doctorCheck{Name: name, Status: "error", Code: public.Code, Message: public.Message})
	}
	if code := output(stdout, stderr, *jsonOutput, "", report, nil); code != 0 {
		return code
	}
	if report.Ready {
		return 0
	}
	return 2
}

func orgCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "list":
		config, _, err := orgconfig.Load()
		jsonOutput := contains(args, "--json")
		if err != nil {
			return output(stdout, stderr, jsonOutput, "", nil, errs.Wrap(errs.Input, "INVALID_ORG_CONFIG", "load config", err))
		}
		items := make([]domain.OrgSummary, 0, len(config.Orgs))
		for name, org := range config.Orgs {
			items = append(items, domain.OrgSummary{Name: name, URL: org.Normalized().URL, Default: config.DefaultOrg == name, Status: "configured"})
		}
		return output(stdout, stderr, jsonOutput, "", items, nil)
	case "show":
		if len(args) < 2 {
			return 2
		}
		config, _, err := orgconfig.Load()
		jsonOutput := contains(args, "--json")
		if err != nil {
			return output(stdout, stderr, jsonOutput, "", nil, err)
		}
		org, ok := config.Orgs[args[1]]
		if !ok {
			return output(stdout, stderr, jsonOutput, "", nil, errs.OrgNotFound(args[1]))
		}
		return output(stdout, stderr, jsonOutput, args[1], domain.OrgDetail{OrgSummary: domain.OrgSummary{Name: args[1], URL: org.Normalized().URL, Default: config.DefaultOrg == args[1], Status: "configured"}, Username: org.Username, Token: domain.TokenInfo{Type: org.Token.Type, Reference: org.Token.Value, Available: "token_missing"}}, nil)
	case "default":
		if len(args) != 2 {
			return 2
		}
		config, path, err := orgconfig.Load()
		if err != nil {
			return output(stdout, stderr, false, "", nil, err)
		}
		if _, ok := config.Orgs[args[1]]; !ok {
			return output(stdout, stderr, false, "", nil, errs.OrgNotFound(args[1]))
		}
		config.DefaultOrg = args[1]
		return output(stdout, stderr, false, "", nil, config.SaveTo(path))
	case "bind":
		if len(args) != 2 {
			return 2
		}
		return output(stdout, stderr, false, "", nil, projectbind.Save(mustCwd(), args[1]))
	case "unbind":
		return output(stdout, stderr, false, "", nil, projectbind.Remove(mustCwd()))
	case "current":
		config, _, err := orgconfig.Load()
		jsonOutput := contains(args, "--json")
		if err != nil {
			return output(stdout, stderr, jsonOutput, "", nil, err)
		}
		binding, err := projectbind.Load(mustCwd())
		if err != nil {
			return output(stdout, stderr, jsonOutput, "", nil, err)
		}
		name := binding.Org
		if name == "" {
			name = config.DefaultOrg
		}
		return output(stdout, stderr, jsonOutput, name, map[string]string{"org": name}, nil)
	case "test":
		name := ""
		if len(args) > 1 && !strings.HasPrefix(args[1], "-") {
			name = args[1]
		}
		svc, err := service()
		if err != nil {
			return output(stdout, stderr, contains(args, "--json"), "", nil, err)
		}
		info, err := svc.Health(ctx, name)
		return output(stdout, stderr, contains(args, "--json"), name, info, err)
	case "setup", "edit":
		return orgUpsert(ctx, args, stdin, stdout, stderr)
	case "remove":
		if len(args) < 2 {
			return 2
		}
		if !contains(args, "--yes") {
			return output(stdout, stderr, false, "", nil, errs.New(errs.Refusal, "OPERATION_REFUSED", "org remove requires --yes in non-interactive mode"))
		}
		config, path, err := orgconfig.Load()
		if err != nil {
			return output(stdout, stderr, false, "", nil, err)
		}
		delete(config.Orgs, args[1])
		if config.DefaultOrg == args[1] {
			config.DefaultOrg = ""
		}
		return output(stdout, stderr, false, "", nil, config.SaveTo(path))
	default:
		return 2
	}
}
func orgUpsert(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) < 2 {
		return 2
	}
	name := args[1]
	set, err := parse("org "+args[0], args[2:], stderr)
	if err != nil {
		return 2
	}
	urlValue := set.String("url", "", "")
	username := set.String("username", "", "")
	tokenEnv := set.String("token-env", "", "")
	tokenKeychain := set.String("token-keychain", "", "")
	tokenPlain := set.String("token", "", "")
	asDefault := set.Bool("default", false, "")
	nonInteractive := set.Bool("non-interactive", false, "")
	if err := set.Parse(reformat(args[2:])); err != nil {
		return 2
	}
	config, path, err := orgconfig.Load()
	if err != nil {
		return output(stdout, stderr, false, "", nil, err)
	}
	old, exists := config.Orgs[name]
	if args[0] == "edit" && !exists {
		return output(stdout, stderr, false, "", nil, errs.OrgNotFound(name))
	}
	next := old
	if args[0] == "setup" && len(args) == 2 && !*nonInteractive && isInteractiveTerminal(stdin, stdout) {
		next, err = promptSetupOrg(stdin, stdout, name, old)
		if err != nil {
			return output(stdout, stderr, false, "", nil, errs.InvalidArgument(err.Error()))
		}
	} else {
		if *urlValue != "" {
			next.URL = *urlValue
		}
		if *username != "" {
			next.Username = *username
		}
		choices := 0
		if *tokenEnv != "" {
			next.Token = orgconfig.Token{Type: "env", Value: *tokenEnv}
			choices++
		}
		if *tokenKeychain != "" {
			next.Token = orgconfig.Token{Type: "keychain", Value: *tokenKeychain}
			choices++
		}
		if *tokenPlain != "" {
			next.Token = orgconfig.Token{Type: "plain", Value: *tokenPlain}
			choices++
		}
		if choices > 1 {
			return output(stdout, stderr, false, "", nil, errs.InvalidArgument("choose one token reference"))
		}
	}
	if err := next.Validate(); err != nil {
		return output(stdout, stderr, false, "", nil, errs.Wrap(errs.Input, "INVALID_ORG_CONFIG", "validate organization", err))
	}
	token, err := credentials.Resolve(name, next.Token, credentials.Keyring{})
	if err != nil {
		return output(stdout, stderr, false, "", nil, err)
	}
	client, err := jenkins.New(next.Normalized().URL, next.Username, token, nil)
	if err != nil {
		return output(stdout, stderr, false, "", nil, err)
	}
	if _, err := client.Health(ctx); err != nil {
		return output(stdout, stderr, false, "", nil, err)
	}
	config.Orgs[name] = next.Normalized()
	if *asDefault {
		config.DefaultOrg = name
	}
	return output(stdout, stderr, false, "", nil, config.SaveTo(path))
}
func isInteractiveTerminal(stdin io.Reader, stdout io.Writer) bool {
	in, inOK := stdin.(*os.File)
	out, outOK := stdout.(*os.File)
	if !inOK || !outOK {
		return false
	}
	inInfo, inErr := in.Stat()
	outInfo, outErr := out.Stat()
	return inErr == nil && outErr == nil && inInfo.Mode()&os.ModeCharDevice != 0 && outInfo.Mode()&os.ModeCharDevice != 0
}

func promptSetupOrg(stdin io.Reader, stdout io.Writer, name string, existing orgconfig.Org) (orgconfig.Org, error) {
	reader := bufio.NewReader(stdin)
	fmt.Fprintf(stdout, "Configure Jenkins organization %q.\n", name)
	fmt.Fprintln(stdout, "Jenkins API token must be available in an environment variable.")
	url, err := promptRequired(reader, stdout, "Jenkins URL", existing.URL)
	if err != nil {
		return orgconfig.Org{}, err
	}
	username, err := promptRequired(reader, stdout, "Username", existing.Username)
	if err != nil {
		return orgconfig.Org{}, err
	}
	defaultTokenEnv := "JENDRAL_" + strings.NewReplacer("-", "_", ".", "_").Replace(strings.ToUpper(name)) + "_TOKEN"
	if existing.Token.Type == "env" {
		defaultTokenEnv = existing.Token.Value
	}
	tokenEnv, err := promptRequired(reader, stdout, "Token environment variable", defaultTokenEnv)
	if err != nil {
		return orgconfig.Org{}, err
	}
	return orgconfig.Org{URL: url, Username: username, Token: orgconfig.Token{Type: "env", Value: tokenEnv}}, nil
}

func promptRequired(reader *bufio.Reader, stdout io.Writer, label, defaultValue string) (string, error) {
	if defaultValue == "" {
		fmt.Fprintf(stdout, "%s: ", label)
	} else {
		fmt.Fprintf(stdout, "%s [%s]: ", label, defaultValue)
	}
	value, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return "", fmt.Errorf("read %s: %w", strings.ToLower(label), err)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		value = defaultValue
	}
	if value == "" {
		return "", fmt.Errorf("%s is required", strings.ToLower(label))
	}
	return value, nil
}

func configCommand(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "path":
		path, err := orgconfig.Path()
		return output(stdout, stderr, false, "", path, err)
	case "show":
		config, _, err := orgconfig.Load()
		return output(stdout, stderr, contains(args, "--json"), "", config, err)
	case "validate":
		config, _, err := orgconfig.Load()
		if err == nil {
			err = config.Validate()
		}
		return output(stdout, stderr, false, "", nil, err)
	case "reload":
		jsonOutput := contains(args, "--json")
		if err := ipc.Notify(ipcServerID); err != nil {
			if isNoServerRunning(err) {
				return output(stdout, stderr, jsonOutput, "", map[string]any{"reloaded": false, "message": "no running jendral mcp process found; other commands already read the current config"}, nil)
			}
			return output(stdout, stderr, false, "", nil, errs.Wrap(errs.Runtime, "MCP_RELOAD_FAILED", "notify running jendral mcp process", err))
		}
		return output(stdout, stderr, jsonOutput, "", map[string]any{"reloaded": true}, nil)
	default:
		return 2
	}
}
func jobCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return 2
	}
	set, err := parse("job", args[1:], stderr)
	if err != nil {
		return 2
	}
	org := set.String("org", "", "")
	limit := set.Int("limit", 0, "")
	cursor := set.String("cursor", "", "")
	jsonOutput := set.Bool("json", false, "")
	fields := set.String("fields", "", "")
	recursive := set.Bool("recursive", false, "")
	allOrgs := set.Bool("all-orgs", false, "")
	var types stringList
	set.Var(&types, "type", "")
	if err := set.Parse(reformat(args[1:])); err != nil {
		return 2
	}
	svc, err := service()
	if err != nil {
		return output(stdout, stderr, *jsonOutput, "", nil, err)
	}
	pos := set.Args()
	if *fields != "" && args[0] != "get" {
		return output(stdout, stderr, *jsonOutput, *org, nil, errs.InvalidArgument("fields is supported only by job get"))
	}
	switch args[0] {
	case "list":
		folder := ""
		if len(pos) > 0 {
			folder = pos[0]
		}
		jobTypes := make([]domain.JobType, len(types))
		for i, t := range types {
			jobTypes[i] = domain.JobType(t)
		}
		data, err := svc.ListJobs(ctx, *org, folder, *recursive, jobTypes, *limit, *cursor)
		return output(stdout, stderr, *jsonOutput, *org, data, err)
	case "search":
		if len(pos) != 1 {
			return 2
		}
		data, err := svc.SearchJobs(ctx, app.SearchInput{Query: pos[0], Org: *org, AllOrgs: *allOrgs, Limit: *limit, Cursor: *cursor})
		return output(stdout, stderr, *jsonOutput, *org, data, err)
	case "get":
		if len(pos) != 1 {
			return 2
		}
		data, err := svc.GetJob(ctx, pos[0], *org)
		var projected any = data
		if err == nil {
			projected, err = report.Project(data, projectionFields(*fields), false)
		}
		return output(stdout, stderr, *jsonOutput, *org, projected, err)
	case "parameters":
		if len(pos) != 1 {
			return 2
		}
		data, err := svc.JobParameters(ctx, pos[0], *org)
		return output(stdout, stderr, *jsonOutput, *org, data, err)
	default:
		return 2
	}
}
func buildCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return 2
	}
	if strings.HasPrefix(args[0], "wait") {
		return waitCommand(args, stdout, stderr)
	}
	set, err := parse("build", args[1:], stderr)
	if err != nil {
		return 2
	}
	org := set.String("org", "", "")
	limit := set.Int("limit", 0, "")
	cursor := set.String("cursor", "", "")
	jsonOutput := set.Bool("json", false, "")
	fields := set.String("fields", "", "")
	offset := set.Int64("offset", 0, "")
	limitBytes := set.Int64("limit-bytes", 0, "")
	outputPath := set.String("output", "", "")
	defaults := set.Bool("defaults", false, "")
	var parameters stringList
	set.Var(&parameters, "param", "")
	set.Var(&parameters, "p", "")
	var statuses stringList
	set.Var(&statuses, "status", "")
	if err := set.Parse(reformat(args[1:])); err != nil {
		return 2
	}
	svc, err := service()
	if err != nil {
		return output(stdout, stderr, *jsonOutput, "", nil, err)
	}
	pos := set.Args()
	if *fields != "" && args[0] != "list" && args[0] != "get" {
		return output(stdout, stderr, *jsonOutput, *org, nil, errs.InvalidArgument("fields is supported only by build list and build get"))
	}
	switch args[0] {
	case "list":
		if len(pos) != 1 {
			return 2
		}
		values := make([]domain.BuildStatus, len(statuses))
		for i, status := range statuses {
			values[i] = domain.BuildStatus(status)
		}
		data, err := svc.ListBuilds(ctx, pos[0], *org, values, *limit, *cursor)
		var projected any = data
		if err == nil {
			projected, err = report.Project(data, projectionFields(*fields), true)
		}
		return output(stdout, stderr, *jsonOutput, *org, projected, err)
	case "get":
		if len(pos) != 1 {
			return 2
		}
		data, err := svc.GetBuild(ctx, pos[0], *org)
		var projected any = data
		if err == nil {
			projected, err = report.Project(data, projectionFields(*fields), false)
		}
		return output(stdout, stderr, *jsonOutput, *org, projected, err)
	case "log":
		if len(pos) != 1 {
			return 2
		}
		data, err := svc.Log(ctx, pos[0], *org, *offset, *limitBytes)
		return output(stdout, stderr, *jsonOutput, *org, data, err)
	case "artifact":
		return artifactCommand(ctx, svc, pos, *org, *outputPath, *jsonOutput, stdout, stderr)
	case "start":
		if len(pos) != 1 {
			return 2
		}
		definitions, err := svc.JobParameters(ctx, pos[0], *org)
		if err != nil {
			return output(stdout, stderr, *jsonOutput, *org, nil, err)
		}
		values, err := app.ParametersFromPairs(definitions, parameters)
		if err == nil && *defaults {
			values = map[string]any{}
		}
		if err != nil {
			return output(stdout, stderr, *jsonOutput, *org, nil, err)
		}
		data, err := svc.Start(ctx, pos[0], *org, values)
		return output(stdout, stderr, *jsonOutput, *org, data, err)
	case "stop":
		if len(pos) != 1 {
			return 2
		}
		data, err := svc.Stop(ctx, pos[0], *org)
		return output(stdout, stderr, *jsonOutput, *org, data, err)
	default:
		return 2
	}
}
func artifactCommand(ctx context.Context, svc *app.Service, pos []string, org, outputPath string, jsonOutput bool, stdout, stderr io.Writer) int {
	if len(pos) == 0 {
		return 2
	}
	if pos[0] == "list" {
		if len(pos) != 2 {
			return 2
		}
		data, err := svc.Artifacts(ctx, pos[1], org)
		return output(stdout, stderr, jsonOutput, org, data, err)
	}
	if pos[0] != "get" || len(pos) != 3 {
		return 2
	}
	stream, err := svc.Artifact(ctx, pos[1], pos[2], org)
	if err != nil {
		return output(stdout, stderr, jsonOutput, org, nil, err)
	}
	defer stream.Reader.Close()
	if outputPath == "" {
		data, err := io.ReadAll(io.LimitReader(stream.Reader, 65537))
		if err != nil || len(data) > 65536 || !utf8.Valid(data) {
			return output(stdout, stderr, jsonOutput, org, nil, errs.New(errs.Refusal, "ARTIFACT_OUTPUT_REQUIRED", "artifact requires --output"))
		}
		return output(stdout, stderr, jsonOutput, org, domain.ArtifactResult{Artifact: stream.Artifact, Content: string(data)}, nil)
	}
	absolute, err := filepath.Abs(outputPath)
	if err != nil {
		return output(stdout, stderr, jsonOutput, org, nil, err)
	}
	file, err := os.OpenFile(absolute, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return output(stdout, stderr, jsonOutput, org, nil, err)
	}
	_, copyErr := io.Copy(file, stream.Reader)
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(absolute)
		return output(stdout, stderr, jsonOutput, org, nil, errors.Join(copyErr, closeErr))
	}
	return output(stdout, stderr, jsonOutput, org, map[string]any{"artifact": stream.Artifact, "output": absolute}, nil)
}

func installMCP(args []string, stdout, stderr io.Writer) int {
	set, err := parse("mcp install", args, stderr)
	if err != nil {
		return 2
	}
	client := set.String("client", "auto", "")
	if err := set.Parse(reformat(args)); err != nil || len(set.Args()) != 0 {
		return 2
	}
	binary, err := os.Executable()
	if err != nil {
		return report.Error(stderr, false, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "locate jendral binary", err))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return report.Error(stderr, false, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "locate user home", err))
	}
	results, err := mcpconfig.Install(binary, home, *client)
	if err != nil {
		return report.Error(stderr, false, errs.Wrap(errs.Input, "INVALID_ARGUMENT", "install MCP client configuration", err))
	}
	for _, result := range results {
		fmt.Fprintf(stdout, "%s: %s (%s)\n", result.Client, result.Message, result.Path)
	}
	return 0
}

func runMCP(ctx context.Context, args []string, stderr io.Writer) int {
	if len(args) != 0 {
		return 2
	}
	svc, store, err := build()
	if err != nil {
		return report.Error(stderr, false, err)
	}
	done := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(done)
	}()
	go func() {
		if err := ipc.Serve(ipcServerID, store.Reload, done); err != nil {
			fmt.Fprintf(stderr, "warning: config reload listener disabled: %v\n", err)
		}
	}()
	if err := mcpserver.Run(ctx, svc); err != nil {
		return report.Error(stderr, false, errs.Wrap(errs.Runtime, "LOCAL_RUNTIME_ERROR", "run MCP server", err))
	}
	return 0
}

type stringList []string

func (values *stringList) String() string { return strings.Join(*values, ",") }
func (values *stringList) Set(value string) error {
	*values = append(*values, value)
	return nil
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
func mustCwd() string { dir, _ := os.Getwd(); return dir }

func scanCommand(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "organization" && args[0] != "repository") {
		return 2
	}
	target := args[0]
	logAction := len(args) > 1 && args[1] == "log"
	start := 1
	if logAction {
		start++
	}
	set, err := parse("scan "+target, args[start:], stderr)
	if err != nil {
		return 2
	}
	org := set.String("org", "", "")
	jsonOutput := set.Bool("json", false, "")
	var limitBytes *int64
	if logAction {
		limitBytes = set.Int64("limit-bytes", 0, "")
	}
	if err := set.Parse(reformat(args[start:])); err != nil || len(set.Args()) != 1 {
		return 2
	}
	svc, err := service()
	if err != nil {
		return output(stdout, stderr, *jsonOutput, "", nil, err)
	}
	selector := set.Args()[0]
	if logAction {
		var data domain.ScanLog
		if target == "organization" {
			data, err = svc.ScanOrganizationLog(ctx, selector, *org, *limitBytes)
		} else {
			data, err = svc.ScanRepositoryLog(ctx, selector, *org, *limitBytes)
		}
		if err != nil {
			return output(stdout, stderr, *jsonOutput, *org, nil, err)
		}
		if *jsonOutput {
			return output(stdout, stderr, true, *org, data, nil)
		}
		_, _ = fmt.Fprint(stdout, data.Text)
		return 0
	}
	var data domain.ScanResult
	if target == "organization" {
		data, err = svc.ScanOrganization(ctx, selector, *org)
	} else {
		data, err = svc.ScanRepository(ctx, selector, *org)
	}
	if err != nil {
		return output(stdout, stderr, *jsonOutput, *org, nil, err)
	}
	if *jsonOutput {
		return output(stdout, stderr, true, *org, data, nil)
	}
	_, _ = fmt.Fprintf(stdout, "Scan requested: %s\n", data.Ref)
	return 0
}
