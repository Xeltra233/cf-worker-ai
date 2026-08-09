package cloudflareai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xeltra233/cf-worker-ai/internal/normalize"
)

const (
	testAccountID = "0123456789abcdef0123456789abcdef"
	testAPIToken  = "fake-cloudflare-token-for-tests"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (function roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return function(request)
}

func TestDoOpenAIConstructsAllowlistedRequest(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.Method != http.MethodPost || request.URL.Path != "/client/v4/accounts/"+testAccountID+"/ai/v1/chat/completions" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer "+testAPIToken {
			t.Errorf("Authorization = %q", request.Header.Get("Authorization"))
		}
		if request.Header.Get("Content-Type") != "application/json" || request.Header.Get("Accept") != "text/event-stream" {
			t.Errorf("headers = %#v", request.Header)
		}
		if request.Header.Get("X-Api-Key") != "" || request.Header.Get("X-Goog-Api-Key") != "" {
			t.Errorf("downstream credential was forwarded: %#v", request.Header)
		}
		body, _ := io.ReadAll(request.Body)
		if string(body) != `{"model":"short-name"}` {
			t.Errorf("body = %q", body)
		}
		_, _ = io.WriteString(response, "chunk")
	}))
	defer server.Close()

	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL + "/client/v4"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	upstream, err := client.DoOpenAI(context.Background(), EndpointChatCompletions, []byte(`{"model":"short-name"}`), true)
	if err != nil {
		t.Fatalf("DoOpenAI() error = %v", err)
	}
	body, err := io.ReadAll(upstream.Body)
	if err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	_ = upstream.Body.Close()
	if string(body) != "chunk" || requests.Load() != 1 {
		t.Fatalf("body = %q, requests = %d", body, requests.Load())
	}

	if _, err := client.DoOpenAI(context.Background(), Endpoint("../../../unsafe"), nil, false); err == nil || requests.Load() != 1 {
		t.Fatalf("invalid endpoint error = %v, requests = %d", err, requests.Load())
	}
}

func TestDoOpenAIContextLivesUntilBodyClose(t *testing.T) {
	var requestContext context.Context
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		requestContext = request.Context()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    request,
		}, nil
	})}
	client, err := NewClient(testAccountID, testAPIToken, Options{HTTPClient: httpClient})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	response, err := client.DoOpenAI(context.Background(), EndpointResponses, nil, false)
	if err != nil {
		t.Fatalf("DoOpenAI() error = %v", err)
	}
	select {
	case <-requestContext.Done():
		t.Fatal("request context was cancelled before body close")
	default:
	}
	if err := response.Body.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	select {
	case <-requestContext.Done():
	case <-time.After(time.Second):
		t.Fatal("request context was not cancelled after body close")
	}
}

func TestDoOpenAIDoesNotForwardTokenAcrossRedirects(t *testing.T) {
	var redirectedRequests atomic.Int64
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		redirectedRequests.Add(1)
		if request.Header.Get("Authorization") != "" {
			t.Errorf("redirect target received Authorization = %q", request.Header.Get("Authorization"))
		}
		response.WriteHeader(http.StatusOK)
	}))
	defer redirectTarget.Close()
	redirectSource := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		http.Redirect(response, request, redirectTarget.URL, http.StatusTemporaryRedirect)
	}))
	defer redirectSource.Close()

	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: redirectSource.URL})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	response, err := client.DoOpenAI(context.Background(), EndpointResponses, []byte("{}"), false)
	if err != nil {
		t.Fatalf("DoOpenAI() error = %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusTemporaryRedirect || redirectedRequests.Load() != 0 {
		t.Fatalf("status = %d, redirected requests = %d", response.StatusCode, redirectedRequests.Load())
	}
}

func TestDoOpenAITimeoutAndCancellationAreSafe(t *testing.T) {
	httpClient := &http.Client{Transport: roundTripFunc(func(request *http.Request) (*http.Response, error) {
		<-request.Context().Done()
		return nil, request.Context().Err()
	})}
	client, err := NewClient(testAccountID, testAPIToken, Options{
		HTTPClient:       httpClient,
		InferenceTimeout: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	_, err = client.DoOpenAI(context.Background(), EndpointResponses, nil, false)
	var problem *normalize.Problem
	if !errors.As(err, &problem) || problem.Kind != normalize.ErrorTimeout || problem.HTTPStatus != http.StatusGatewayTimeout {
		t.Fatalf("timeout error = %#v", err)
	}
	for _, forbidden := range []string{testAccountID, testAPIToken, "@cf/"} {
		if strings.Contains(err.Error(), forbidden) {
			t.Fatalf("timeout error leaked %q: %v", forbidden, err)
		}
	}

	cancelledContext, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = client.DoOpenAI(cancelledContext, EndpointResponses, nil, false)
	if !errors.As(err, &problem) || problem.Kind != normalize.ErrorCancelled {
		t.Fatalf("cancellation error = %#v", err)
	}
}

func TestClientSupportsIndependentConcurrentRequests(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		_, _ = io.WriteString(response, "ok")
	}))
	defer server.Close()
	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	const requestCount = 96
	var wait sync.WaitGroup
	failures := make(chan error, requestCount)
	for index := 0; index < requestCount; index++ {
		wait.Add(1)
		go func(index int) {
			defer wait.Done()
			endpoint := EndpointChatCompletions
			if index%2 == 0 {
				endpoint = EndpointResponses
			}
			response, err := client.DoOpenAI(context.Background(), endpoint, []byte("{}"), false)
			if err != nil {
				failures <- err
				return
			}
			_, readErr := io.Copy(io.Discard, response.Body)
			closeErr := response.Body.Close()
			if readErr != nil {
				failures <- readErr
			} else if closeErr != nil {
				failures <- closeErr
			}
		}(index)
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if requests.Load() != requestCount {
		t.Fatalf("requests = %d, want %d", requests.Load(), requestCount)
	}
}

func TestNewClientRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		account string
		token   string
		options Options
	}{
		{account: "bad", token: testAPIToken},
		{account: testAccountID, token: "bad token"},
		{account: testAccountID, token: testAPIToken, options: Options{APIBaseURL: "file:///tmp/api"}},
		{account: testAccountID, token: testAPIToken, options: Options{MaxCatalogPages: -1}},
	}
	for _, test := range tests {
		if _, err := NewClient(test.account, test.token, test.options); err == nil {
			t.Errorf("NewClient(%q, ...) unexpectedly succeeded", test.account)
		}
	}
}
