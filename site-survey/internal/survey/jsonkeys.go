package survey

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"
)

var errDuplicateKey = errors.New("duplicate object key (keys are case-insensitive)")

// checkJSONKeys detects ambiguous keys before decoding into Go structs. The
// standard decoder matches struct fields case-insensitively, so a byte-for-byte
// comparison would miss aliases that overwrite a field. Limit nesting too.
func checkJSONKeys(r io.Reader) error {
	d := json.NewDecoder(r)
	d.UseNumber()
	if err := scanJSONValue(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing or malformed JSON")
	}
	return nil
}
func scanJSONValue(d *json.Decoder, depth int) error {
	if depth > 128 {
		return errors.New("JSON nesting limit exceeded")
	}
	tok, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for d.More() {
			token, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := token.(string)
			if !ok {
				return errors.New("invalid object key")
			}
			folded := foldKey(key)
			if _, exists := seen[folded]; exists {
				return errDuplicateKey
			}
			seen[folded] = struct{}{}
			if err := scanJSONValue(d, depth+1); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil {
			return err
		}
		if end != json.Delim('}') {
			return errors.New("invalid object")
		}
		return nil
	case '[':
		for d.More() {
			if err := scanJSONValue(d, depth+1); err != nil {
				return err
			}
		}
		end, err := d.Token()
		if err != nil {
			return err
		}
		if end != json.Delim(']') {
			return errors.New("invalid array")
		}
		return nil
	default:
		return errors.New("unexpected JSON delimiter")
	}
}

// unicode.SimpleFold matches the case-folding semantics used by encoding/json.
func foldKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		min := r
		for x := unicode.SimpleFold(r); x != r; x = unicode.SimpleFold(x) {
			if x < min {
				min = x
			}
		}
		b.WriteRune(min)
	}
	return b.String()
}
