package credentials

import (
	"fmt"
	"os"
	"strings"

	"github.com/ygrip/jendral/internal/errs"
	"github.com/ygrip/jendral/internal/orgconfig"
	"github.com/zalando/go-keyring"
)

type Store interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
}
type Keyring struct{}

func (Keyring) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (Keyring) Set(service, user, password string) error { return keyring.Set(service, user, password) }

func Resolve(orgName string, token orgconfig.Token, store Store) (string, error) {
	var value string
	var err error
	switch token.Type {
	case "env":
		value = os.Getenv(token.Value)
		if value == "" {
			return "", errs.New(errs.Input, "TOKEN_NOT_AVAILABLE", "token environment variable is not set")
		}
	case "keychain":
		value, err = store.Get("jendral/"+orgName, token.Value)
		if err != nil || value == "" {
			return "", errs.New(errs.Input, "TOKEN_NOT_AVAILABLE", "token keychain entry is not available")
		}
	case "plain":
		value = token.Value
	default:
		return "", errs.New(errs.Input, "TOKEN_NOT_AVAILABLE", "unsupported token reference")
	}
	if strings.TrimSpace(value) == "" {
		return "", errs.New(errs.Input, "TOKEN_NOT_AVAILABLE", "token is empty")
	}
	return value, nil
}
func Availability(orgName string, token orgconfig.Token, store Store) string {
	_, err := Resolve(orgName, token, store)
	if err != nil {
		return "token_missing"
	}
	return "ready"
}
func SetKeychain(orgName, account, value string, store Store) error {
	if strings.TrimSpace(account) == "" || strings.TrimSpace(value) == "" {
		return fmt.Errorf("keychain account and token are required")
	}
	return store.Set("jendral/"+orgName, account, value)
}
