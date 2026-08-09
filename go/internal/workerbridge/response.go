// Package workerbridge adapts a blocking net/http response writer to a streaming runtime sink.
package workerbridge

import (
	"errors"
	"net/http"
	"sort"
)

var (
	ErrResponseClosed = errors.New("response stream is closed")
	ErrStreamFailed   = errors.New("response stream failed")
)

type Header struct {
	Name  string
	Value string
}

// Sink methods block until the runtime has accepted the operation. Write therefore carries
// downstream backpressure back into the serving Go goroutine.
type Sink interface {
	Start(status int, headers []Header) error
	Write(chunk []byte) error
	Close() error
	Fail()
}

type ResponseWriter struct {
	header  http.Header
	sink    Sink
	status  int
	started bool
	closed  bool
	failed  bool
	err     error
}

func NewResponseWriter(sink Sink) *ResponseWriter {
	return &ResponseWriter{header: make(http.Header), sink: sink}
}

func (writer *ResponseWriter) Header() http.Header {
	return writer.header
}

func (writer *ResponseWriter) WriteHeader(status int) {
	if writer.started || writer.closed {
		return
	}
	if status < 100 || status > 999 {
		panic("invalid WriteHeader code")
	}
	writer.status = status
	writer.start()
}

func (writer *ResponseWriter) Write(value []byte) (int, error) {
	if writer.closed {
		return 0, ErrResponseClosed
	}
	if !writer.started {
		writer.status = http.StatusOK
		writer.start()
	}
	if writer.err != nil {
		return 0, writer.err
	}
	if len(value) == 0 {
		return 0, nil
	}
	if writer.sink == nil {
		writer.err = ErrStreamFailed
		return 0, writer.err
	}
	if err := writer.sink.Write(value); err != nil {
		writer.err = ErrStreamFailed
		return 0, writer.err
	}
	return len(value), nil
}

func (writer *ResponseWriter) Flush() {
	_ = writer.FlushError()
}

func (writer *ResponseWriter) FlushError() error {
	if writer.closed {
		return ErrResponseClosed
	}
	if !writer.started {
		writer.status = http.StatusOK
		writer.start()
	}
	return writer.err
}

func (writer *ResponseWriter) Finish() error {
	if writer.closed {
		return writer.err
	}
	if !writer.started {
		writer.status = http.StatusOK
		writer.start()
	}
	writer.closed = true
	if writer.err != nil || writer.sink == nil {
		writer.fail()
		if writer.err == nil {
			writer.err = ErrStreamFailed
		}
		return writer.err
	}
	if err := writer.sink.Close(); err != nil {
		writer.err = ErrStreamFailed
		writer.fail()
		return writer.err
	}
	return nil
}

func (writer *ResponseWriter) Abort() {
	if writer.closed && writer.failed {
		return
	}
	writer.closed = true
	if writer.err == nil {
		writer.err = ErrStreamFailed
	}
	writer.fail()
}

func (writer *ResponseWriter) start() {
	writer.started = true
	if writer.sink == nil {
		writer.err = ErrStreamFailed
		return
	}
	if err := writer.sink.Start(writer.status, flattenHeaders(writer.header)); err != nil {
		writer.err = ErrStreamFailed
	}
}

func (writer *ResponseWriter) fail() {
	if writer.failed {
		return
	}
	writer.failed = true
	if writer.sink != nil {
		writer.sink.Fail()
	}
}

func flattenHeaders(header http.Header) []Header {
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, name)
	}
	sort.Strings(names)

	result := make([]Header, 0, len(header))
	for _, name := range names {
		for _, value := range header.Values(name) {
			result = append(result, Header{Name: name, Value: value})
		}
	}
	return result
}

var _ http.ResponseWriter = (*ResponseWriter)(nil)
var _ http.Flusher = (*ResponseWriter)(nil)
