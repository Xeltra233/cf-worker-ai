package workerbridge

import (
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"
)

type fakeSink struct {
	status       int
	headers      []Header
	chunks       [][]byte
	writeStarted chan struct{}
	releaseWrite chan struct{}
	startErr     error
	writeErr     error
	closeErr     error
	closed       bool
	failed       int
}

func (sink *fakeSink) Start(status int, headers []Header) error {
	sink.status = status
	sink.headers = append([]Header(nil), headers...)
	return sink.startErr
}

func (sink *fakeSink) Write(chunk []byte) error {
	if sink.writeStarted != nil {
		close(sink.writeStarted)
		<-sink.releaseWrite
	}
	sink.chunks = append(sink.chunks, append([]byte(nil), chunk...))
	return sink.writeErr
}

func (sink *fakeSink) Close() error {
	sink.closed = true
	return sink.closeErr
}

func (sink *fakeSink) Fail() {
	sink.failed++
}

func TestResponseWriterStreamsWithBackpressure(t *testing.T) {
	sink := &fakeSink{
		writeStarted: make(chan struct{}),
		releaseWrite: make(chan struct{}),
	}
	writer := NewResponseWriter(sink)
	writer.Header().Add("X-Second", "two")
	writer.Header().Add("X-First", "one")

	type result struct {
		count int
		err   error
	}
	done := make(chan result, 1)
	go func() {
		count, err := writer.Write([]byte("chunk"))
		done <- result{count: count, err: err}
	}()
	<-sink.writeStarted
	select {
	case <-done:
		t.Fatal("Write returned before the sink released backpressure")
	default:
	}
	close(sink.releaseWrite)
	select {
	case got := <-done:
		if got.count != 5 || got.err != nil {
			t.Fatalf("Write() = %d, %v", got.count, got.err)
		}
	case <-time.After(time.Second):
		t.Fatal("Write did not resume after backpressure release")
	}
	if err := writer.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	if sink.status != http.StatusOK || !sink.closed || sink.failed != 0 || string(sink.chunks[0]) != "chunk" {
		t.Fatalf("sink = %#v", sink)
	}
	if want := []Header{{Name: "X-First", Value: "one"}, {Name: "X-Second", Value: "two"}}; !reflect.DeepEqual(sink.headers, want) {
		t.Fatalf("headers = %#v, want %#v", sink.headers, want)
	}
}

func TestResponseWriterFlushStartsHeaders(t *testing.T) {
	sink := &fakeSink{}
	writer := NewResponseWriter(sink)
	writer.Header().Set("Content-Type", "text/event-stream")
	if err := writer.FlushError(); err != nil {
		t.Fatalf("FlushError() error = %v", err)
	}
	writer.Header().Set("X-Late", "not-forwarded")
	if err := writer.Finish(); err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	if sink.status != http.StatusOK || len(sink.headers) != 1 || sink.headers[0].Name != "Content-Type" {
		t.Fatalf("sink headers = %#v", sink.headers)
	}
}

func TestResponseWriterFailureAbortsSink(t *testing.T) {
	sink := &fakeSink{writeErr: errors.New("runtime rejection")}
	writer := NewResponseWriter(sink)
	if _, err := writer.Write([]byte("chunk")); !errors.Is(err, ErrStreamFailed) {
		t.Fatalf("Write() error = %v", err)
	}
	if err := writer.Finish(); !errors.Is(err, ErrStreamFailed) {
		t.Fatalf("Finish() error = %v", err)
	}
	if sink.failed != 1 || sink.closed {
		t.Fatalf("sink failed = %d, closed = %v", sink.failed, sink.closed)
	}
	writer.Abort()
	if sink.failed != 1 {
		t.Fatalf("duplicate failure count = %d", sink.failed)
	}
}
