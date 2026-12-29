package hub

// Agent2Agent 1.0 between two hubs: the messages, the errors and the card of docs/a2a-sessions.md. All of it but the
// card goes in envelopes, which is a custom binding of the protocol (its specification, 5.8 and 12).

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/files"
	"github.com/toxice/ostio-cli/internal/seal"
)

// The page describes both, so a change that breaks either needs a new URI.
const (
	bindingURI  = "https://github.com/Toxice/ostio-cli/blob/main/docs/a2a-sessions.md#sealed/v1"
	sessionsURI = "https://github.com/Toxice/ostio-cli/blob/main/docs/a2a-sessions.md#sessions/v1"
	a2aVersion  = "1.0"
	fetchMethod = "ostio/fetch"
)

// wireMessage is an Agent2Agent Message.
type wireMessage struct {
	ID         string                     `json:"messageId"`
	ContextID  string                     `json:"contextId,omitempty"`
	TaskID     string                     `json:"taskId,omitempty"`
	Role       string                     `json:"role"`
	Parts      []wirePart                 `json:"parts"`
	Extensions []string                   `json:"extensions,omitempty"`
	Meta       map[string]json.RawMessage `json:"metadata,omitempty"`
}

const (
	wireFileKind   = "ostio_file_v1"
	maxAttachments = 10
)

type wireFilePart struct {
	Kind string        `json:"kind"`
	File files.FileRef `json:"file"`
}

type wirePart struct {
	Text string        `json:"text,omitempty"`
	Data *wireFilePart `json:"data,omitempty"`
}

func validWireParts(parts []wirePart) bool {
	if len(parts) == 0 || len(parts) > 1+maxAttachments {
		return false
	}
	if parts[0].Text == "" || parts[0].Data != nil {
		return false
	}
	for _, p := range parts[1:] {
		if p.Text != "" || p.Data == nil || p.Data.Kind != wireFileKind {
			return false
		}
	}
	return true
}

// wireMeta is what the extension puts into a message's metadata.
type wireMeta struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Person bool   `json:"person"`
}

type messageForm struct {
	Message wireMessage `json:"message"`
}

func messageOf(p Parcel, role, contextID string) wireMessage {
	meta, _ := json.Marshal(wireMeta{p.From, p.To, p.Person}) // strings and a bool: it cannot fail
	parts := make([]wirePart, 0, 1+len(p.Attachments))
	parts = append(parts, wirePart{Text: p.Text})
	for _, att := range p.Attachments {
		att.LocalPath = "" // local paths never leave this machine
		parts = append(parts, wirePart{Data: &wireFilePart{Kind: wireFileKind, File: att}})
	}
	return wireMessage{ID: p.ID, ContextID: contextID, Role: role, Parts: parts,
		Extensions: []string{sessionsURI}, Meta: map[string]json.RawMessage{sessionsURI: meta}}
}

// parcel is what m carries from the hub with the key theirs to the one with the key ours. ok: it has the form. fits: its
// contextId is that of the two sessions it names; else one of the hubs has another key than when they connected.
func (m wireMessage) parcel(ours, theirs string) (p Parcel, ok, fits bool) {
	var meta wireMeta
	if !validWireParts(m.Parts) || !slices.Contains(m.Extensions, sessionsURI) || json.Unmarshal(m.Meta[sessionsURI], &meta) != nil {
		return Parcel{ID: m.ID}, false, false
	}
	p = Parcel{ID: m.ID, From: meta.From, To: meta.To, Text: m.Parts[0].Text, Person: meta.Person}
	if len(m.Parts) > 1 {
		p.Attachments = make([]files.FileRef, 0, len(m.Parts)-1)
		for _, part := range m.Parts[1:] {
			ref := part.Data.File
			ref.LocalPath = "" // never trust a peer's local path
			p.Attachments = append(p.Attachments, ref)
		}
	}
	return p, m.ContextID != "", m.ContextID == contextID(ours, p.To, theirs, p.From)
}

// contextID names the conversation of two sessions. Both hubs compute the same, so neither has to tell the other.
func contextID(ourKey, ourSession, theirKey, theirSession string) string {
	ends := []string{ourKey + "/" + ourSession, theirKey + "/" + theirSession}
	slices.Sort(ends)
	sum := sha256.Sum256([]byte("ostio context v1\n" + ends[0] + "\n" + ends[1]))
	return hex.EncodeToString(sum[:])[:32]
}

type rpcDetail struct {
	Type   string `json:"@type"`
	Reason string `json:"reason"`
	Domain string `json:"domain"`
}

type rpcError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    []rpcDetail `json:"data"`
}

func rpcAnswer(status int, id json.RawMessage, key string, v any) sealedReply {
	r := say(status, map[string]any{"jsonrpc": "2.0", "id": id, key: v})
	r.Extensions = sessionsURI
	return r
}

func rpcFail(status int, id json.RawMessage, code int, reason, domain, message string) sealedReply {
	return rpcAnswer(status, id, "error", rpcError{code, message, []rpcDetail{{"type.googleapis.com/google.rpc.ErrorInfo", reason, domain}}})
}

// our own refusals, in the range that A2A leaves free
var ourCodes = map[string]int{"validation_error": -32602, "not_found": -32050, "talk_refused": -32051, "too_many_requests": -32052, "internal_error": -32053, keyChanged: -32602}

// keyChanged is for a message whose contextId is not the one of its sessions. It is not final: the message waits until
// the two have connected again.
const keyChanged = "connection_changed"

const ourDomain = "ostio"

// rpcRefuse sends one of our codes and nothing that tells more.
func rpcRefuse(status int, id json.RawMessage, code string) sealedReply {
	return rpcFail(status, id, ourCodes[code], code, ourDomain, code)
}

// a2aRefuse sends one of the protocol's own errors.
func a2aRefuse(id json.RawMessage, code int, reason, message string) sealedReply {
	return rpcFail(http.StatusOK, id, code, reason, "a2a-protocol.org", message)
}

// notAsked is the refusal of a request that does not name what we speak.
func notAsked(head seal.Head, id json.RawMessage) (r sealedReply, bad bool) {
	if head.Version != a2aVersion { // none means 0.3
		return a2aRefuse(id, -32009, "VERSION_NOT_SUPPORTED", "send version "+a2aVersion), true
	}
	if !slices.ContainsFunc(strings.Split(head.Extensions, ","), func(x string) bool { return strings.TrimSpace(x) == sessionsURI }) {
		return a2aRefuse(id, -32008, "EXTENSION_SUPPORT_REQUIRED", "use the extension "+sessionsURI), true
	}
	return r, false
}

// otherMethod answers every method but SendMessage and ours. There are no tasks: a message is taken or refused at once.
func otherMethod(method string, id json.RawMessage) sealedReply {
	switch method {
	case "GetTask", "CancelTask":
		return a2aRefuse(id, -32001, "TASK_NOT_FOUND", "there is no task with this id")
	case "ListTasks":
		return rpcAnswer(http.StatusOK, id, "result", map[string]any{"tasks": []string{}, "nextPageToken": "", "pageSize": 0, "totalSize": 0})
	case "SendStreamingMessage", "SubscribeToTask", "GetExtendedAgentCard":
		return a2aRefuse(id, -32004, "UNSUPPORTED_OPERATION", "this hub does not do this")
	case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig", "ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig":
		return a2aRefuse(id, -32003, "PUSH_NOTIFICATION_NOT_SUPPORTED", "this hub sends no push notifications")
	default:
		return a2aRefuse(id, -32601, "METHOD_NOT_FOUND", "unknown method; this hub has SendMessage and "+fetchMethod)
	}
}

// sessionCard is the public card of the sessions. Whoever knows the address can read it, so it names nobody and
// nothing of this hub. Other hubs do not use it: their address and key come from the link.
func (d *door) sessionCard(w http.ResponseWriter, _ *http.Request) {
	text := []string{"text/plain"}
	answer(w, http.StatusOK, a2a.Card{
		Name: "Ostio", Version: "1",
		Description:         "Passes messages between the coding sessions of two people. Connect with a link from the owner.",
		SupportedInterfaces: []a2a.Interface{{URL: d.doorAddress() + "/sessions", ProtocolBinding: bindingURI, ProtocolVersion: a2aVersion}},
		Capabilities: a2a.Capabilities{Extensions: []a2a.Extension{{URI: sessionsURI, Required: true,
			Description: "Names the sending and the receiving session, and lets a hub without a public address fetch its messages."}}},
		SecuritySchemes:      map[string]a2a.Scheme{"session_key": {HTTPAuth: &a2a.HTTPAuth{Scheme: "Bearer"}}},
		SecurityRequirements: []a2a.SecurityRequirement{{Schemes: map[string]a2a.StringList{"session_key": {List: []string{}}}}},
		DefaultInputModes:    text, DefaultOutputModes: text,
		Skills: []a2a.Skill{{ID: "message_session", Name: "Message a shared session", Tags: []string{"message", "coding"},
			Description: "Sends a text to a coding session that its owner shares with you."}},
	})
}
