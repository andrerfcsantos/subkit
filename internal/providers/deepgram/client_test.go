package deepgram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func requestQuery(t *testing.T, opts Options) url.Values {
	t.Helper()
	var query url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		_, _ = io.WriteString(w, `{"metadata":{},"results":{"channels":[]}}`)
	}))
	defer server.Close()

	audio := filepath.Join(t.TempDir(), "audio.flac")
	if err := os.WriteFile(audio, []byte("audio"), 0o600); err != nil {
		t.Fatal(err)
	}
	opts.Endpoint = server.URL
	opts.APIKeyEnvName = "SUBKIT_TEST_DEEPGRAM_KEY"
	t.Setenv(opts.APIKeyEnvName, "test-key")
	if _, _, err := (Client{}).TranscribeFile(context.Background(), audio, "audio/flac", opts); err != nil {
		t.Fatal(err)
	}
	return query
}

func TestRequestDefaults(t *testing.T) {
	want := url.Values{
		"model":         {"nova-3"},
		"language":      {"en-US"},
		"punctuate":     {"true"},
		"paragraphs":    {"true"},
		"smart_format":  {"true"},
		"utterances":    {"true"},
		"diarize_model": {"latest"},
	}
	if got := requestQuery(t, DefaultOptions()); !reflect.DeepEqual(got, want) {
		t.Fatalf("query = %v, want %v", got, want)
	}
}

// Deepgram rejects requests that carry both diarize and diarize_model.
func TestRequestNeverSendsDeprecatedDiarize(t *testing.T) {
	for _, tc := range []struct {
		name    string
		diarize bool
		model   string
		want    string
	}{
		{"pinned", true, "v1", "v1"},
		{"empty model", true, "", "latest"},
		{"disabled", false, "v2", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			opts.Diarize = tc.diarize
			opts.DiarizeModel = tc.model
			query := requestQuery(t, opts)
			if query.Has("diarize") {
				t.Fatalf("query has diarize: %v", query)
			}
			if got := query.Get("diarize_model"); got != tc.want {
				t.Fatalf("diarize_model = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRequestOptionalParameters(t *testing.T) {
	opts := DefaultOptions()
	opts.Language = "multi"
	opts.LanguageHints = []string{"pt", "en"}
	opts.Keyterms = []string{"Dr. Smith", "Lisbon, Portugal"}
	opts.UtteranceSplit = 1.25
	opts.FillerWords = true
	opts.Numerals = true
	opts.Measurements = true
	opts.ProfanityFilter = true
	opts.Redact = []string{"pii", "pci"}
	opts.Replace = []string{"foo:bar"}
	opts.MIPOptOut = true

	query := requestQuery(t, opts)
	for name, want := range map[string][]string{
		"language":         {"multi"},
		"language_hint":    {"pt", "en"},
		"keyterm":          {"Dr. Smith", "Lisbon, Portugal"},
		"utt_split":        {"1.25"},
		"filler_words":     {"true"},
		"numerals":         {"true"},
		"measurements":     {"true"},
		"profanity_filter": {"true"},
		"redact":           {"pii", "pci"},
		"replace":          {"foo:bar"},
		"mip_opt_out":      {"true"},
	} {
		if got := query[name]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
	}
}

func TestRequestDetectLanguageReplacesLanguage(t *testing.T) {
	opts := DefaultOptions()
	opts.DetectLanguage = true
	query := requestQuery(t, opts)
	if query.Get("detect_language") != "true" || query.Has("language") {
		t.Fatalf("query = %v", query)
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Options)
		want   string
	}{
		{"defaults", func(*Options) {}, ""},
		{"hint with multi", func(o *Options) { o.Language = "multi"; o.LanguageHints = []string{"pt"} }, ""},
		{"hint without multi", func(o *Options) { o.LanguageHints = []string{"pt"} }, "--language multi"},
		{"negative split", func(o *Options) { o.UtteranceSplit = -1 }, "negative"},
		{"split without utterances", func(o *Options) { o.UtteranceSplit = 1; o.Utterances = false }, "requires utterances"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultOptions()
			tc.change(&opts)
			err := opts.Validate()
			if tc.want == "" && err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
		})
	}
}

// Transcripts cached by earlier versions must stay reachable.
func TestOptionsJSONIsStableWhenNewOptionsAreUnset(t *testing.T) {
	opts := DefaultOptions()
	opts.Model = "general"
	opts.Diarize = false
	got, err := json.Marshal(opts.Normalized())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"provider":"deepgram","model":"general","punctuate":true,"paragraphs":true,"smart_format":true,` +
		`"language":"en-US","diarize":false,"utterances":true,"endpoint":"https://api.deepgram.com/v1/listen",` +
		`"api_key_env_name":"DEEPGRAM_API_KEY"}`
	if string(got) != want {
		t.Fatalf("options JSON = %s\nwant %s", got, want)
	}
}

func TestNormalizeMultilingualAndDiarizer(t *testing.T) {
	var resp Response
	if err := json.Unmarshal([]byte(`{
		"metadata": {"diarize_info": {"model_uuid": "id", "arch": "v2"}},
		"results": {"channels": [{"alternatives": [{"transcript": "olá", "languages": ["pt", "en"]}]}]}
	}`), &resp); err != nil {
		t.Fatal(err)
	}
	got := Normalize(resp, DefaultOptions())
	if got.DetectedLanguage != "pt" {
		t.Fatalf("detected language = %q", got.DetectedLanguage)
	}
	info, ok := got.Metadata["diarize_info"].(*DiarizeInfo)
	if !ok || info.Arch != "v2" {
		t.Fatalf("diarize_info = %#v", got.Metadata["diarize_info"])
	}
}
