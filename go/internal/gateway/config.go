// Package gateway implements the protocol-neutral HTTP gateway boundary.
package gateway

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
)

type EnvGetter func(string) string

type Config struct {
	AccountID     string
	APIToken      string
	GatewayAPIKey string
}

var (
	accountIDPattern        = regexp.MustCompile(`^[a-fA-F0-9]{32}$`)
	ErrInvalidConfiguration = errors.New("gateway configuration is invalid")
)

func LoadConfig(getenv EnvGetter) (Config, error) {
	if getenv == nil {
		return Config{}, ErrInvalidConfiguration
	}

	accountID := getenv("CF_ACCOUNT_ID")
	apiToken := getenv("CF_API_TOKEN")
	gatewayAPIKey := getenv("GATEWAY_API_KEY")
	if !accountIDPattern.MatchString(accountID) || !validSecret(apiToken) || !validSecret(gatewayAPIKey) {
		return Config{}, ErrInvalidConfiguration
	}

	return Config{
		AccountID:     accountID,
		APIToken:      apiToken,
		GatewayAPIKey: gatewayAPIKey,
	}, nil
}

func validSecret(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	return !strings.ContainsFunc(value, func(character rune) bool {
		return unicode.IsSpace(character) || unicode.IsControl(character)
	})
}
