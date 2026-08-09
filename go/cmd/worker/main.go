//go:build js && wasm

// Cloudflare Worker entrypoint for the standard Go js/wasm target.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"syscall/js"

	"github.com/xeltra233/cf-worker-ai/internal/gateway"
)

const bridgeHandlerName = "__cfWorkerAIHandle"

var bridgeHandler js.Func

type workerBindings struct {
	accountID     string
	apiToken      string
	gatewayAPIKey string
}

func (bindings workerBindings) getenv(name string) string {
	switch name {
	case "CF_ACCOUNT_ID":
		return bindings.accountID
	case "CF_API_TOKEN":
		return bindings.apiToken
	case "GATEWAY_API_KEY":
		return bindings.gatewayAPIKey
	default:
		return ""
	}
}

type bufferedResponseWriter struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{header: make(http.Header)}
}

func (writer *bufferedResponseWriter) Header() http.Header {
	return writer.header
}

func (writer *bufferedResponseWriter) WriteHeader(status int) {
	if writer.status != 0 {
		return
	}
	writer.status = status
}

func (writer *bufferedResponseWriter) Write(value []byte) (int, error) {
	if writer.status == 0 {
		writer.status = http.StatusOK
	}
	return writer.body.Write(value)
}

func (writer *bufferedResponseWriter) statusCode() int {
	if writer.status == 0 {
		return http.StatusOK
	}
	return writer.status
}

func main() {
	bridgeHandler = js.FuncOf(dispatchRequest)
	js.Global().Set(bridgeHandlerName, bridgeHandler)
	select {}
}

func dispatchRequest(_ js.Value, arguments []js.Value) any {
	if len(arguments) != 3 || arguments[2].Type() != js.TypeFunction {
		return nil
	}

	resolve := arguments[2]
	request, bindings, err := safelyDecodeRequest(arguments[0], arguments[1])
	if err != nil {
		resolve.Invoke(encodeBridgeError())
		return nil
	}

	go func() {
		deferredResolve := true
		defer func() {
			if recover() != nil && deferredResolve {
				resolve.Invoke(encodeBridgeError())
			}
		}()

		response := newBufferedResponseWriter()
		gateway.NewHandler(bindings.getenv).ServeHTTP(response, request)
		deferredResolve = false
		resolve.Invoke(encodeResponse(response))
	}()

	return nil
}

func safelyDecodeRequest(input, environment js.Value) (request *http.Request, bindings workerBindings, err error) {
	defer func() {
		if recover() != nil {
			request = nil
			bindings = workerBindings{}
			err = errors.New("invalid bridge input")
		}
	}()
	return decodeRequest(input, environment)
}

func decodeRequest(input, environment js.Value) (*http.Request, workerBindings, error) {
	if input.Type() != js.TypeObject || environment.Type() != js.TypeObject {
		return nil, workerBindings{}, errors.New("invalid bridge input")
	}

	method, ok := stringProperty(input, "method")
	if !ok || method == "" {
		return nil, workerBindings{}, errors.New("invalid request method")
	}
	rawURL, ok := stringProperty(input, "url")
	if !ok || rawURL == "" {
		return nil, workerBindings{}, errors.New("invalid request URL")
	}

	body, err := copyRequestBody(input.Get("body"))
	if err != nil {
		return nil, workerBindings{}, err
	}
	request, err := http.NewRequest(method, rawURL, bytes.NewReader(body))
	if err != nil {
		return nil, workerBindings{}, errors.New("invalid request")
	}
	if err := copyRequestHeaders(request.Header, input.Get("headers")); err != nil {
		return nil, workerBindings{}, err
	}

	bindings := workerBindings{
		accountID:     optionalStringProperty(environment, "CF_ACCOUNT_ID"),
		apiToken:      optionalStringProperty(environment, "CF_API_TOKEN"),
		gatewayAPIKey: optionalStringProperty(environment, "GATEWAY_API_KEY"),
	}
	return request, bindings, nil
}

func copyRequestBody(value js.Value) ([]byte, error) {
	if value.Type() != js.TypeObject {
		return nil, errors.New("invalid request body")
	}
	lengthValue := value.Get("byteLength")
	if lengthValue.Type() != js.TypeNumber {
		return nil, errors.New("invalid request body")
	}

	length := lengthValue.Int()
	if length < 0 {
		return nil, errors.New("invalid request body")
	}
	maximumCopy := int(gateway.MaxRequestBodyBytes) + 1
	if length > maximumCopy {
		length = maximumCopy
		value = value.Call("subarray", 0, length)
	}

	body := make([]byte, length)
	if copied := js.CopyBytesToGo(body, value); copied != length {
		return nil, errors.New("incomplete request body")
	}
	return body, nil
}

func copyRequestHeaders(destination http.Header, entries js.Value) error {
	if entries.Type() != js.TypeObject {
		return errors.New("invalid request headers")
	}
	lengthValue := entries.Get("length")
	if lengthValue.Type() != js.TypeNumber {
		return errors.New("invalid request headers")
	}

	for index := 0; index < lengthValue.Int(); index++ {
		entry := entries.Index(index)
		if entry.Type() != js.TypeObject || entry.Get("length").Int() != 2 {
			return errors.New("invalid request header")
		}
		name := entry.Index(0)
		value := entry.Index(1)
		if name.Type() != js.TypeString || value.Type() != js.TypeString {
			return errors.New("invalid request header")
		}
		destination.Add(name.String(), value.String())
	}
	return nil
}

func stringProperty(value js.Value, name string) (string, bool) {
	property := value.Get(name)
	if property.Type() != js.TypeString {
		return "", false
	}
	return property.String(), true
}

func optionalStringProperty(value js.Value, name string) string {
	property := value.Get(name)
	if property.Type() != js.TypeString {
		return ""
	}
	return property.String()
}

func encodeResponse(response *bufferedResponseWriter) js.Value {
	object := js.Global().Get("Object").New()
	object.Set("status", response.statusCode())
	object.Set("headers", encodeHeaders(response.header))
	object.Set("body", encodeBytes(response.body.Bytes()))
	return object
}

func encodeHeaders(header http.Header) js.Value {
	entries := js.Global().Get("Array").New()
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		for _, value := range header.Values(name) {
			entry := js.Global().Get("Array").New()
			entry.Call("push", name)
			entry.Call("push", value)
			entries.Call("push", entry)
		}
	}
	return entries
}

func encodeBytes(value []byte) js.Value {
	encoded := js.Global().Get("Uint8Array").New(len(value))
	js.CopyBytesToJS(encoded, value)
	return encoded
}

func encodeBridgeError() js.Value {
	body, _ := json.Marshal(map[string]any{
		"error": map[string]string{
			"code":    "internal_error",
			"message": "Internal server error.",
		},
	})
	response := newBufferedResponseWriter()
	response.header.Set("Access-Control-Allow-Origin", "*")
	response.header.Set("Cache-Control", "no-store")
	response.header.Set("Content-Type", "application/json; charset=utf-8")
	response.WriteHeader(http.StatusInternalServerError)
	_, _ = response.Write(append(body, '\n'))
	return encodeResponse(response)
}
