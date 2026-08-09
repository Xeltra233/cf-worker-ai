// Configuration contract tests.
package gateway

import (
	"errors"
	"testing"
)

const (
	testAccountID  = "0123456789abcdef0123456789abcdef"
	testAPIToken   = "fake-upstream-token-for-tests"
	testGatewayKey = "fake-gateway-key-for-tests"
)

func TestLoadConfig(t *testing.T) {
	config, err := LoadConfig(envGetter(map[string]string{
		"CF_ACCOUNT_ID":   testAccountID,
		"CF_API_TOKEN":    testAPIToken,
		"GATEWAY_API_KEY": testGatewayKey,
	}))
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if config.AccountID != testAccountID || config.APIToken != testAPIToken || config.GatewayAPIKey != testGatewayKey {
		t.Fatalf("LoadConfig() = %#v", config)
	}
}

func TestLoadConfigRejectsInvalidBindings(t *testing.T) {
	tests := []map[string]string{
		{},
		{"CF_ACCOUNT_ID": "bad", "CF_API_TOKEN": testAPIToken, "GATEWAY_API_KEY": testGatewayKey},
		{"CF_ACCOUNT_ID": testAccountID, "CF_API_TOKEN": " ", "GATEWAY_API_KEY": testGatewayKey},
		{"CF_ACCOUNT_ID": testAccountID, "CF_API_TOKEN": testAPIToken, "GATEWAY_API_KEY": ""},
		{"CF_ACCOUNT_ID": testAccountID, "CF_API_TOKEN": testAPIToken + "\n", "GATEWAY_API_KEY": testGatewayKey},
	}
	for _, values := range tests {
		if _, err := LoadConfig(envGetter(values)); !errors.Is(err, ErrInvalidConfiguration) {
			t.Errorf("LoadConfig(%v) error = %v", values, err)
		}
	}
}

func envGetter(values map[string]string) EnvGetter {
	return func(name string) string { return values[name] }
}
