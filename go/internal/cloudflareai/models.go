package cloudflareai

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/xeltra233/cf-worker-ai/internal/jsonx"
	"github.com/xeltra233/cf-worker-ai/internal/normalize"
)

const (
	catalogPageSize         = 100
	maximumCatalogPageBytes = 4 * 1024 * 1024
)

var (
	ErrModelNotFound = errors.New("model was not found")
	ErrModelConflict = errors.New("model short name is ambiguous")
)

type Catalog struct {
	models    map[string]string
	conflicts map[string]struct{}
	names     []string
}

func (catalog Catalog) Names() []string {
	return append([]string(nil), catalog.names...)
}

func (catalog Catalog) Resolve(shortName string) (string, error) {
	if _, conflict := catalog.conflicts[shortName]; conflict {
		return "", ErrModelConflict
	}
	fullName, found := catalog.models[shortName]
	if !found {
		return "", ErrModelNotFound
	}
	return fullName, nil
}

func (client *Client) FetchCatalog(ctx context.Context) (Catalog, error) {
	if client == nil || ctx == nil {
		return Catalog{}, normalize.InvalidUpstreamResponse()
	}
	operationContext, cancel := context.WithTimeout(ctx, client.catalogTimeout)
	defer cancel()

	fullNames := make([]string, 0, catalogPageSize)
	pageFingerprints := make(map[[32]byte]struct{})
	for page := 1; page <= client.maxCatalogPages; page++ {
		envelope, err := client.fetchCatalogPage(ctx, operationContext, page)
		if err != nil {
			return Catalog{}, err
		}
		if len(envelope.Result) > catalogPageSize {
			return Catalog{}, normalize.InvalidUpstreamResponse()
		}

		fingerprint := fingerprintPage(envelope.Result)
		if len(envelope.Result) > 0 {
			if _, duplicate := pageFingerprints[fingerprint]; duplicate {
				return Catalog{}, normalize.InvalidUpstreamResponse()
			}
			pageFingerprints[fingerprint] = struct{}{}
		}
		for _, model := range envelope.Result {
			if fullName, ok := model.fullName(); ok && validFullModelName(fullName) {
				fullNames = append(fullNames, fullName)
			}
		}

		hasMore, valid := pageHasMore(page, len(envelope.Result), envelope.ResultInfo, client.maxCatalogPages)
		if !valid {
			return Catalog{}, normalize.InvalidUpstreamResponse()
		}
		if !hasMore {
			return buildCatalog(fullNames), nil
		}
	}
	return Catalog{}, normalize.InvalidUpstreamResponse()
}

func (client *Client) ResolveModel(ctx context.Context, shortName string) (string, error) {
	catalog, err := client.FetchCatalog(ctx)
	if err != nil {
		return "", err
	}
	return catalog.Resolve(shortName)
}

type modelSearchEnvelope struct {
	Success    bool              `json:"success"`
	Result     []modelSearchItem `json:"result"`
	ResultInfo *resultInfo       `json:"result_info"`
}

type modelSearchItem struct {
	Name json.RawMessage `json:"name"`
}

type resultInfo struct {
	Page       int `json:"page"`
	PerPage    int `json:"per_page"`
	TotalPages int `json:"total_pages"`
}

func (client *Client) fetchCatalogPage(callerContext, operationContext context.Context, page int) (modelSearchEnvelope, error) {
	target, err := url.Parse(client.absoluteURL("/accounts/" + client.accountID + "/ai/models/search"))
	if err != nil {
		return modelSearchEnvelope{}, normalize.InvalidUpstreamResponse()
	}
	query := target.Query()
	query.Set("task", "Text Generation")
	query.Set("include_deprecated", "false")
	query.Set("page", strconv.Itoa(page))
	query.Set("per_page", strconv.Itoa(catalogPageSize))
	target.RawQuery = query.Encode()

	request, err := http.NewRequestWithContext(operationContext, http.MethodGet, target.String(), nil)
	if err != nil {
		return modelSearchEnvelope{}, normalize.InvalidUpstreamResponse()
	}
	request.Header.Set("Authorization", "Bearer "+client.apiToken)
	request.Header.Set("Accept", "application/json")

	response, err := client.httpClient.Do(request)
	if err != nil {
		return modelSearchEnvelope{}, normalize.FromTransportError(callerContext, operationContext, err)
	}
	if response.Body == nil {
		response.Body = http.NoBody
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
		_ = response.Body.Close()
		return modelSearchEnvelope{}, normalize.FromUpstreamStatus(response.StatusCode)
	}

	var envelope modelSearchEnvelope
	decodeErr := jsonx.Decode(response.Body, maximumCatalogPageBytes, &envelope)
	closeErr := response.Body.Close()
	if decodeErr != nil || closeErr != nil || !envelope.Success {
		return modelSearchEnvelope{}, normalize.InvalidUpstreamResponse()
	}
	return envelope, nil
}

func pageHasMore(page, resultCount int, info *resultInfo, maximumPages int) (bool, bool) {
	if info == nil || info.TotalPages == 0 {
		return resultCount == catalogPageSize, true
	}
	if info.TotalPages < 1 || info.TotalPages > maximumPages || page > info.TotalPages {
		return false, false
	}
	if info.Page != 0 && info.Page != page {
		return false, false
	}
	if info.PerPage != 0 && info.PerPage != catalogPageSize {
		return false, false
	}
	if page < info.TotalPages && resultCount == 0 {
		return false, false
	}
	return page < info.TotalPages, true
}

func fingerprintPage(models []modelSearchItem) [32]byte {
	var builder strings.Builder
	for _, model := range models {
		builder.WriteString(strconv.Itoa(len(model.Name)))
		builder.WriteByte(':')
		builder.Write(model.Name)
		builder.WriteByte(';')
	}
	return sha256.Sum256([]byte(builder.String()))
}

func (model modelSearchItem) fullName() (string, bool) {
	var value string
	if len(model.Name) == 0 || json.Unmarshal(model.Name, &value) != nil {
		return "", false
	}
	return value, true
}

func buildCatalog(fullNames []string) Catalog {
	models := make(map[string]string)
	conflicts := make(map[string]struct{})
	seenFullNames := make(map[string]struct{})
	for _, fullName := range fullNames {
		if _, duplicate := seenFullNames[fullName]; duplicate {
			continue
		}
		seenFullNames[fullName] = struct{}{}
		shortName := shortModelName(fullName)
		if shortName == "" {
			continue
		}
		if _, conflict := conflicts[shortName]; conflict {
			continue
		}
		if existing, found := models[shortName]; found && existing != fullName {
			delete(models, shortName)
			conflicts[shortName] = struct{}{}
			continue
		}
		models[shortName] = fullName
	}

	names := make([]string, 0, len(models))
	for shortName := range models {
		names = append(names, shortName)
	}
	sort.Strings(names)
	return Catalog{models: models, conflicts: conflicts, names: names}
}

func shortModelName(fullName string) string {
	index := strings.LastIndexByte(fullName, '/')
	shortName := fullName[index+1:]
	if shortName == "" || strings.TrimSpace(shortName) != shortName || strings.ContainsAny(shortName, "/:\\") || strings.ContainsFunc(shortName, unicode.IsControl) {
		return ""
	}
	return shortName
}

func validFullModelName(fullName string) bool {
	return fullName != "" && strings.TrimSpace(fullName) == fullName && !strings.ContainsFunc(fullName, unicode.IsControl) && shortModelName(fullName) != ""
}
