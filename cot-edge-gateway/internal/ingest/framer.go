package ingest

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

var ErrEventTooLarge = errors.New("CoT event exceeds configured frame limit")

// Framer incrementally extracts one complete XML event at a time. It accepts
// whitespace between events but rejects arbitrary garbage and declarations.
type Framer struct {
	buffer []byte
	max    int
}

func NewFramer(max int) *Framer { return &Framer{max: max} }

func (f *Framer) Push(data []byte) { f.buffer = append(f.buffer, data...) }
func (f *Framer) Buffered() int    { return len(f.buffer) }

// Next returns ready=false when more bytes are required. The returned frame is
// copied so callers may retain it after the next Push.
func (f *Framer) Next() (frame []byte, ready bool, err error) {
	if len(f.buffer) == 0 {
		return nil, false, nil
	}
	start := eventStart(f.buffer)
	if start < 0 {
		if isEventPrefix(f.buffer) {
			if len(f.buffer) > f.max {
				return nil, false, ErrEventTooLarge
			}
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("stream does not begin with an <event> element")
	}
	if start > 0 {
		if len(bytes.TrimSpace(f.buffer[:start])) != 0 {
			return nil, false, fmt.Errorf("non-whitespace data before <event>")
		}
		f.buffer = f.buffer[start:]
	}
	decoder := xml.NewDecoder(bytes.NewReader(f.buffer))
	depth := 0
	started := false
	for {
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			if tokenErr == io.EOF || errors.Is(tokenErr, io.ErrUnexpectedEOF) || strings.Contains(tokenErr.Error(), "unexpected EOF") {
				if len(f.buffer) > f.max {
					return nil, false, ErrEventTooLarge
				}
				return nil, false, nil
			}
			return nil, false, fmt.Errorf("malformed XML stream: %w", tokenErr)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if !started {
				if t.Name.Local != "event" || t.Name.Space != "" {
					return nil, false, fmt.Errorf("root must be an unnamespaced event")
				}
				started = true
			}
			depth++
		case xml.EndElement:
			depth--
			if started && depth == 0 {
				end := int(decoder.InputOffset())
				if end > f.max {
					return nil, false, ErrEventTooLarge
				}
				frame = append([]byte(nil), f.buffer[:end]...)
				f.buffer = append(f.buffer[:0], f.buffer[end:]...)
				return frame, true, nil
			}
		}
	}
}

func eventStart(data []byte) int {
	needle := []byte("<event")
	for offset := 0; offset+len(needle) <= len(data); {
		i := bytes.Index(data[offset:], needle)
		if i < 0 {
			return -1
		}
		i += offset
		end := i + len(needle)
		if end == len(data) || data[end] == '>' || data[end] == '/' || data[end] == ' ' || data[end] == '\t' || data[end] == '\r' || data[end] == '\n' {
			return i
		}
		offset = i + 1
	}
	return -1
}

func isEventPrefix(data []byte) bool {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return true
	}
	needle := []byte("<event")
	return len(trimmed) < len(needle) && bytes.Equal(trimmed, needle[:len(trimmed)])
}
