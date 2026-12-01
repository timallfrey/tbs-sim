package app

import (
	"encoding/json"
)

// patcher turns successive States into minimal patches for the live feed:
// changed top-level sections, and for list sections only the changed
// elements, keyed by their "id". Clients start from a full State and merge.
type patcher struct {
	top   map[string]string
	elems map[string]map[string]string
}

func newPatcher() *patcher {
	return &patcher{top: map[string]string{}, elems: map[string]map[string]string{}}
}

// listSections are the State fields that are lists of {id, ...} objects.
var listSections = map[string]bool{"banks": true, "points": true, "analysers": true, "devices": true, "instruments": true}

// diff returns the patch from the previous State to st (nil if unchanged).
// A list section's patch maps id → element.
func (p *patcher) diff(st State) map[string]any {
	raw, _ := json.Marshal(st)
	var sections map[string]json.RawMessage
	json.Unmarshal(raw, &sections)
	out := map[string]any{}
	for name, val := range sections {
		if !listSections[name] {
			if p.top[name] != string(val) {
				p.top[name] = string(val)
				out[name] = val
			}
			continue
		}
		var items []json.RawMessage
		json.Unmarshal(val, &items)
		prev := p.elems[name]
		if prev == nil {
			prev = map[string]string{}
			p.elems[name] = prev
		}
		changed := map[string]json.RawMessage{}
		for _, it := range items {
			var id struct {
				ID string `json:"id"`
			}
			json.Unmarshal(it, &id)
			if prev[id.ID] != string(it) {
				prev[id.ID] = string(it)
				changed[id.ID] = it
			}
		}
		if len(changed) > 0 {
			out[name] = changed
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
