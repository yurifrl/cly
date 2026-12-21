package jsonmerge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// PullOptions controls PullSourceChanges.
type PullOptions struct {
	// DryRun reports whether the overlay would change without writing it.
	DryRun bool
	// PreserveLeadingComments keeps the overlay's leading comment block when
	// rewriting it.
	PreserveLeadingComments bool
}

// PullResult reports what PullSourceChanges absorbed.
type PullResult struct {
	OverlayChanged bool
	// Absorbed lists source paths whose changes were merged into the overlay.
	Absorbed []string
}

type syncState struct {
	Sources map[string]json.RawMessage `json:"sources"`
}

func loadSyncState(path string) (map[string]any, error) {
	bases := make(map[string]any)
	if path == "" {
		return bases, nil
	}
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return bases, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read tern sync state: %w", err)
	}
	var state syncState
	if err := json.Unmarshal(raw, &state); err != nil {
		return nil, fmt.Errorf("parse tern sync state: %w", err)
	}
	for src, doc := range state.Sources {
		val, err := decodeDocument(doc, src)
		if err != nil {
			return nil, fmt.Errorf("parse tern sync state entry %s: %w", src, err)
		}
		bases[src] = val
	}
	return bases, nil
}

// PullSourceChanges absorbs changes made in source JSON/JSONC files into the
// overlay file using a three-way merge against the per-source base stored in
// statePath (the content recorded after the last successful sync).
//
// A source key that changed since its base is applied to the overlay when the
// overlay has not changed that key since its own base; edits in the overlay
// win conflicts. New source keys absent from both base and overlay are
// appended, and source deletions are absorbed when the overlay still matches
// the base. Missing source files are skipped.
//
// The state file is not modified here; call RecordSourceStates after pushing
// the overlay back to the sources.
func PullSourceChanges(overlayPath, statePath string, sources []string, opts PullOptions) (PullResult, error) {
	var res PullResult

	overlayRaw, err := os.ReadFile(overlayPath)
	if err != nil {
		return res, fmt.Errorf("read overlay: %w", err)
	}
	overlayDoc, err := decodeDocument(overlayRaw, overlayPath)
	if err != nil {
		return res, err
	}
	overlayObj, ok := overlayDoc.(*orderedObject)
	if !ok {
		return res, fmt.Errorf("%s: top-level JSON value must be an object", overlayPath)
	}

	bases, err := loadSyncState(statePath)
	if err != nil {
		return res, err
	}

	work := overlayObj
	for _, src := range sources {
		raw, err := os.ReadFile(src)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return res, fmt.Errorf("read %s: %w", src, err)
		}
		srcDoc, err := decodeDocument(raw, src)
		if err != nil {
			return res, err
		}
		srcObj, ok := srcDoc.(*orderedObject)
		if !ok {
			return res, fmt.Errorf("%s: top-level JSON value must be an object", src)
		}
		baseObj := newOrderedObject()
		if b, ok := bases[src]; ok {
			if bo, ok := b.(*orderedObject); ok {
				baseObj = bo
			}
		}
		next := mergeChanges(baseObj, work, srcObj)
		if !equalValues(work, next) {
			work = next
			res.Absorbed = append(res.Absorbed, src)
		}
	}

	if equalValues(overlayObj, work) {
		return res, nil
	}
	res.OverlayChanged = true
	out, err := encodeDocument(work)
	if err != nil {
		return res, err
	}
	if opts.PreserveLeadingComments {
		if prefix := leadingCommentBlock(overlayRaw); len(prefix) > 0 {
			out = append(append([]byte{}, prefix...), out...)
		}
	}
	if bytes.Equal(overlayRaw, out) {
		res.OverlayChanged = false
		return res, nil
	}
	if opts.DryRun {
		return res, nil
	}
	mode := os.FileMode(0644)
	if info, statErr := os.Stat(overlayPath); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := os.WriteFile(overlayPath, out, mode); err != nil {
		return res, fmt.Errorf("write overlay: %w", err)
	}
	return res, nil
}

// RecordSourceStates stores the current content of each listed source file as
// its synced base in statePath. Entries for other paths are preserved; a
// listed source that no longer exists is dropped from the state.
func RecordSourceStates(statePath string, sources []string) error {
	if statePath == "" {
		return nil
	}
	state := syncState{Sources: map[string]json.RawMessage{}}
	raw, err := os.ReadFile(statePath)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &state); err != nil {
			return fmt.Errorf("parse tern sync state: %w", err)
		}
		if state.Sources == nil {
			state.Sources = map[string]json.RawMessage{}
		}
	case !os.IsNotExist(err):
		return fmt.Errorf("read tern sync state: %w", err)
	}
	for _, src := range sources {
		raw, err := os.ReadFile(src)
		if os.IsNotExist(err) {
			delete(state.Sources, src)
			continue
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", src, err)
		}
		doc, err := decodeDocument(raw, src)
		if err != nil {
			return err
		}
		out, err := encodeDocument(doc)
		if err != nil {
			return err
		}
		state.Sources[src] = json.RawMessage(out)
	}
	out, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	if err := os.MkdirAll(filepath.Dir(statePath), 0755); err != nil {
		return fmt.Errorf("create tern sync state dir: %w", err)
	}
	if err := os.WriteFile(statePath, out, 0644); err != nil {
		return fmt.Errorf("write tern sync state: %w", err)
	}
	return nil
}

// mergeChanges applies source changes (relative to base) onto work.
func mergeChanges(base, work, source *orderedObject) *orderedObject {
	out := newOrderedObject()
	for _, key := range work.keys {
		wVal := work.vals[key]
		bVal, bHas := base.vals[key]
		sVal, sHas := source.vals[key]
		if val, keep := mergeKeyChanges(bHas, bVal, wVal, sHas, sVal); keep {
			out.set(key, val)
		}
	}
	for _, key := range source.keys {
		if _, ok := work.vals[key]; ok {
			continue
		}
		if _, ok := base.vals[key]; ok {
			continue
		}
		out.set(key, source.vals[key])
	}
	return out
}

func mergeKeyChanges(bHas bool, bVal, wVal any, sHas bool, sVal any) (any, bool) {
	if !sHas {
		if !bHas {
			return wVal, true
		}
		if equalValues(wVal, bVal) {
			return nil, false
		}
		return wVal, true
	}
	if bHas {
		bObj, bOK := bVal.(*orderedObject)
		wObj, wOK := wVal.(*orderedObject)
		sObj, sOK := sVal.(*orderedObject)
		if bOK && wOK && sOK {
			return mergeChanges(bObj, wObj, sObj), true
		}
		if equalValues(sVal, bVal) {
			return wVal, true
		}
		if equalValues(wVal, bVal) {
			return sVal, true
		}
		if equalValues(wVal, sVal) {
			return wVal, true
		}
		return wVal, true
	}
	if equalValues(wVal, sVal) {
		return wVal, true
	}
	return wVal, true
}

func equalValues(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	switch av := a.(type) {
	case *orderedObject:
		bv, ok := b.(*orderedObject)
		if !ok || len(av.vals) != len(bv.vals) {
			return false
		}
		for key, val := range av.vals {
			other, ok := bv.vals[key]
			if !ok || !equalValues(val, other) {
				return false
			}
		}
		return true
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !equalValues(av[i], bv[i]) {
				return false
			}
		}
		return true
	case json.Number:
		bv, ok := b.(json.Number)
		return ok && string(av) == string(bv)
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	default:
		return false
	}
}
