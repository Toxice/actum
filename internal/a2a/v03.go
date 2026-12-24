package a2a

// Version 0.3 on the wire (design 5.12). What arrives in 0.3 is rewritten to the 1.0 shape here, at the edge,
// so the client, the server and raw() see one shape. Both 0.3 bindings are read: JSON-RPC marks objects with
// kind, HTTP+JSON writes a message's parts as content and a data part as data.data.

import (
	"encoding/json"
	"strings"
)

type object = map[string]json.RawMessage

// edit rewrites a JSON object. Anything else is given back as it is, for the reader to refuse.
func edit(b json.RawMessage, f func(object)) json.RawMessage {
	var m object
	if json.Unmarshal(b, &m) != nil || m == nil {
		return b
	}
	f(m)
	if out, err := json.Marshal(m); err == nil {
		return out
	}
	return b
}

// each rewrites every item of the list at m[key].
func each(m object, key string, f func(json.RawMessage) json.RawMessage) {
	var list []json.RawMessage
	if json.Unmarshal(m[key], &list) != nil || list == nil {
		return
	}
	for i := range list {
		list[i] = f(list[i])
	}
	if out, err := json.Marshal(list); err == nil {
		m[key] = out
	}
}

func str(b json.RawMessage) string {
	var s string
	_ = json.Unmarshal(b, &s) // not a string: ""
	return s
}

func quoted(s string) json.RawMessage {
	b, _ := json.Marshal(s) // a string always encodes
	return b
}

// MessageFrom03 is a 0.3 message in the 1.0 shape. rpc is the binding it came over: only HTTP+JSON writes
// content and data.data.
func MessageFrom03(b json.RawMessage, rpc bool) json.RawMessage {
	return edit(b, func(m object) {
		delete(m, "kind")
		if c, ok := m["content"]; ok && !rpc {
			m["parts"] = c
			delete(m, "content")
		}
		if r := str(m["role"]); r == "user" || r == "agent" {
			m["role"] = quoted("ROLE_" + strings.ToUpper(r))
		}
		each(m, "parts", func(p json.RawMessage) json.RawMessage { return partFrom03(p, rpc) })
	})
}

func partFrom03(b json.RawMessage, rpc bool) json.RawMessage {
	return edit(b, func(p object) {
		// JSON-RPC names the kind and holds the object itself; HTTP+JSON wraps it once more
		if d, ok := p["data"]; ok && !rpc && p["kind"] == nil {
			var w object
			if json.Unmarshal(d, &w) == nil && len(w) == 1 && w["data"] != nil {
				p["data"] = w["data"]
			}
		}
		delete(p, "kind")
		// 1.0 data may be any value; 0.3 takes an object, so others travel as {"value": x}, marked
		var meta struct {
			Compat bool `json:"data_part_compat"`
		}
		var w object
		if json.Unmarshal(p["metadata"], &meta) == nil && meta.Compat && json.Unmarshal(p["data"], &w) == nil && len(w) == 1 && w["value"] != nil {
			p["data"] = w["value"]
			delete(p, "metadata")
		}
		var f object
		if json.Unmarshal(p["file"], &f) != nil {
			return
		}
		for to, from := range map[string][]string{"url": {"uri", "fileWithUri"}, "raw": {"bytes", "fileWithBytes"}, "mediaType": {"mimeType"}, "filename": {"name"}} {
			for _, k := range from {
				if v, ok := f[k]; ok {
					p[to] = v
				}
			}
		}
		if p["url"] != nil || p["raw"] != nil {
			delete(p, "file") // else it stays, so the reader still sees a file
		}
	})
}

// taskFrom03 is a 0.3 task in the 1.0 shape.
func taskFrom03(b json.RawMessage, rpc bool) json.RawMessage {
	return edit(b, func(t object) {
		delete(t, "kind")
		if s, ok := t["status"]; ok {
			t["status"] = edit(s, func(s object) {
				if state := str(s["state"]); state != "" {
					if !strings.HasPrefix(state, "TASK_STATE_") {
						state = "TASK_STATE_" + strings.ToUpper(strings.ReplaceAll(state, "-", "_"))
					}
					s["state"] = quoted(strings.Replace(state, "CANCELLED", "CANCELED", 1))
				}
				if m, ok := s["message"]; ok {
					s["message"] = MessageFrom03(m, rpc)
				}
			})
		}
		each(t, "artifacts", func(a json.RawMessage) json.RawMessage {
			return edit(a, func(a object) {
				each(a, "parts", func(p json.RawMessage) json.RawMessage { return partFrom03(p, rpc) })
			})
		})
		each(t, "history", func(m json.RawMessage) json.RawMessage { return MessageFrom03(m, rpc) })
	})
}

// sendResultFrom03 is the answer to a 0.3 message as SendMessage's result in 1.0: {task} or {message}. JSON-RPC
// gives the task or message itself, named by kind.
func sendResultFrom03(b json.RawMessage, rpc bool) json.RawMessage {
	if rpc {
		var k object
		if json.Unmarshal(b, &k) != nil {
			return nil
		}
		switch kind := str(k["kind"]); kind {
		case "task", "message":
			b, _ = json.Marshal(object{kind: b})
		default:
			return nil
		}
	}
	return edit(b, func(one object) {
		if m, ok := one["msg"]; ok { // the field's name in the protocol's .proto file
			one["message"] = m
			delete(one, "msg")
		}
		if m, ok := one["message"]; ok {
			one["message"] = MessageFrom03(m, rpc)
		}
		if t, ok := one["task"]; ok {
			one["task"] = taskFrom03(t, rpc)
		}
	})
}

// message03 is what the client sends in 0.3: one part, text or a record.
func message03(id string, part Part, rpc bool) map[string]any {
	one := map[string]any{}
	switch {
	case part.Data == nil:
		one["text"] = *part.Text
	case rpc:
		one["data"] = part.Data
	default:
		one["data"] = map[string]any{"data": part.Data}
	}
	if rpc {
		one["kind"] = "text"
		if part.Data != nil {
			one["kind"] = "data"
		}
		return map[string]any{"kind": "message", "messageId": id, "role": "user", "parts": []any{one}}
	}
	return map[string]any{"messageId": id, "role": "ROLE_USER", "content": []any{one}}
}

// TaskToV03 is t as a 0.3 JSON-RPC result.
func TaskToV03(t Task) map[string]any {
	status := map[string]any{"state": strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(t.Status.State, "TASK_STATE_"), "_", "-"))}
	if t.Status.Timestamp != "" {
		status["timestamp"] = t.Status.Timestamp
	}
	if m := t.Status.Message; m != nil {
		status["message"] = map[string]any{"kind": "message", "messageId": m.MessageID, "role": strings.ToLower(strings.TrimPrefix(m.Role, "ROLE_")), "parts": partsTo03(m.Parts)}
	}
	out := map[string]any{"kind": "task", "id": t.ID, "contextId": t.ContextID, "status": status}
	var artifacts []any
	for _, a := range t.Artifacts {
		artifacts = append(artifacts, map[string]any{"artifactId": a.ArtifactID, "parts": partsTo03(a.Parts)})
	}
	if artifacts != nil {
		out["artifacts"] = artifacts
	}
	return out
}

// partsTo03 rewrites the text and data parts, the only ones this server makes.
func partsTo03(parts []Part) []any {
	out := []any{}
	for _, p := range parts {
		switch {
		case p.Text != nil:
			out = append(out, map[string]any{"kind": "text", "text": *p.Text})
		case strings.HasPrefix(string(p.Data), "{"):
			out = append(out, map[string]any{"kind": "data", "data": p.Data})
		case p.Data != nil:
			out = append(out, map[string]any{"kind": "data", "data": map[string]any{"value": p.Data}, "metadata": map[string]any{"data_part_compat": true}})
		}
	}
	return out
}
