package orgconfig

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/pelletier/go-toml/v2"
)

const Version = 1

type Token struct {
	Type  string `toml:"type" json:"type"`
	Value string `toml:"value" json:"value"`
}
type Org struct {
	URL      string `toml:"url" json:"url"`
	Username string `toml:"username" json:"username"`
	Token    Token  `toml:"token" json:"token"`
}
type File struct {
	Version    int            `toml:"version"`
	DefaultOrg string         `toml:"default_org,omitempty"`
	Orgs       map[string]Org `toml:"orgs"`
}

func Path() (string, error) {
	if configured := os.Getenv("JENDRAL_CONFIG"); configured != "" {
		return configured, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "jendral", "config.toml"), nil
}
func Load() (File, string, error) {
	path, err := Path()
	if err != nil {
		return File{}, "", err
	}
	return LoadFrom(path)
}
func LoadFrom(path string) (File, string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return File{Version: Version, Orgs: map[string]Org{}}, path, nil
	}
	if err != nil {
		return File{}, path, err
	}
	var file File
	if err := toml.Unmarshal(data, &file); err != nil {
		return File{}, path, fmt.Errorf("parse config: %w", err)
	}
	if file.Orgs == nil {
		file.Orgs = map[string]Org{}
	}
	if err := file.Validate(); err != nil {
		return File{}, path, err
	}
	return file, path, nil
}
func (f File) Validate() error {
	if f.Version != Version {
		return fmt.Errorf("unsupported config version %d", f.Version)
	}
	for name, org := range f.Orgs {
		if !validName(name) {
			return fmt.Errorf("invalid organization name %q", name)
		}
		if err := org.Validate(); err != nil {
			return fmt.Errorf("organization %q: %w", name, err)
		}
	}
	if f.DefaultOrg != "" {
		if _, ok := f.Orgs[f.DefaultOrg]; !ok {
			return fmt.Errorf("default_org does not exist")
		}
	}
	return nil
}
func (o Org) Validate() error {
	if strings.TrimSpace(o.Username) == "" {
		return fmt.Errorf("username is required")
	}
	if strings.TrimSpace(o.Token.Value) == "" {
		return fmt.Errorf("token reference is required")
	}
	switch o.Token.Type {
	case "env", "keychain", "plain":
	default:
		return fmt.Errorf("unsupported token type %q", o.Token.Type)
	}
	parsed, err := url.Parse(o.URL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return fmt.Errorf("url must be HTTP(S) without userinfo, query, or fragment")
	}
	return nil
}
func (o Org) Normalized() Org {
	parsed, _ := url.Parse(o.URL)
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	o.URL = parsed.String()
	return o
}
func validName(value string) bool {
	return strings.TrimSpace(value) != "" && !strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) })
}
func (f File) SaveTo(path string) error {
	if f.Version == 0 {
		f.Version = Version
	}
	if f.Orgs == nil {
		f.Orgs = map[string]Org{}
	}
	if err := f.Validate(); err != nil {
		return err
	}
	data, err := toml.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".config-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if err := temp.Chmod(0600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}
