// Package decisions translates non-streaming OpenAI Decisions requests
// to the System One classifier protocol and back.
package decisions

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"opencode-go-cliproxyapi/internal/errclass"
)

type requestBody struct {
	Model     string          `json:"model"`
	Input     json.RawMessage `json:"input"`
	Questions []question      `json:"questions"`
	Stream    json.RawMessage `json:"stream"`
}

type question struct {
	Name         string `json:"name"`
	Type         string `json:"type"`
	Instructions string `json:"instructions"`
	Choices      []struct {
		Value       string `json:"value"`
		Description string `json:"description"`
	} `json:"choices"`
	Levels []struct {
		Label string `json:"label"`
	} `json:"levels"`
}

func invalid(msg string) *errclass.Error {
	return &errclass.Error{Class: errclass.ClassTranslation, StatusCode: 400, Message: msg}
}
func unsupported(msg string) *errclass.Error {
	return &errclass.Error{Class: errclass.ClassUnsupported, StatusCode: 400, Message: msg}
}

// Only accept fields that can be translated; never echo decoder errors
// containing caller-supplied data.
func strict(body []byte, target any) bool {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	return utf8.Valid(body) && json.Valid(body) && d.Decode(target) == nil
}

func (q question) wire() (map[string]any, *errclass.Error) {
	if strings.TrimSpace(q.Name) == "" || strings.TrimSpace(q.Instructions) == "" {
		return nil, invalid("Decisions question requires name and instructions")
	}
	if (q.Type != "choice" && q.Choices != nil) || (q.Type != "score" && q.Levels != nil) {
		return nil, invalid("Decisions criteria do not match question type")
	}
	wire := map[string]any{"type": q.Type, "instructions": q.Instructions}
	switch q.Type {
	case "choice":
		if len(q.Choices) < 2 {
			return nil, invalid("Decisions choice requires at least two choices")
		}
		criteria := make(map[string]string, len(q.Choices))
		for _, c := range q.Choices {
			if _, ok := criteria[c.Value]; ok || strings.TrimSpace(c.Value) == "" {
				return nil, invalid("Decisions choices require distinct nonempty values")
			}
			criteria[c.Value] = c.Description
		}
		wire["criteria"] = criteria
	case "score":
		if len(q.Levels) < 2 {
			return nil, invalid("Decisions score requires at least two levels")
		}
		labels := make([]string, len(q.Levels))
		for i, l := range q.Levels {
			if strings.TrimSpace(l.Label) == "" {
				return nil, invalid("Decisions score requires nonempty level labels")
			}
			labels[i] = l.Label
		}
		wire["criteria"] = labels
	case "predicate":
		// pi-ai already appends any true/false meanings to the instructions.
		wire["type"] = "noul"
		wire["criteria"] = map[string]string{"true": "", "false": ""}
	default:
		return nil, unsupported("unsupported Decisions question type")
	}
	return wire, nil
}

func parseRequest(body []byte) (*requestBody, map[string]any, *errclass.Error) {
	var r requestBody
	if !strict(body, &r) || strings.TrimSpace(r.Model) == "" || len(r.Questions) == 0 {
		return nil, nil, invalid("expected Decisions model, input and questions")
	}
	if r.Stream != nil && string(r.Stream) != "false" {
		return nil, nil, unsupported("Decisions does not support streaming")
	}
	questions := make(map[string]any, len(r.Questions))
	for _, q := range r.Questions {
		if _, ok := questions[q.Name]; ok {
			return nil, nil, invalid("duplicate Decisions question name")
		}
		w, e := q.wire()
		if e != nil {
			return nil, nil, e
		}
		questions[q.Name] = w
	}
	return &r, questions, nil
}

type part struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
}

func inlineImage(url string) bool {
	header, data, ok := strings.Cut(url, ",")
	if !ok || (header != "data:image/png;base64" && header != "data:image/jpeg;base64") || data == "" || strings.ContainsAny(data, "\r\n") {
		return false
	}
	_, err := base64.StdEncoding.Strict().DecodeString(data)
	return err == nil
}

func state(input json.RawMessage) (any, *errclass.Error) {
	raw := input
	var parts []any
	switch {
	case len(input) > 0 && input[0] == '"':
		var text string
		if json.Unmarshal(input, &text) != nil {
			return nil, invalid("invalid Decisions input text")
		}
		raw = json.RawMessage(text)
	case len(input) > 0 && input[0] == '[':
		var messages []struct {
			Role    string `json:"role"`
			Content []part `json:"content"`
		}
		if !strict(input, &messages) || len(messages) != 1 || messages[0].Role != "user" {
			return nil, unsupported("Decisions expects a single user message")
		}
		content := messages[0].Content
		if len(content) == 0 || len(content) > 129 || content[0].Type != "input_text" || content[0].ImageURL != "" {
			return nil, unsupported("Decisions expects input_text followed by at most 128 images")
		}
		raw = json.RawMessage(content[0].Text)
		for _, p := range content[1:] {
			if p.Type != "input_image" || p.Text != "" || !inlineImage(p.ImageURL) {
				return nil, unsupported("Decisions requires inline base64 JPEG or PNG images")
			}
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": p.ImageURL}})
		}
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || !json.Valid(raw) {
		return nil, invalid("Decisions input must contain a JSON state object")
	}
	if len(parts) > 0 {
		return append(parts, raw), nil
	}
	return raw, nil
}

// BuildRequest rewrites the model and maps named questions to System One.
func BuildRequest(upstreamModel string, body []byte) ([]byte, *errclass.Error) {
	r, questions, e := parseRequest(body)
	if e != nil {
		return nil, e
	}
	s, e := state(r.Input)
	if e != nil {
		return nil, e
	}
	return encode(map[string]any{"model": upstreamModel, "state": s, "questions": questions})
}

func encode(v any) ([]byte, *errclass.Error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, errclass.Translation("failed to encode classifier JSON")
	}
	return b, nil
}
