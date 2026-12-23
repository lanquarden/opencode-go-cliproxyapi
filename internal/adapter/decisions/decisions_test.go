package decisions

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"opencode-go-cliproxyapi/internal/errclass"
)

// pi-ai 1.4.0, api/openai-decisions.js: serialized classifier state,
// optional choice description, score labels and inline predicate meanings.
const request = `{"model":"public","input":"{\"id\":9007199254740993}","questions":[
 {"name":"route","type":"choice","instructions":"Where?","choices":[{"value":"z"},{"value":"a","description":"Alpha"}]},
 {"name":"quality","type":"score","instructions":"Rate","levels":[{"label":"bad"},{"label":"good"}]},
 {"name":"safe","type":"predicate","instructions":"Safe?\n\nTrue means: yes\nFalse means: no"}]}`

const response = `{"answers":{
 "safe":{"type":"noul","noul":0},
 "quality":{"type":"score","score":0.6,"confidence":0},
 "route":{"type":"choice","choice":"z","confidence":1,"probabilities":{"a":0,"z":1}}},
 "usage":{"input_tokens":43,"output_tokens":2}}`

func checkJSON(t *testing.T, got []byte, e *errclass.Error, want string) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
	decode := func(b []byte) any {
		var v any
		d := json.NewDecoder(strings.NewReader(string(b)))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if !reflect.DeepEqual(decode(got), decode([]byte(want))) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestBuildRequest(t *testing.T) {
	got, e := BuildRequest("jev", []byte(request))
	checkJSON(t, got, e, `{"model":"jev","state":{"id":9007199254740993},"questions":{
 "route":{"type":"choice","instructions":"Where?","criteria":{"z":"","a":"Alpha"}},
 "quality":{"type":"score","instructions":"Rate","criteria":["bad","good"]},
 "safe":{"type":"noul","instructions":"Safe?\n\nTrue means: yes\nFalse means: no","criteria":{"true":"","false":""}}}}`)
}

const simple = `{"model":"public","input":{},"questions":[{"name":"p","type":"predicate","instructions":"OK?"}]}`
const images = `[{"role":"user","content":[{"type":"input_text","text":"{\"q\":true}"},{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"},{"type":"input_image","image_url":"data:image/png;base64,iVBORw=="}]}]`

func TestImages(t *testing.T) {
	got, e := BuildRequest("jev", []byte(strings.Replace(simple, "{}", images, 1)))
	checkJSON(t, got, e, `{"model":"jev","state":[{"type":"image_url","image_url":{"url":"data:image/jpeg;base64,/9j/"}},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw=="}},{"q":true}],"questions":{"p":{"type":"noul","instructions":"OK?","criteria":{"true":"","false":""}}}}`)
}

func TestConvertResponse(t *testing.T) {
	got, e := ConvertResponse("alias", []byte(request), []byte(response))
	checkJSON(t, got, e, `{"model":"alias","answers":[
 {"name":"route","type":"choice","choice":"z","confidence":1,"probabilities":[{"value":"z","probability":1},{"value":"a","probability":0}]},
 {"name":"quality","type":"score","score":0.6,"confidence":0},
 {"name":"safe","type":"predicate","probability":0}],"usage":{"input_tokens":43,"output_tokens":2}}`)
	got, e = ConvertResponse("alias", []byte(simple), []byte(`{"answers":{"p":{"type":"noul","noul":1}}}`))
	checkJSON(t, got, e, `{"model":"alias","answers":[{"name":"p","type":"predicate","probability":1}]}`)
}

func TestInputUsage(t *testing.T) {
	const counts = `"usage":{"input_tokens":43,"input_tokens_details":{"cached_tokens":2,"cache_write_tokens":3}}`
	got, e := ConvertResponse("alias", []byte(simple), []byte(`{"answers":{"p":{"type":"noul","noul":1}},`+counts+`}`))
	checkJSON(t, got, e, `{"model":"alias","answers":[{"name":"p","type":"predicate","probability":1}],`+counts+`}`)
}

func TestObjectAndStreamFalse(t *testing.T) {
	got, e := BuildRequest("jev", []byte(strings.Replace(simple, "{}", `{"q":123},"stream":false`, 1)))
	checkJSON(t, got, e, `{"model":"jev","state":{"q":123},"questions":{"p":{"type":"noul","instructions":"OK?","criteria":{"true":"","false":""}}}}`)
}

func TestRejectRequest(t *testing.T) {
	for name, body := range map[string]string{
		"bad json": "{", "trailing": simple + `{}`, "null": "null", "missing model": strings.Replace(simple, "public", "", 1),
		"no questions":       `{"model":"m","input":{},"questions":[]}`,
		"stream":             strings.Replace(simple, "{}", `{},"stream":true`, 1),
		"unknown field":      strings.Replace(simple, "{}", `{},"tools":[]`, 1),
		"null input":         strings.Replace(simple, "{}", `null`, 1),
		"plain text":         strings.Replace(simple, "{}", `"plain text"`, 1),
		"not object":         strings.Replace(simple, "{}", `"[]"`, 1),
		"empty name":         strings.Replace(simple, `"p"`, `" "`, 1),
		"empty instructions": strings.Replace(simple, `OK?`, ``, 1),
		"wrong type":         strings.Replace(simple, "predicate", "noul", 1),
		"wrong criteria":     strings.Replace(simple, `"predicate"`, `"predicate","choices":[]`, 1),
		"duplicate name":     strings.Replace(request, "quality", "route", 1),
		"duplicate choice":   strings.Replace(request, `"a"`, `"z"`, 1),
		"one choice":         strings.Replace(request, `{"value":"z"},`, "", 1),
		"one level":          strings.Replace(request, `{"label":"bad"},`, "", 1),
		"empty label":        strings.Replace(request, `"bad"`, `""`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			got, e := BuildRequest("jev", []byte(body))
			if got != nil || e == nil || e.StatusCode != 400 || e.Retryable {
				t.Fatalf("got %s, error %+v", got, e)
			}
		})
	}
}

func TestRejectImage(t *testing.T) {
	for name, value := range map[string]string{
		"role":          strings.Replace(images, "user", "assistant", 1),
		"extra message": images[:len(images)-1] + `,` + images[1:],
		"not text":      strings.Replace(images, "input_text", "input_image", 1),
		"unknown part":  strings.Replace(images, "input_image", "image_url", 1),
		"remote":        strings.Replace(images, "data:image/jpeg;base64,/9j/", "https://invalid.example/private", 1),
		"unsupported":   strings.Replace(images, "png", "webp", 1),
		"empty":         strings.Replace(images, "/9j/", "", 1),
		"bad base64":    strings.Replace(images, "/9j/", "!!!", 1),
		"too many":      strings.Replace(images, `]}]`, strings.Repeat(`,{"type":"input_image","image_url":"data:image/jpeg;base64,/9j/"}`, 127)+`]}]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			got, e := BuildRequest("jev", []byte(strings.Replace(simple, "{}", value, 1)))
			if got != nil || e == nil || e.StatusCode != 400 || e.Class != errclass.ClassUnsupported || strings.Contains(e.Message, "private") {
				t.Fatalf("got %s, error %+v", got, e)
			}
		})
	}
}

func TestRejectResponse(t *testing.T) {
	for name, body := range map[string]string{
		"malformed": "{", "empty": "{}", "null": "null", "array": `{"answers":[]}`,
		"upstream error":      strings.Replace(response, `{`, `{"error":"private",`, 1),
		"missing":             strings.Replace(response, `"safe":{"type":"noul","noul":0},`, "", 1),
		"extra":               strings.Replace(response, `"safe":`, `"extra":{},"safe":`, 1),
		"mismatch":            strings.Replace(response, "safe", "other", 1),
		"refusal":             strings.Replace(response, "noul", "refusal", 1),
		"wrong type":          strings.Replace(response, "score", "choice", 1),
		"negative score":      strings.Replace(response, "0.6", "-0.1", 1),
		"high score":          strings.Replace(response, "0.6", "1.1", 1),
		"negative cached":     strings.Replace(response, `43`, `43,"input_tokens_details":{"cached_tokens":-1}`, 1),
		"null score":          strings.Replace(response, "0.6", "null", 1),
		"null confidence":     strings.Replace(response, `"confidence":0`, `"confidence":null`, 1),
		"invalid confidence":  strings.Replace(response, `"confidence":1`, `"confidence":-0.1`, 1),
		"unknown choice":      strings.Replace(response, `"choice":"z"`, `"choice":"private"`, 1),
		"missing probability": strings.Replace(response, `"a":0,`, "", 1),
		"unknown probability": strings.Replace(response, `"a":0`, `"private":0`, 1),
		"invalid probability": strings.Replace(response, `"a":0`, `"a":null`, 1),
		"invalid noul":        strings.Replace(response, `"noul":0`, `"noul":1.1`, 1),
		"missing noul":        strings.Replace(response, `,"noul":0`, "", 1),
		"invalid usage":       strings.Replace(response, `43`, `-1`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			got, e := ConvertResponse("alias", []byte(request), []byte(body))
			if got != nil || e == nil || e.Class != errclass.ClassTranslation || e.StatusCode != 502 || e.Retryable || strings.Contains(e.Message, "private") {
				t.Fatalf("got %s, error %+v", got, e)
			}
		})
	}
}
