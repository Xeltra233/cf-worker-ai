//go:build js && wasm

// Cloudflare Worker entrypoint for the standard Go js/wasm target.
package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"syscall/js"

	"github.com/xeltra233/cf-worker-ai/internal/gateway"
	"github.com/xeltra233/cf-worker-ai/internal/workerbridge"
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

func main() {
	bridgeHandler = js.FuncOf(dispatchRequest)
	js.Global().Set(bridgeHandlerName, bridgeHandler)
	select {}
}

func dispatchRequest(_ js.Value, arguments []js.Value) any {
	if len(arguments) != 3 || arguments[2].Type() != js.TypeObject {
		return nil
	}

	sink := jsResponseSink{value: arguments[2]}
	request, bindings, err := safelyDecodeRequest(arguments[0], arguments[1])
	if err != nil {
		sink.Fail()
		return nil
	}

	requestContext, cancel := context.WithCancel(request.Context())
	request = request.WithContext(requestContext)
	cancelCallback := js.FuncOf(func(js.Value, []js.Value) any {
		cancel()
		return nil
	})
	if err := sink.setCancel(cancelCallback); err != nil {
		cancelCallback.Release()
		cancel()
		sink.Fail()
		return nil
	}

	go serveRequest(request, bindings, sink, cancel, cancelCallback)
	return nil
}

func serveRequest(request *http.Request, bindings workerBindings, sink jsResponseSink, cancel context.CancelFunc, cancelCallback js.Func) {
	response := workerbridge.NewResponseWriter(sink)
	defer func() {
		if recover() != nil {
			response.Abort()
		}
		sink.clearCancel()
		cancelCallback.Release()
		cancel()
	}()

	gateway.NewHandler(bindings.getenv).ServeHTTP(response, request)
	_ = response.Finish()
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

type jsResponseSink struct {
	value js.Value
}

func (sink jsResponseSink) Start(status int, headers []workerbridge.Header) error {
	_, err := callMethod(sink.value, "start", status, encodeHeaders(headers))
	return err
}

func (sink jsResponseSink) Write(chunk []byte) error {
	promise, err := callMethod(sink.value, "write", encodeBytes(chunk))
	if err != nil {
		return err
	}
	return awaitPromise(promise)
}

func (sink jsResponseSink) Close() error {
	promise, err := callMethod(sink.value, "close")
	if err != nil {
		return err
	}
	return awaitPromise(promise)
}

func (sink jsResponseSink) Fail() {
	_, _ = callMethod(sink.value, "fail")
}

func (sink jsResponseSink) setCancel(callback js.Func) error {
	_, err := callMethod(sink.value, "setCancel", callback)
	return err
}

func (sink jsResponseSink) clearCancel() {
	_, _ = callMethod(sink.value, "clearCancel")
}

func encodeHeaders(headers []workerbridge.Header) js.Value {
	entries := js.Global().Get("Array").New()
	for _, header := range headers {
		entry := js.Global().Get("Array").New()
		entry.Call("push", header.Name)
		entry.Call("push", header.Value)
		entries.Call("push", entry)
	}
	return entries
}

func encodeBytes(value []byte) js.Value {
	encoded := js.Global().Get("Uint8Array").New(len(value))
	js.CopyBytesToJS(encoded, value)
	return encoded
}

func callMethod(target js.Value, name string, arguments ...any) (result js.Value, err error) {
	defer func() {
		if recover() != nil {
			result = js.Undefined()
			err = errors.New("worker response bridge failed")
		}
	}()
	if target.Type() != js.TypeObject && target.Type() != js.TypeFunction {
		return js.Undefined(), errors.New("worker response bridge failed")
	}
	if target.Get(name).Type() != js.TypeFunction {
		return js.Undefined(), errors.New("worker response bridge failed")
	}
	return target.Call(name, arguments...), nil
}

func awaitPromise(value js.Value) error {
	completed := make(chan bool, 1)
	resolved := js.FuncOf(func(js.Value, []js.Value) any {
		completed <- true
		return nil
	})
	rejected := js.FuncOf(func(js.Value, []js.Value) any {
		completed <- false
		return nil
	})

	promise, err := callMethod(js.Global().Get("Promise"), "resolve", value)
	if err == nil {
		_, err = callMethod(promise, "then", resolved, rejected)
	}
	if err != nil {
		resolved.Release()
		rejected.Release()
		return err
	}

	success := <-completed
	resolved.Release()
	rejected.Release()
	if !success {
		return errors.New("worker response bridge failed")
	}
	return nil
}

var _ workerbridge.Sink = jsResponseSink{}
