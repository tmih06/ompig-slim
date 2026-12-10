package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAITemperatureSupportControlsRequestField(t *testing.T) {
	trueValue := true
	falseValue := false
	transports := []struct {
		name      string
		responses bool
		path      string
	}{
		{name: "completions", path: "/v1/chat/completions"},
		{name: "responses", responses: true, path: "/v1/responses"},
	}
	support := []struct {
		name   string
		compat *OpenAICompat
		want   bool
	}{
		{name: "default", want: true},
		{name: "supported", compat: &OpenAICompat{SupportsTemperature: &trueValue}, want: true},
		{name: "unsupported", compat: &OpenAICompat{SupportsTemperature: &falseValue}, want: false},
	}
	for _, transport := range transports {
		for _, fixture := range support {
			t.Run(transport.name+"/"+fixture.name, func(t *testing.T) {
				bodies := make(chan map[string]any, 1)
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != transport.path {
						t.Errorf("request path = %s, want %s", r.URL.Path, transport.path)
					}
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Errorf("request body decode: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					bodies <- body
					w.Header().Set("Content-Type", "text/event-stream")
					if transport.responses {
						_, _ = fmt.Fprint(w, `data: {"type":"response.output_item.added","output_index":0,"item":{"id":"fixture-message","type":"message","role":"assistant","content":[]}}

data: {"type":"response.output_text.delta","output_index":0,"delta":"answer"}

data: {"type":"response.completed","response":{"id":"fixture","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}}

`)
						return
					}
					_, _ = fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"answer"},"finish_reason":"stop"}]}

data: [DONE]

`)
				}))
				defer server.Close()

				var provider Provider
				if transport.responses {
					provider = NewOpenAIResponsesProvider(OpenAIResponsesConfig{BaseURL: server.URL + "/v1", APIKey: "fixture", Model: "fixture", ProviderID: "openai", Compat: fixture.compat})
				} else {
					provider = NewOpenAIProvider(OpenAIConfig{BaseURL: server.URL + "/v1", APIKey: "fixture", Model: "fixture", ProviderID: "openai", Compat: fixture.compat})
				}
				defer provider.Close()
				stream, err := provider.Stream(context.Background(), NormalizeContext(Context{Messages: []Message{UserMessage{Content: UserText("hello"), Timestamp: 1}}}), StreamOptions{Temperature: 0.25, TemperatureSet: true, MaxRetries: new(0)})
				if err != nil {
					t.Fatal(err)
				}
				if result := stream.Result(); result == nil || result.ErrorMessage != "" {
					t.Fatalf("stream result: %+v", result)
				}
				body := <-bodies
				_, present := body["temperature"]
				if present != fixture.want {
					t.Fatalf("temperature present = %v, want %v; body %+v", present, fixture.want, body)
				}
				if present && body["temperature"] != 0.25 {
					t.Fatalf("temperature = %v, want 0.25", body["temperature"])
				}
			})
		}
	}
}

func TestGoogleTemperatureSupportControlsRequestField(t *testing.T) {
	trueValue := true
	falseValue := false
	for _, fixture := range []struct {
		name   string
		compat *OpenAICompat
		want   bool
	}{
		{name: "default", want: true},
		{name: "supported", compat: &OpenAICompat{SupportsTemperature: &trueValue}, want: true},
		{name: "unsupported", compat: &OpenAICompat{SupportsTemperature: &falseValue}, want: false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			bodies := make(chan map[string]any, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/google/v1beta/models/fixture:streamGenerateContent" {
					t.Errorf("request path = %s", r.URL.Path)
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Errorf("request body decode: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				bodies <- body
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, `data: {"candidates":[{"content":{"role":"model","parts":[{"text":"answer"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":2,"totalTokenCount":3},"responseId":"fixture"}

`)
			}))
			defer server.Close()

			provider := NewGoogleProvider(GoogleConfig{
				BaseURL: server.URL + "/google/v1beta", APIKey: "fixture", Model: "fixture", ProviderID: "google",
				ModelMetadata: &Model{ID: "fixture", ProviderMeta: ProviderMetadata{ProviderID: "google", API: APIGoogleGenerativeAI, Compat: fixture.compat}},
			})
			defer provider.Close()
			stream, err := provider.Stream(context.Background(), NormalizeContext(Context{Messages: []Message{UserMessage{Content: UserText("hello"), Timestamp: 1}}}), StreamOptions{Temperature: 0.25, TemperatureSet: true, MaxRetries: new(0)})
			if err != nil {
				t.Fatal(err)
			}
			if result := stream.Result(); result == nil || result.ErrorMessage != "" {
				t.Fatalf("stream result: %+v", result)
			}
			body := <-bodies
			generation, _ := body["generationConfig"].(map[string]any)
			_, present := generation["temperature"]
			if present != fixture.want {
				t.Fatalf("temperature present = %v, want %v; body %+v", present, fixture.want, body)
			}
			if present && generation["temperature"] != 0.25 {
				t.Fatalf("temperature = %v, want 0.25", generation["temperature"])
			}
		})
	}
}
