package gateway

import (
	"net/http"
)

func handleOpenAIModels(response http.ResponseWriter, request *http.Request, requestID string, client cloudflareAIClient) {
	catalog, err := client.FetchCatalog(request.Context())
	if err != nil {
		writeOpenAIError(response, requestID, err)
		return
	}
	names := catalog.Names()
	models := make([]map[string]any, 0, len(names))
	for _, name := range names {
		models = append(models, map[string]any{
			"id":       name,
			"object":   "model",
			"created":  0,
			"owned_by": "cf-worker-ai",
		})
	}
	writeJSON(response, requestID, http.StatusOK, map[string]any{
		"object": "list",
		"data":   models,
	})
}
