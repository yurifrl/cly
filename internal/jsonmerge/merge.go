package jsonmerge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/yurifrl/cly/pkg/jsonc"
)

// orderedObject is a JSON object that keeps key order, so merging overlay
// keys into an existing file only rewrites what actually changed instead of
// re-sorting the whole document.
type orderedObject struct {
	keys []string
	vals map[string]any
}

func newOrderedObject() *orderedObject {
	return &orderedObject{vals: make(map[string]any)}
}

func (o *orderedObject) set(key string, val any) {
	if _, exists := o.vals[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = val
}

// MergeOptions controls MergeFilesWithOptions.
type MergeOptions struct {
	// DryRun computes the merged document and reports whether the target would
	// change without creating or writing it.
	DryRun bool
	// PreserveLeadingComments keeps a JSONC target's leading comment block
	// (before the opening brace) when rewriting it.
	PreserveLeadingComments bool
}

// MergeFiles deep-merges the JSON/JSONC file at overlayPath over targetPath
// in place and returns whether targetPath was written. Objects merge
// recursively, overlay scalars and arrays replace target values, and keys
// present only in the target are preserved. Both inputs accept JSONC comments,
// trailing commas, and ${VAR} expansion.
func MergeFiles(overlayPath, targetPath string) (bool, error) {
	return MergeFilesWithOptions(overlayPath, targetPath, MergeOptions{})
}

// MergeFilesWithOptions is MergeFiles with options. With DryRun nothing is
// written; the return value still reports whether the target would change.
func MergeFilesWithOptions(overlayPath, targetPath string, opts MergeOptions) (bool, error) {
	overlay, err := readDocument(overlayPath)
	if err != nil {
		return false, err
	}

	var target any
	var existing []byte
	raw, err := os.ReadFile(targetPath)
	switch {
	case err == nil:
		existing = raw
		target, err = decodeDocument(raw, targetPath)
		if err != nil {
			return false, err
		}
	case !os.IsNotExist(err):
		return false, fmt.Errorf("read target: %w", err)
	}

	merged := mergeValues(target, overlay)
	out, err := encodeDocument(merged)
	if err != nil {
		return false, err
	}
	if opts.PreserveLeadingComments {
		if prefix := leadingCommentBlock(existing); len(prefix) > 0 {
			out = append(append([]byte{}, prefix...), out...)
		}
	}
	if bytes.Equal(existing, out) {
		return false, nil
	}
	if opts.DryRun {
		return true, nil
	}

	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return false, fmt.Errorf("create target dir: %w", err)
	}
	mode := os.FileMode(0644)
	if info, statErr := os.Stat(targetPath); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := os.WriteFile(targetPath, out, mode); err != nil {
		return false, fmt.Errorf("write target: %w", err)
	}
	return true, nil
}

func readDocument(path string) (any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read overlay: %w", err)
	}
	return decodeDocument(raw, path)
}

// leadingCommentBlock returns the leading // and /* */ comment lines of a
// JSONC document (including blank lines between them) with their newlines, so
// a rewritten JSONC file keeps its header comments.
func leadingCommentBlock(raw []byte) []byte {
	lines := bytes.SplitAfter(raw, []byte("\n"))
	var out []byte
	inBlock := false
	for _, line := range lines {
		trimmed := bytes.TrimSpace(line)
		if inBlock {
			out = append(out, line...)
			if bytes.Contains(trimmed, []byte("*/")) {
				inBlock = false
			}
			continue
		}
		if len(trimmed) == 0 || bytes.HasPrefix(trimmed, []byte("//")) {
			out = append(out, line...)
			continue
		}
		if bytes.HasPrefix(trimmed, []byte("/*")) {
			out = append(out, line...)
			if !bytes.Contains(trimmed, []byte("*/")) {
				inBlock = true
			}
			continue
		}
		break
	}
	return out
}

func decodeDocument(raw []byte, path string) (any, error) {
	converted, err := jsonc.Convert(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(converted))
	dec.UseNumber()
	val, err := decodeValue(dec)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected trailing JSON")
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return val, nil
}

func decodeValue(dec *json.Decoder) (any, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	return decodeToken(dec, tok)
}

func decodeToken(dec *json.Decoder, tok json.Token) (any, error) {
	delim, ok := tok.(json.Delim)
	if !ok {
		switch tok.(type) {
		case nil, bool, string, json.Number:
			return tok, nil
		default:
			return nil, fmt.Errorf("unexpected token %v", tok)
		}
	}

	switch delim {
	case '{':
		obj := newOrderedObject()
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			key, ok := keyTok.(string)
			if !ok {
				return nil, fmt.Errorf("expected object key, got %v", keyTok)
			}
			val, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			obj.set(key, val)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return obj, nil
	case '[':
		arr := []any{}
		for dec.More() {
			val, err := decodeValue(dec)
			if err != nil {
				return nil, err
			}
			arr = append(arr, val)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return arr, nil
	default:
		return nil, fmt.Errorf("unexpected delimiter %q", delim)
	}
}

// mergeValues returns overlay over target: nested objects merge recursively
// (target key order first, new overlay keys appended), any other overlay value
// replaces the target value.
func mergeValues(target, overlay any) any {
	targetObj, targetOK := target.(*orderedObject)
	overlayObj, overlayOK := overlay.(*orderedObject)
	if !targetOK || !overlayOK {
		return overlay
	}
	merged := newOrderedObject()
	for _, key := range targetObj.keys {
		merged.set(key, targetObj.vals[key])
	}
	for _, key := range overlayObj.keys {
		val := overlayObj.vals[key]
		if existing, ok := merged.vals[key]; ok {
			val = mergeValues(existing, val)
		}
		merged.set(key, val)
	}
	return merged
}

func encodeDocument(val any) ([]byte, error) {
	var compact bytes.Buffer
	if err := writeCompact(&compact, val); err != nil {
		return nil, err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	return pretty.Bytes(), nil
}

func writeCompact(buf *bytes.Buffer, val any) error {
	switch v := val.(type) {
	case *orderedObject:
		buf.WriteByte('{')
		for i, key := range v.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			token, err := marshalNoEscape(key)
			if err != nil {
				return err
			}
			buf.Write(token)
			buf.WriteByte(':')
			if err := writeCompact(buf, v.vals[key]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCompact(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	default:
		token, err := marshalNoEscape(v)
		if err != nil {
			return err
		}
		buf.Write(token)
	}
	return nil
}

// marshalNoEscape encodes a scalar without HTML-escaping (<, >, &) so values
// like URLs survive a merge untouched.
func marshalNoEscape(val any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(val); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
