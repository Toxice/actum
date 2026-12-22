// Package a2a is Agent2Agent protocol v1.0 (design 5.12): the wire shapes, the client behind ASK, and the
// card of a served action.
package a2a

import "encoding/json"

const (
	cardPath = "/.well-known/agent-card.json"
	jsonrpc  = "JSONRPC"
	httpJSON = "HTTP+JSON"
)

type Card struct {
	Name                 string                `json:"name"`
	Description          string                `json:"description"`
	SupportedInterfaces  []Interface           `json:"supportedInterfaces"`
	Version              string                `json:"version"`
	Capabilities         Capabilities          `json:"capabilities"`
	SecuritySchemes      map[string]Scheme     `json:"securitySchemes,omitempty"`
	SecurityRequirements []SecurityRequirement `json:"securityRequirements,omitempty"`
	DefaultInputModes    []string              `json:"defaultInputModes"`
	DefaultOutputModes   []string              `json:"defaultOutputModes"`
	Skills               []Skill               `json:"skills"`
}

type Interface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion"`
	Tenant          string `json:"tenant,omitempty"`
}

type Capabilities struct {
	Streaming bool `json:"streaming"`
}

type Scheme struct {
	HTTPAuth *HTTPAuth `json:"httpAuthSecurityScheme,omitempty"`
}

type HTTPAuth struct {
	Scheme string `json:"scheme"`
}

type SecurityRequirement struct {
	Schemes map[string]StringList `json:"schemes"`
}

type StringList struct {
	List []string `json:"list"`
}

type Skill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
}

// Part holds exactly one of text, raw, url or data.
type Part struct {
	Text      *string         `json:"text,omitempty"`
	Raw       string          `json:"raw,omitempty"`
	URL       string          `json:"url,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
}

type Message struct {
	MessageID string `json:"messageId"`
	Role      string `json:"role"`
	ContextID string `json:"contextId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	Parts     []Part `json:"parts"`
}

type Task struct {
	ID        string     `json:"id"`
	ContextID string     `json:"contextId,omitempty"`
	Status    Status     `json:"status"`
	Artifacts []Artifact `json:"artifacts,omitempty"`
}

type Status struct {
	State     string   `json:"state"`
	Timestamp string   `json:"timestamp,omitempty"`
	Message   *Message `json:"message,omitempty"`
}

type Artifact struct {
	ArtifactID string `json:"artifactId"`
	Name       string `json:"name,omitempty"`
	Parts      []Part `json:"parts"`
}
