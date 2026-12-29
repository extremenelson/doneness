package adopt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/extremenelson/doneness/internal/gate"
)

// hookEntry is a hook object adopt installs.
type hookEntry struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

func (h hookEntry) compact() string {
	cmd, _ := gate.EncodeJSON(h.Command, false)
	return fmt.Sprintf(`{"type": "command", "command": %s, "timeout": %d}`, cmd, h.Timeout)
}

func entryFor(r gate.HookRegistration) hookEntry {
	return hookEntry{Type: "command", Command: r.Command, Timeout: int(r.Timeout / time.Second)}
}

// mergeSettings returns settings content with each of regs in it: every existing
// copy of the same hook (any command its Kind recognizes) is replaced where it
// is, or left as it is when its command runs something else too. With no copy, a
// new group is added under the hook's event. Other settings are kept.
//
// minimal selects a text patch that leaves the rest of the file byte for
// byte (for committed files, D17); it falls back to re-marshaling (and says
// so in note) when the file has no "hooks" object or a patch would not
// parse. old == nil means the file does not exist yet.
func mergeSettings(old []byte, regs []gate.HookRegistration, minimal bool) (out []byte, note string, err error) {
	doc := map[string]any{}
	if len(bytes.TrimSpace(old)) == 0 {
		minimal = false
	} else if err := json.Unmarshal(old, &doc); err != nil {
		return nil, "", fmt.Errorf("existing settings are not valid JSON (%v); fix or remove the file and re-run", err)
	}
	if minimal {
		patched, ok := old, true
		for _, r := range regs {
			if patched, ok = patchSettings(patched, r); !ok {
				break
			}
		}
		if ok {
			return patched, "", nil
		}
		note = "rewrote the whole file: it has no \"hooks\" object that can be patched in place"
	}
	out, err = marshalSettings(doc, regs)
	return out, note, err
}

// marshalSettings inserts regs into a decoded settings document and
// re-encodes it with two-space indentation.
func marshalSettings(doc map[string]any, regs []gate.HookRegistration) ([]byte, error) {
	hooks, _ := doc["hooks"].(map[string]any)
	if hooks == nil {
		if _, present := doc["hooks"]; present {
			return nil, errors.New(`settings "hooks" is not an object`)
		}
		hooks = map[string]any{}
	}
	for _, r := range regs {
		groups, isList := hooks[r.Kind.Event].([]any)
		if v, present := hooks[r.Kind.Event]; present && v != nil && !isList {
			return nil, fmt.Errorf("settings %q hooks are not a list", r.Kind.Event)
		}
		h := entryFor(r)
		entry := map[string]any{"type": h.Type, "command": h.Command, "timeout": h.Timeout}
		replaced := false
		for _, g := range groups {
			group, _ := g.(map[string]any)
			list, _ := group["hooks"].([]any)
			for i, item := range list {
				m, _ := item.(map[string]any)
				c, _ := m["command"].(string)
				if _, ok := r.Kind.Binary(c); ok {
					replaced = true
					if r.Kind.RunsOnly(c) {
						for _, key := range voidingKeys {
							delete(m, key)
						}
						maps.Copy(m, entry)
						list[i] = m
					}
				}
			}
		}
		if !replaced {
			group := map[string]any{"hooks": []any{entry}}
			if r.Kind.Matcher != "" {
				group["matcher"] = r.Kind.Matcher
			}
			groups = append(groups, group)
		}
		hooks[r.Kind.Event] = groups
	}
	doc["hooks"] = hooks
	return gate.EncodeJSON(doc, true)
}

// node is a JSON value with its byte span in the source.
type node struct {
	start, end int // [start, end)
	delim      byte
	keys       []string // object member names, in order
	kids       []*node  // object member values or array elements
	str        string   // string scalar value
}

func (n *node) get(key string) *node {
	for i, k := range n.keys {
		if k == key {
			return n.kids[i]
		}
	}
	return nil
}

// parseSpans decodes b into a node tree carrying byte offsets.
func parseSpans(b []byte) (*node, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var value func() (*node, error)
	value = func() (*node, error) {
		start := int(dec.InputOffset())
		for start < len(b) && strings.IndexByte(" \t\r\n:,", b[start]) >= 0 {
			start++
		}
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		n := &node{start: start}
		switch t := tok.(type) {
		case json.Delim:
			n.delim = byte(t)
			for dec.More() {
				if t == '{' {
					k, err := dec.Token()
					if err != nil {
						return nil, err
					}
					n.keys = append(n.keys, k.(string))
				}
				kid, err := value()
				if err != nil {
					return nil, err
				}
				n.kids = append(n.kids, kid)
			}
			if _, err := dec.Token(); err != nil { // closing delimiter
				return nil, err
			}
		case string:
			n.str = t
		}
		n.end = int(dec.InputOffset())
		return n, nil
	}
	return value()
}

// patchSettings splices r into b without reformatting anything else.
func patchSettings(b []byte, r gate.HookRegistration) ([]byte, bool) {
	root, err := parseSpans(b)
	if err != nil || root.delim != '{' {
		return nil, false
	}
	hooks := root.get("hooks")
	if hooks == nil || hooks.delim != '{' {
		return nil, false
	}
	h := entryFor(r)
	group := `{"hooks": [` + h.compact() + `]}`
	if r.Kind.Matcher != "" {
		group = `{"matcher": "` + r.Kind.Matcher + `", ` + group[1:]
	}

	var out []byte
	switch event := hooks.get(r.Kind.Event); {
	case event == nil:
		out = insertMember(b, hooks, `"`+r.Kind.Event+`": [`+group+`]`)
	case event.delim != '[':
		return nil, false
	default:
		existing := findHooks(event, r.Kind)
		if len(existing) == 0 {
			out = insertMember(b, event, group)
			break
		}
		out = b
		for _, item := range slices.Backward(existing) { // last first, so the spans before it stay true
			if r.Kind.RunsOnly(item.get("command").str) {
				out = splice(out, item.start, item.end, h.compactWith(b, item))
			}
		}
		if bytes.Equal(out, b) {
			return b, true
		}
	}

	// The patch must parse and contain exactly the hook we meant to add.
	var check struct {
		Hooks map[string]json.RawMessage `json:"hooks"`
	}
	var groups []struct {
		Hooks []json.RawMessage `json:"hooks"`
	}
	if json.Unmarshal(out, &check) != nil || json.Unmarshal(check.Hooks[r.Kind.Event], &groups) != nil {
		return nil, false
	}
	for _, g := range groups {
		for _, raw := range g.Hooks {
			var e hookEntry
			if json.Unmarshal(raw, &e) == nil && e == h { // someone else's hook need not decode
				return out, true
			}
		}
	}
	return nil, false
}

// voidingKeys are the members of a hook object with which adopt's command would
// not do its work: run in the background, where it can refuse nothing, only for
// some commands, or without sh. A replaced hook loses them.
var voidingKeys = []string{"async", "asyncRewake", "if", "args", "shell"}

// compactWith is compact with the other members of the hook object it replaces,
// but for voidingKeys.
func (h hookEntry) compactWith(b []byte, old *node) string {
	s := strings.TrimSuffix(h.compact(), "}")
	for i, key := range old.keys {
		if key != "type" && key != "command" && key != "timeout" && !slices.Contains(voidingKeys, key) {
			name, _ := json.Marshal(key) // a string always encodes
			s += fmt.Sprintf(", %s: %s", name, b[old.kids[i].start:old.kids[i].end])
		}
	}
	return s + "}"
}

// findHooks returns the hook objects inside an event's array whose command runs
// the hook k.
func findHooks(event *node, k gate.HookKind) []*node {
	var found []*node
	for _, g := range event.kids {
		list := g.get("hooks")
		if g.delim != '{' || list == nil || list.delim != '[' {
			continue
		}
		for _, item := range list.kids {
			if item.delim != '{' {
				continue
			}
			if c := item.get("command"); c != nil {
				if _, ok := k.Binary(c.str); ok {
					found = append(found, item)
				}
			}
		}
	}
	return found
}

// insertMember adds text as the last member/element of container, on its
// own line, indented like its siblings.
func insertMember(b []byte, container *node, text string) []byte {
	if n := len(container.kids); n > 0 {
		last := container.kids[n-1]
		// An object member's value starts on its key's line, so the value's
		// line indent is the member indent.
		indent := lineIndent(b, last.start)
		return splice(b, last.end, last.end, ",\n"+indent+text)
	}
	outer := lineIndent(b, container.start)
	return splice(b, container.start+1, container.end-1, "\n"+outer+indentUnit(b)+text+"\n"+outer)
}

func lineIndent(b []byte, pos int) string {
	start := bytes.LastIndexByte(b[:pos], '\n') + 1
	end := start
	for end < len(b) && (b[end] == ' ' || b[end] == '\t') {
		end++
	}
	return string(b[start:end])
}

// indentUnit guesses the file's indentation step: a tab, or the smallest
// run of leading spaces, defaulting to two spaces.
func indentUnit(b []byte) string {
	best := ""
	for _, line := range strings.Split(string(b), "\n") {
		trimmed := strings.TrimLeft(line, " \t")
		lead := line[:len(line)-len(trimmed)]
		if lead == "" || trimmed == "" {
			continue
		}
		if strings.HasPrefix(lead, "\t") {
			return "\t"
		}
		if best == "" || len(lead) < len(best) {
			best = lead
		}
	}
	if best == "" {
		return "  "
	}
	return best
}

func splice(b []byte, from, to int, text string) []byte {
	out := make([]byte, 0, len(b)+len(text))
	out = append(out, b[:from]...)
	out = append(out, text...)
	return append(out, b[to:]...)
}
