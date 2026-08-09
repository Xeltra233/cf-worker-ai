// Package sse implements bounded, incremental Server-Sent Events parsing and encoding.
package sse

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
)

const DefaultMaxEventBytes = 1024 * 1024

var (
	ErrEventTooLarge = errors.New("SSE event is too large")
	ErrInvalidEvent  = errors.New("invalid SSE event")
)

type Event struct {
	Event       string
	Data        string
	ID          string
	RetryMillis *int64
	Comments    []string
	Done        bool
}

type Decoder struct {
	reader  *bufio.Reader
	maximum int
	lastID  string
}

func NewDecoder(reader io.Reader, maximumEventBytes int) *Decoder {
	if maximumEventBytes <= 0 {
		maximumEventBytes = DefaultMaxEventBytes
	}
	if reader == nil {
		return &Decoder{maximum: maximumEventBytes}
	}
	return &Decoder{
		reader:  bufio.NewReaderSize(reader, 4096),
		maximum: maximumEventBytes,
	}
}

func (decoder *Decoder) Next() (Event, error) {
	if decoder == nil || decoder.reader == nil {
		return Event{}, ErrInvalidEvent
	}

	for {
		var event Event
		var data []string
		hasData := false
		used := 0

		for {
			line, atEOF, consumed, err := decoder.readLine(decoder.maximum - used)
			if err != nil {
				if errors.Is(err, io.EOF) {
					return Event{}, io.EOF
				}
				return Event{}, err
			}
			used += consumed
			if used > decoder.maximum {
				return Event{}, ErrEventTooLarge
			}

			if len(line) == 0 {
				if hasData {
					event.Data = strings.Join(data, "\n")
					event.Done = event.Data == "[DONE]"
					if event.ID == "" {
						event.ID = decoder.lastID
					}
					return event, nil
				}
				if atEOF {
					return Event{}, io.EOF
				}
				break
			}

			if line[0] == ':' {
				comment := string(line[1:])
				if strings.HasPrefix(comment, " ") {
					comment = comment[1:]
				}
				event.Comments = append(event.Comments, comment)
			} else {
				field, value := splitField(line)
				switch field {
				case "data":
					hasData = true
					data = append(data, value)
				case "event":
					event.Event = value
				case "id":
					if !strings.ContainsRune(value, '\x00') {
						event.ID = value
						decoder.lastID = value
					}
				case "retry":
					if retry, err := strconv.ParseInt(value, 10, 64); err == nil && retry >= 0 {
						event.RetryMillis = &retry
					}
				}
			}

			if atEOF {
				if !hasData {
					return Event{}, io.EOF
				}
				event.Data = strings.Join(data, "\n")
				event.Done = event.Data == "[DONE]"
				if event.ID == "" {
					event.ID = decoder.lastID
				}
				return event, nil
			}
		}
	}
}

func (decoder *Decoder) readLine(limit int) ([]byte, bool, int, error) {
	if limit <= 0 {
		return nil, false, 0, ErrEventTooLarge
	}
	line := make([]byte, 0, 128)
	consumed := 0
	for {
		fragment, err := decoder.reader.ReadSlice('\n')
		consumed += len(fragment)
		if consumed > limit {
			return nil, false, consumed, ErrEventTooLarge
		}
		line = append(line, fragment...)

		switch {
		case err == nil:
			return trimLineEnding(line), false, consumed, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) > 0:
			return trimLineEnding(line), true, consumed, nil
		case errors.Is(err, io.EOF):
			return nil, true, 0, io.EOF
		default:
			return nil, false, consumed, ErrInvalidEvent
		}
	}
}

func trimLineEnding(line []byte) []byte {
	if len(line) > 0 && line[len(line)-1] == '\n' {
		line = line[:len(line)-1]
	}
	if len(line) > 0 && line[len(line)-1] == '\r' {
		line = line[:len(line)-1]
	}
	return line
}

func splitField(line []byte) (string, string) {
	index := bytes.IndexByte(line, ':')
	if index < 0 {
		return string(line), ""
	}
	value := line[index+1:]
	if len(value) > 0 && value[0] == ' ' {
		value = value[1:]
	}
	return string(line[:index]), string(value)
}

func Encode(writer io.Writer, event Event) error {
	if writer == nil || containsLineBreak(event.Event) || containsLineBreak(event.ID) {
		return ErrInvalidEvent
	}
	for _, comment := range event.Comments {
		if containsLineBreak(comment) {
			return ErrInvalidEvent
		}
		if _, err := io.WriteString(writer, ": "+comment+"\n"); err != nil {
			return err
		}
	}
	if event.Event != "" {
		if _, err := io.WriteString(writer, "event: "+event.Event+"\n"); err != nil {
			return err
		}
	}
	if event.ID != "" {
		if _, err := io.WriteString(writer, "id: "+event.ID+"\n"); err != nil {
			return err
		}
	}
	if event.RetryMillis != nil {
		if *event.RetryMillis < 0 {
			return ErrInvalidEvent
		}
		if _, err := io.WriteString(writer, "retry: "+strconv.FormatInt(*event.RetryMillis, 10)+"\n"); err != nil {
			return err
		}
	}
	data := event.Data
	if event.Done {
		data = "[DONE]"
	}
	for _, line := range strings.Split(data, "\n") {
		if strings.ContainsRune(line, '\r') {
			return ErrInvalidEvent
		}
		if _, err := io.WriteString(writer, "data: "+line+"\n"); err != nil {
			return err
		}
	}
	_, err := io.WriteString(writer, "\n")
	return err
}

func containsLineBreak(value string) bool {
	return strings.ContainsAny(value, "\r\n")
}
