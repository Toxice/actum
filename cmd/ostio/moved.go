package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// movedToActum answers the commands of the .act language, which is a program of its own since 0.7.
func movedToActum(command string, stdin io.Reader, stderr io.Writer) (code int, moved bool) {
	switch command {
	case "check", "test", "run", "serve", "deploy", "types", "hook", "hooks", "guide":
	default:
		return 0, false
	}
	fmt.Fprintf(stderr, "%q is now part of Actum: actum %s ...\nGet it at https://github.com/Toxice/actum-lang\n", command, command)
	if command == "hook" {
		in, _ := io.ReadAll(io.LimitReader(stdin, 1<<20))
		if isStop(in) {
			return 1, true // 2 would block the stop, and the agent could never finish
		}
	}
	return 2, true // an agent's settings may still name a guard: it must go on blocking
}

// isStop reports a Stop event of an agent. A broken or cut-off event is one only when its own top level says so.
func isStop(event []byte) bool {
	name, hasActive, whole := top(event)
	return stopName(name) || name == "" && hasActive && whole
}

// top reads the event's own fields, the top level of the object, as far as the input goes. What the model wrote
// sits deeper, in tool_input, and must not decide what kind of event this is. whole is false for input that is
// cut off or broken; hasActive is that stop_hook_active is there.
func top(stdin []byte) (name string, hasActive, whole bool) {
	dec := json.NewDecoder(bytes.NewReader(stdin))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return
		}
		var value json.Token
		for depth := 0; ; { // the whole value, without building it, however deep it is
			t, err := dec.Token()
			if err != nil {
				return
			}
			if depth == 0 {
				value = t
			}
			switch t {
			case json.Delim('{'), json.Delim('['):
				depth++
			case json.Delim('}'), json.Delim(']'):
				depth--
			}
			if depth == 0 {
				break
			}
		}
		switch key {
		case "hook_event_name", "hookEventName", "event":
			if name == "" {
				name, _ = value.(string)
			}
		case "stop_hook_active":
			hasActive = true
		}
	}
	if _, err := dec.Token(); err != nil {
		return
	}
	_, err := dec.Token()
	whole = err == io.EOF
	return
}

func stopName(name string) bool {
	return name == "Stop" || name == "SubagentStop" || name == "AfterAgent" || name == "stop"
}
