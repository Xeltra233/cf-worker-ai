package sse

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

type tinyChunkReader struct {
	value []byte
	size  int
}

func (reader *tinyChunkReader) Read(destination []byte) (int, error) {
	if len(reader.value) == 0 {
		return 0, io.EOF
	}
	count := reader.size
	if count > len(destination) {
		count = len(destination)
	}
	if count > len(reader.value) {
		count = len(reader.value)
	}
	copy(destination, reader.value[:count])
	reader.value = reader.value[count:]
	return count, nil
}

func TestDecoderHandlesChunkingCRLFAndFields(t *testing.T) {
	input := ": keepalive\r\nevent: message\r\nid: 7\r\nretry: 1500\r\ndata: first\r\ndata: second\r\n\r\ndata: [DONE]\n\n"
	decoder := NewDecoder(&tinyChunkReader{value: []byte(input), size: 2}, 1024)

	first, err := decoder.Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if first.Event != "message" || first.ID != "7" || first.Data != "first\nsecond" || first.RetryMillis == nil || *first.RetryMillis != 1500 {
		t.Fatalf("first event = %#v", first)
	}
	if len(first.Comments) != 1 || first.Comments[0] != "keepalive" {
		t.Fatalf("comments = %#v", first.Comments)
	}

	done, err := decoder.Next()
	if err != nil || !done.Done || done.Data != "[DONE]" || done.ID != "7" {
		t.Fatalf("done event = %#v, error = %v", done, err)
	}
	if _, err := decoder.Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("final error = %v", err)
	}
}

func TestDecoderDispatchesEOFFragmentAndEnforcesLimit(t *testing.T) {
	decoder := NewDecoder(strings.NewReader("data: tail"), 64)
	event, err := decoder.Next()
	if err != nil || event.Data != "tail" {
		t.Fatalf("event = %#v, error = %v", event, err)
	}

	decoder = NewDecoder(strings.NewReader("data: 123456789\n\n"), 8)
	if _, err := decoder.Next(); !errors.Is(err, ErrEventTooLarge) {
		t.Fatalf("Next() error = %v, want %v", err, ErrEventTooLarge)
	}
	if _, err := NewDecoder(nil, 64).Next(); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("nil reader error = %v, want %v", err, ErrInvalidEvent)
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	retry := int64(250)
	want := Event{Event: "delta", Data: "one\ntwo", ID: "abc", RetryMillis: &retry, Comments: []string{"ok"}}
	var encoded bytes.Buffer
	if err := Encode(&encoded, want); err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	got, err := NewDecoder(&encoded, 1024).Next()
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if got.Event != want.Event || got.Data != want.Data || got.ID != want.ID || got.RetryMillis == nil || *got.RetryMillis != retry {
		t.Fatalf("round trip = %#v", got)
	}
}
