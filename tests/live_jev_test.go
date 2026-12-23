//go:build live

package tests_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveJev is opt-in even under the live tag. Use a scoped CPA key,
// never the provider credential. Only the synthetic fixture goes upstream.
func TestLiveJev(t *testing.T) {
	if os.Getenv("JEV_LIVE") != "1" {
		t.Skip("set JEV_LIVE=1 to spend Go allowance on a synthetic decision")
	}
	if os.Getenv("CPA_KEY") == "" || os.Getenv("CPA_HOST") == "" {
		t.Fatal("set CPA_HOST and CPA_KEY explicitly")
	}
	const body = `{"model":"opencode-go/jev-1.16","input":{"fruit":"apple","colour":"red"},"questions":[
 {"name":"fruit","type":"choice","instructions":"Which fruit?","choices":[{"value":"apple","description":"an apple"},{"value":"pear","description":"a pear"}]},
 {"name":"red","type":"predicate","instructions":"Is the fruit red?"},
 {"name":"quality","type":"score","instructions":"How clearly is the fruit specified?","levels":[{"label":"not at all"},{"label":"partly"},{"label":"explicitly"}]}]}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, strings.TrimRight(cpaHost, "/")+"/v1/decisions", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+cpaKey)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("decisions: HTTP %d", resp.StatusCode)
	}
	var out struct {
		Answers []struct {
			Name, Type, Choice string
			Probability, Score *float64
		}
		Usage struct {
			Input int `json:"input_tokens"`
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	a := out.Answers
	if len(a) != 3 || a[0].Name != "fruit" || a[0].Type != "choice" || a[0].Choice != "apple" || a[1].Name != "red" || a[1].Type != "predicate" || a[1].Probability == nil || *a[1].Probability <= .5 || a[2].Name != "quality" || a[2].Type != "score" || a[2].Score == nil || *a[2].Score <= 1 || out.Usage.Input <= 0 {
		t.Fatal("unexpected classification or missing usage")
	}
}
