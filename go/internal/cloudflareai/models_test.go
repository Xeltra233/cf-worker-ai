package cloudflareai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xeltra233/cf-worker-ai/internal/normalize"
)

func TestFetchCatalogPaginatesAndBuildsShortNames(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.URL.Path != "/client/v4/accounts/"+testAccountID+"/ai/models/search" {
			t.Errorf("path = %q", request.URL.Path)
		}
		query := request.URL.Query()
		if query.Get("task") != "Text Generation" || query.Get("include_deprecated") != "false" || query.Get("per_page") != "100" {
			t.Errorf("query = %v", query)
		}
		if request.Header.Get("Authorization") != "Bearer "+testAPIToken || request.Header.Get("Accept") != "application/json" {
			t.Errorf("headers = %#v", request.Header)
		}
		page, _ := strconv.Atoi(query.Get("page"))
		result := []map[string]any{
			{"id": "internal-uuid-that-must-not-be-used", "name": "@cf/vendor/zeta"},
			{"name": "@cf/first/shared"},
			{"name": "@cf/vendor/zeta"},
		}
		if page == 2 {
			result = []map[string]any{
				{"name": "@cf/vendor/alpha"},
				{"name": "@cf/second/shared"},
				{"name": ""},
				{"name": 42},
				{"name": "@cf/vendor/invalid:name"},
			}
		}
		_ = json.NewEncoder(response).Encode(map[string]any{
			"success": true,
			"result":  result,
			"result_info": map[string]any{
				"page":        page,
				"per_page":    100,
				"total_pages": 2,
			},
		})
	}))
	defer server.Close()

	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL + "/client/v4"})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	catalog, err := client.FetchCatalog(context.Background())
	if err != nil {
		t.Fatalf("FetchCatalog() error = %v", err)
	}
	if got, want := catalog.Names(), []string{"alpha", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Names() = %#v, want %#v", got, want)
	}
	if full, err := catalog.Resolve("zeta"); err != nil || full != "@cf/vendor/zeta" {
		t.Fatalf("Resolve(zeta) = %q, %v", full, err)
	}
	if _, err := catalog.Resolve("shared"); !errors.Is(err, ErrModelConflict) {
		t.Fatalf("Resolve(shared) error = %v", err)
	}
	if _, err := catalog.Resolve("missing"); !errors.Is(err, ErrModelNotFound) {
		t.Fatalf("Resolve(missing) error = %v", err)
	}
	names := catalog.Names()
	names[0] = "mutated"
	if catalog.Names()[0] != "alpha" {
		t.Fatal("Names() exposed mutable catalog storage")
	}
	if requests.Load() != 2 {
		t.Fatalf("requests = %d, want 2", requests.Load())
	}
}

func TestResolveModelRefreshesCatalogEveryTime(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		call := requests.Add(1)
		_ = json.NewEncoder(response).Encode(map[string]any{
			"success": true,
			"result": []map[string]string{
				{"name": fmt.Sprintf("@cf/vendor-%d/live-model", call)},
			},
			"result_info": map[string]int{"page": 1, "per_page": 100, "total_pages": 1},
		})
	}))
	defer server.Close()
	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	first, err := client.ResolveModel(context.Background(), "live-model")
	if err != nil {
		t.Fatalf("first ResolveModel() error = %v", err)
	}
	second, err := client.ResolveModel(context.Background(), "live-model")
	if err != nil {
		t.Fatalf("second ResolveModel() error = %v", err)
	}
	if first == second || requests.Load() != 2 {
		t.Fatalf("ResolveModel() values = %q, %q; requests = %d", first, second, requests.Load())
	}
}

func TestFetchCatalogRejectsUnsafeUpstreamResponses(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		response func(page int) string
		maxPages int
		wantKind normalize.ErrorKind
	}{
		{
			name:     "upstream authentication",
			status:   http.StatusForbidden,
			response: func(int) string { return "secret body @cf/vendor/full-model" },
			wantKind: normalize.ErrorUpstreamAccess,
		},
		{
			name:     "malformed json",
			status:   http.StatusOK,
			response: func(int) string { return "{" },
			wantKind: normalize.ErrorUpstream,
		},
		{
			name:     "success false",
			status:   http.StatusOK,
			response: func(int) string { return `{"success":false,"errors":[{"message":"secret"}]}` },
			wantKind: normalize.ErrorUpstream,
		},
		{
			name:   "repeated page",
			status: http.StatusOK,
			response: func(page int) string {
				return fmt.Sprintf(`{"success":true,"result":[{"name":"@cf/vendor/repeated"}],"result_info":{"page":%d,"per_page":100,"total_pages":2}}`, page)
			},
			wantKind: normalize.ErrorUpstream,
		},
		{
			name:   "exceeds page guard",
			status: http.StatusOK,
			response: func(page int) string {
				return fmt.Sprintf(`{"success":true,"result":[{"name":"@cf/vendor/model-%d"}],"result_info":{"page":%d,"per_page":100,"total_pages":2}}`, page, page)
			},
			maxPages: 1,
			wantKind: normalize.ErrorUpstream,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				response.WriteHeader(test.status)
				page, _ := strconv.Atoi(request.URL.Query().Get("page"))
				_, _ = response.Write([]byte(test.response(page)))
			}))
			defer server.Close()
			client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL, MaxCatalogPages: test.maxPages})
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			_, err = client.FetchCatalog(context.Background())
			var problem *normalize.Problem
			if !errors.As(err, &problem) || problem.Kind != test.wantKind {
				t.Fatalf("FetchCatalog() error = %#v", err)
			}
			for _, forbidden := range []string{testAccountID, testAPIToken, "@cf/", "secret body"} {
				if strings.Contains(err.Error(), forbidden) {
					t.Fatalf("error leaked %q: %v", forbidden, err)
				}
			}
		})
	}
}

func TestFetchCatalogAllowsEmptyDirectory(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write([]byte(`{"success":true,"result":[],"result_info":{"page":1,"per_page":100,"total_pages":1}}`))
	}))
	defer server.Close()
	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	catalog, err := client.FetchCatalog(context.Background())
	if err != nil || len(catalog.Names()) != 0 {
		t.Fatalf("FetchCatalog() = %#v, %v", catalog.Names(), err)
	}
}

func TestFetchCatalogTimeoutAndConcurrentRefresh(t *testing.T) {
	timeoutServer := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		<-request.Context().Done()
	}))
	timeoutClient, err := NewClient(testAccountID, testAPIToken, Options{
		APIBaseURL:     timeoutServer.URL,
		CatalogTimeout: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	_, err = timeoutClient.FetchCatalog(context.Background())
	timeoutServer.Close()
	var problem *normalize.Problem
	if !errors.As(err, &problem) || problem.Kind != normalize.ErrorTimeout {
		t.Fatalf("FetchCatalog() timeout error = %#v", err)
	}

	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		_, _ = response.Write([]byte(`{"success":true,"result":[{"name":"@cf/vendor/concurrent"}],"result_info":{"page":1,"per_page":100,"total_pages":1}}`))
	}))
	defer server.Close()
	client, err := NewClient(testAccountID, testAPIToken, Options{APIBaseURL: server.URL})
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	const callCount = 48
	var wait sync.WaitGroup
	failures := make(chan error, callCount)
	for index := 0; index < callCount; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			catalog, err := client.FetchCatalog(context.Background())
			if err != nil {
				failures <- err
				return
			}
			if names := catalog.Names(); len(names) != 1 || names[0] != "concurrent" {
				failures <- fmt.Errorf("unexpected names: %#v", names)
			}
		}()
	}
	wait.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	if requests.Load() != callCount {
		t.Fatalf("requests = %d, want %d", requests.Load(), callCount)
	}
}
