package plugin

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestDecisionsExecutor(t *testing.T) {
	const public = "opencode-go/jev-1.16"
	const models = `{"data":[{"id":"jev-1.16","type":"decision","recommended_api":"systemone","limit":{"context":64000},"api":{"systemone":{"base_url":"https://untrusted.invalid"}}},{"id":"glm-5.3","recommended_api":"chat-completions"}]}`
	const body = `{"model":"opencode-go/jev-1.16","input":{"color":"red"},"questions":[{"type":"predicate","name":"p","instructions":"Is it red?"}]}`
	for _, tc := range []struct {
		name, extra, url string
		status           int
	}{
		{"default", "", "https://opencode.ai/inference/go/systemone/v1/systemone", 200},
		{"private", "base-url: https://proxy.example/v1/\n", "https://proxy.example/v1/systemone", 200},
		{"denied", "", "https://opencode.ai/inference/go/systemone/v1/systemone", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, f := newTestManager(wrapWithCatalog(models, func(method string, payload []byte) ([]byte, error) {
				if method != pluginabi.MethodHostHTTPDo {
					return hostOK(map[string]any{}), nil
				}
				result := `{"answers":{"p":{"type":"noul","noul":0.9}},"usage":{"input_tokens":20,"output_tokens":0}}`
				if tc.status != 200 {
					result = `{"error":{"message":"private-workspace"}}`
				}
				return hostOK(pluginapi.HTTPResponse{StatusCode: tc.status, Body: []byte(result)}), nil
			}))
			t.Cleanup(func() { _, _ = m.HandleCall("plugin.shutdown", nil) })
			raw, err := m.HandleCall("plugin.register", lifecycleRequestBody(testValidYAML+tc.extra+"protocols:\n  systemone: true\n"))
			if err != nil {
				t.Fatal(err)
			}
			var reg registrationResult
			decodeResult(t, raw, &reg)
			if !slices.Contains(reg.Capabilities.ExecutorInputFormats, decisionsFormat) || !slices.Contains(reg.Capabilities.ExecutorOutputFormats, decisionsFormat) {
				t.Fatal("missing decision formats")
			}
			raw, err = m.handleModels()
			if err != nil {
				t.Fatal(err)
			}
			var directory pluginapi.ModelResponse
			decodeResult(t, raw, &directory)
			if len(directory.Models) != 2 {
				t.Fatalf("catalog: %+v", directory)
			}
			for _, model := range directory.Models {
				if model.SupportsDecisions != (model.ID == public) {
					t.Fatalf("wrong model capability: %+v", model)
				}
			}
			for _, bad := range []struct {
				model, format string
				stream        bool
			}{{public, "openai", false}, {public, "claude", false}, {public, "openai-response", true}, {public, decisionsFormat, true}, {"opencode-go/glm-5.3", decisionsFormat, false}} {
				raw, err = m.HandleCall("executor.execute", execReqBody(bad.model, bad.format, []byte(body), bad.stream))
				if err != nil {
					t.Fatal(err)
				}
				env := decodeEnv(t, raw)
				if env.OK || env.Error == nil || env.Error.HTTPStatus != 400 {
					t.Fatalf("wrong rejection %+v: %s", bad, raw)
				}
			}
			if len(f.callsOf(pluginabi.MethodHostHTTPDo)) != 1 || len(f.callsOf(pluginabi.MethodHostHTTPDoStream)) != 0 {
				t.Fatal("invalid request reached upstream")
			}
			env := mustExecute(t, m, public, decisionsFormat, []byte(body))
			wire := lastWire(t, f, pluginabi.MethodHostHTTPDo)
			if wire["url"] != tc.url || wire["method"] != http.MethodPost {
				t.Fatalf("wrong destination: %v", wire["url"])
			}
			headers := wire["headers"].(map[string]any)
			if headers["Authorization"].([]any)[0] != "Bearer "+testKey || headers["Content-Type"].([]any)[0] != "application/json" {
				t.Fatal("bad auth or content type")
			}
			upstream := string(wireBody(t, wire, "body"))
			if !strings.Contains(upstream, `"model":"jev-1.16"`) || !strings.Contains(upstream, `"type":"noul"`) {
				t.Fatalf("wrong request %s", upstream)
			}
			if tc.status == 403 {
				if env.Error == nil || env.Error.HTTPStatus != 403 || strings.Contains(env.Error.Message, "private-workspace") {
					t.Fatal("upstream denial not sanitized")
				}
				return
			}
			var resp pluginapi.ExecutorResponse
			if !env.OK || json.Unmarshal(env.Result, &resp) != nil || !strings.Contains(string(resp.Payload), `"probability":0.9`) || !strings.Contains(string(resp.Payload), `"input_tokens":20`) {
				t.Fatalf("wrong response: %+v %s", env, resp.Payload)
			}
		})
	}
}
