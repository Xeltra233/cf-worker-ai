// Package cloudflareai implements the Cloudflare Workers AI REST client used by both runtimes.
package cloudflareai

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/xeltra233/cf-worker-ai/internal/normalize"
)

const (
	DefaultAPIBaseURL       = "https://api.cloudflare.com/client/v4"
	DefaultCatalogTimeout   = 30 * time.Second
	DefaultInferenceTimeout = 10 * time.Minute
	DefaultMaxCatalogPages  = 100
)

type Endpoint string

const (
	EndpointChatCompletions Endpoint = "chat_completions"
	EndpointResponses       Endpoint = "responses"
)

type Options struct {
	APIBaseURL       string
	HTTPClient       *http.Client
	CatalogTimeout   time.Duration
	InferenceTimeout time.Duration
	MaxCatalogPages  int
}

type Client struct {
	accountID        string
	apiToken         string
	apiBase          *url.URL
	httpClient       *http.Client
	catalogTimeout   time.Duration
	inferenceTimeout time.Duration
	maxCatalogPages  int
}

var accountIDPattern = regexp.MustCompile("^[a-fA-F0-9]{32}$")

func NewClient(accountID, apiToken string, options Options) (*Client, error) {
	if !accountIDPattern.MatchString(accountID) || !validToken(apiToken) {
		return nil, errors.New("invalid Cloudflare client configuration")
	}

	baseValue := options.APIBaseURL
	if baseValue == "" {
		baseValue = DefaultAPIBaseURL
	}
	base, err := url.Parse(baseValue)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("invalid Cloudflare client configuration")
	}
	base.Path = strings.TrimRight(base.Path, "/")
	base.RawPath = ""

	httpClient := isolatedHTTPClient(options.HTTPClient)
	catalogTimeout := options.CatalogTimeout
	if catalogTimeout == 0 {
		catalogTimeout = DefaultCatalogTimeout
	}
	inferenceTimeout := options.InferenceTimeout
	if inferenceTimeout == 0 {
		inferenceTimeout = DefaultInferenceTimeout
	}
	maxPages := options.MaxCatalogPages
	if maxPages == 0 {
		maxPages = DefaultMaxCatalogPages
	}
	if catalogTimeout < 0 || inferenceTimeout < 0 || maxPages < 1 {
		return nil, errors.New("invalid Cloudflare client configuration")
	}

	return &Client{
		accountID:        accountID,
		apiToken:         apiToken,
		apiBase:          base,
		httpClient:       httpClient,
		catalogTimeout:   catalogTimeout,
		inferenceTimeout: inferenceTimeout,
		maxCatalogPages:  maxPages,
	}, nil
}

func isolatedHTTPClient(source *http.Client) *http.Client {
	if source == nil {
		source = http.DefaultClient
	}
	return &http.Client{
		Transport: source.Transport,
		Timeout:   source.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (client *Client) DoOpenAI(ctx context.Context, endpoint Endpoint, body []byte, stream bool) (*http.Response, error) {
	path, ok := client.endpointPath(endpoint)
	if client == nil || !ok || ctx == nil {
		return nil, normalize.InvalidUpstreamResponse()
	}

	operationContext, cancel := context.WithTimeout(ctx, client.inferenceTimeout)
	request, err := http.NewRequestWithContext(operationContext, http.MethodPost, client.absoluteURL(path), bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, normalize.InvalidUpstreamResponse()
	}
	client.applyHeaders(request, stream)

	response, err := client.httpClient.Do(request)
	if err != nil {
		cancel()
		return nil, normalize.FromTransportError(ctx, operationContext, err)
	}
	if response.Body == nil {
		response.Body = http.NoBody
	}
	response.Body = &cancelReadCloser{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

func (client *Client) endpointPath(endpoint Endpoint) (string, bool) {
	if client == nil {
		return "", false
	}
	prefix := "/accounts/" + client.accountID + "/ai/v1/"
	switch endpoint {
	case EndpointChatCompletions:
		return prefix + "chat/completions", true
	case EndpointResponses:
		return prefix + "responses", true
	default:
		return "", false
	}
}

func (client *Client) absoluteURL(path string) string {
	target := *client.apiBase
	target.Path = client.apiBase.Path + path
	target.RawPath = ""
	return target.String()
}

func (client *Client) applyHeaders(request *http.Request, stream bool) {
	request.Header.Set("Authorization", "Bearer "+client.apiToken)
	request.Header.Set("Content-Type", "application/json")
	if stream {
		request.Header.Set("Accept", "text/event-stream")
	} else {
		request.Header.Set("Accept", "application/json")
	}
}

func validToken(value string) bool {
	if value == "" || strings.TrimSpace(value) != value {
		return false
	}
	return !strings.ContainsFunc(value, func(character rune) bool {
		return unicode.IsSpace(character) || unicode.IsControl(character)
	})
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

func (body *cancelReadCloser) Read(destination []byte) (int, error) {
	count, err := body.ReadCloser.Read(destination)
	if err != nil {
		body.once.Do(body.cancel)
	}
	return count, err
}

func (body *cancelReadCloser) Close() error {
	err := body.ReadCloser.Close()
	body.once.Do(body.cancel)
	return err
}
