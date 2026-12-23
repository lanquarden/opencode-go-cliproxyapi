package decisions

import (
	"encoding/json"
	"unicode/utf8"

	"opencode-go-cliproxyapi/internal/errclass"
)

// Pointers distinguish missing and null numeric fields from valid zeroes.
type answer struct {
	Type          string              `json:"type"`
	Choice        string              `json:"choice"`
	Probabilities map[string]*float64 `json:"probabilities"`
	Confidence    *float64            `json:"confidence"`
	Score         *float64            `json:"score"`
	Noul          *float64            `json:"noul"`
}

type usage struct {
	Input   *int64 `json:"input_tokens,omitempty"`
	Output  *int64 `json:"output_tokens,omitempty"`
	Details *struct {
		Cached *int64 `json:"cached_tokens,omitempty"`
		Write  *int64 `json:"cache_write_tokens,omitempty"`
	} `json:"input_tokens_details,omitempty"`
}

func negative(n *int64) bool { return n != nil && *n < 0 }

func (u usage) valid() bool {
	if (u.Input == nil && u.Output == nil) || negative(u.Input) || negative(u.Output) {
		return false
	}
	return u.Details == nil || (!negative(u.Details.Cached) && !negative(u.Details.Write))
}

func badResponse(msg string) *errclass.Error {
	return &errclass.Error{Class: errclass.ClassTranslation, StatusCode: 502, Message: msg}
}

func probability(p *float64) bool { return p != nil && *p >= 0 && *p <= 1 }

func (a answer) convert(q question) (map[string]any, *errclass.Error) {
	out := map[string]any{"name": q.Name, "type": q.Type}
	switch q.Type {
	case "choice":
		if a.Type != "choice" || !probability(a.Confidence) || len(a.Probabilities) != len(q.Choices) || a.Probabilities[a.Choice] == nil {
			return nil, badResponse("invalid System One choice answer")
		}
		probs := make([]map[string]any, 0, len(q.Choices))
		for _, c := range q.Choices {
			p := a.Probabilities[c.Value]
			if !probability(p) {
				return nil, badResponse("invalid System One choice probabilities")
			}
			probs = append(probs, map[string]any{"value": c.Value, "probability": *p})
		}
		out["choice"], out["probabilities"], out["confidence"] = a.Choice, probs, *a.Confidence
	case "score":
		if a.Type != "score" || a.Score == nil || *a.Score < 0 || *a.Score > float64(len(q.Levels)-1) || !probability(a.Confidence) {
			return nil, badResponse("invalid System One score answer")
		}
		out["score"], out["confidence"] = *a.Score, *a.Confidence
	case "predicate":
		if a.Type != "noul" || !probability(a.Noul) {
			return nil, badResponse("invalid System One noul answer")
		}
		out["probability"] = *a.Noul
	}
	return out, nil
}

// ConvertResponse restores the public model and original question and choice
// order. Never return partial answers for malformed or refused classifications.
func ConvertResponse(publicModel string, originalRequest, body []byte) ([]byte, *errclass.Error) {
	r, _, e := parseRequest(originalRequest)
	if e != nil {
		return nil, e
	}
	var resp struct {
		Answers map[string]answer `json:"answers"`
		Usage   *usage            `json:"usage"`
		Error   json.RawMessage   `json:"error"`
	}
	if !utf8.Valid(body) || json.Unmarshal(body, &resp) != nil || (resp.Error != nil && string(resp.Error) != "null") || len(resp.Answers) != len(r.Questions) {
		return nil, badResponse("expected a System One answer per question")
	}
	answers := make([]map[string]any, 0, len(r.Questions))
	for _, q := range r.Questions {
		a, e := resp.Answers[q.Name].convert(q)
		if e != nil {
			return nil, e
		}
		answers = append(answers, a)
	}
	out := map[string]any{"model": publicModel, "answers": answers}
	if u := resp.Usage; u != nil {
		if !u.valid() {
			return nil, badResponse("invalid System One usage")
		}
		out["usage"] = u
	}
	return encode(out)
}
