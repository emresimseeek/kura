package program

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestParseClaudeModels(t *testing.T) {
	raw := json.RawMessage(`[
		{"value":"default","resolvedModel":"claude-opus-5-6","displayName":"Default (recommended)","supportedEffortLevels":["low","medium","high","xhigh","max"]},
		{"value":"opus","resolvedModel":"claude-opus-5-6","displayName":"Opus 5.6","supportedEffortLevels":["low","medium","high","xhigh","max"]},
		{"value":"claude-haiku-4-5-20251001","resolvedModel":"claude-haiku-4-5-20251001","displayName":"Haiku 4.5"}
	]`)
	got := parseClaudeModels(raw)
	if len(got) != 2 {
		t.Fatalf("expected 2 models, got %+v", got)
	}
	if got[0].ID != "opus" || got[0].Label != "Opus 5.6" || !got[0].Default || !slices.Equal(got[0].Efforts, []string{"low", "medium", "high", "xhigh", "max"}) {
		t.Fatalf("unexpected first model: %+v", got[0])
	}
	if got[1].ID != "claude-haiku-4-5-20251001" || got[1].Default || len(got[1].Efforts) != 0 {
		t.Fatalf("unexpected second model: %+v", got[1])
	}

	// Unmatched default resolvedModel is synthesized at the front.
	unmatched := json.RawMessage(`[
		{"value":"default","resolvedModel":"claude-fable-5-2","supportedEffortLevels":["high","max"]},
		{"value":"sonnet","resolvedModel":"claude-sonnet-5-6","displayName":"Sonnet 5.6"}
	]`)
	got = parseClaudeModels(unmatched)
	if len(got) != 2 || got[0].ID != "claude-fable-5-2" || !got[0].Default {
		t.Fatalf("expected synthesized default first, got %+v", got)
	}

	if parseClaudeModels(json.RawMessage(`[]`)) != nil {
		t.Fatalf("expected nil for empty claude models")
	}
	if parseClaudeModels(json.RawMessage(`{broken`)) != nil {
		t.Fatalf("expected nil for broken claude models")
	}
}

func TestParseCodexModels(t *testing.T) {
	items := []codexModelItem{
		{ID: "hidden-1", Model: "hidden-1", DisplayName: "Hidden", Hidden: true},
		{
			ID: "gpt-6.3-astra", Model: "gpt-6.3-astra", DisplayName: "GPT-6.3-Astra", IsDefault: true,
			SupportedReasoningEfforts: []struct {
				ReasoningEffort string `json:"reasoningEffort"`
			}{{ReasoningEffort: "low"}, {ReasoningEffort: "HIGH"}, {ReasoningEffort: "max"}},
		},
		{ID: "fallback-id", DisplayName: "Fallback"},
	}
	got := parseCodexModels(items)
	if len(got) != 2 {
		t.Fatalf("expected 2 visible models, got %+v", got)
	}
	if got[0].ID != "gpt-6.3-astra" || !got[0].Default || !slices.Equal(got[0].Efforts, []string{"low", "high", "max"}) {
		t.Fatalf("unexpected first codex model: %+v", got[0])
	}
	if got[1].ID != "fallback-id" || got[1].Label != "Fallback" {
		t.Fatalf("unexpected second codex model: %+v", got[1])
	}
	if parseCodexModels(nil) != nil {
		t.Fatalf("expected nil for empty codex models")
	}
}

func TestParseAgyAndOpenCodeModels(t *testing.T) {
	agyOut := "Fetching available models...\n---\ngemini-4-argon-high   Gemini 4 Argon (High)\ngemini-neon\tGemini Neon\nError: partial\n"
	agy := parseAgyModels(agyOut)
	if len(agy) != 2 || agy[0].ID != "gemini-4-argon-high" || agy[0].Label != "Gemini 4 Argon (High)" || agy[1].ID != "gemini-neon" {
		t.Fatalf("unexpected agy models: %+v", agy)
	}
	if parseAgyModels("   \nFetching available models...\n") != nil {
		t.Fatalf("expected nil for empty/banner agy output")
	}

	ocOut := "opencode/deepseek-v4.1-flash-free\nINFO starting\nnot-a-model\n/bad\nbad/\nanthropic/claude-sonnet-5\n"
	oc := parseOpenCodeModels(ocOut)
	if len(oc) != 2 || oc[0].ID != "opencode/deepseek-v4.1-flash-free" || oc[1].ID != "anthropic/claude-sonnet-5" {
		t.Fatalf("unexpected opencode models: %+v", oc)
	}
	if parseOpenCodeModels("error: broken\n") != nil {
		t.Fatalf("expected nil for broken opencode output")
	}
}

func TestCleanModelsBoundsAndControlChars(t *testing.T) {
	in := make([]Model, 0, maxModels+15)
	in = append(in,
		Model{ID: strings.Repeat("a", maxModelIDBytes+1), Label: "too long id"},
		Model{ID: "bad id", Label: "space in id"},
		Model{ID: "ok\x00\u202e-1", Label: "One\n\t\x07\u202e" + strings.Repeat("L", 150), Efforts: []string{"LOW", "low", "bad eff", strings.Repeat("e", 50)}},
		Model{ID: "ok-1", Label: "duplicate", Default: true},
	)
	for i := range maxModels + 10 {
		in = append(in, Model{ID: fmt.Sprintf("m-%d", i)})
	}
	got := cleanModels(in)
	if len(got) != maxModels {
		t.Fatalf("expected cap %d, got %d", maxModels, len(got))
	}
	if got[0].ID != "ok-1" || !got[0].Default {
		t.Fatalf("expected control chars stripped and duplicate default preserved: %+v", got[0])
	}
	if len(got[0].Label) > maxModelLabelBytes || strings.ContainsAny(got[0].Label, "\n\t\x07\u202e") {
		t.Fatalf("label was not cleaned/truncated: %q", got[0].Label)
	}
	if !slices.Equal(got[0].Efforts, []string{"low"}) {
		t.Fatalf("unexpected cleaned efforts: %+v", got[0].Efforts)
	}
}

func TestCheckProgramsModelModes(t *testing.T) {
	if !platformSupported {
		t.Skip("platform unsupported")
	}
	withoutWallIfUnavailable(t)
	ctx := WithWallProbe(context.Background(), okTestSandboxProbe())

	cases := []struct {
		name string
		prog func(mode string) Program
		want int
	}{
		{"claude", func(mode string) Program {
			return &ClaudeCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=claude-ok", "KURA_TEST_MODELS_MODE=" + mode}}
		}, 2},
		{"codex", func(mode string) Program {
			return &CodexCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=codex-ok", "KURA_TEST_MODELS_MODE=" + mode}}
		}, 2},
		{"agy", func(mode string) Program {
			return &AntigravityCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=agy-ok", "KURA_TEST_MODELS_MODE=" + mode}}
		}, 2},
		{"opencode", func(mode string) Program {
			return &OpenCodeCLI{Binary: os.Args[0], extraEnv: []string{"KURA_TEST_FAKE_PROGRAM=opencode-ok", "KURA_TEST_MODELS_MODE=" + mode}}
		}, 2},
	}

	for _, tc := range cases {
		for _, mode := range []string{"good", "empty", "broken"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				st, err := tc.prog(mode).Check(ctx)
				if err != nil {
					t.Fatalf("Check(%s/%s): %v", tc.name, mode, err)
				}
				if !st.SignedIn {
					t.Fatalf("model list mode %q must never mark program signed out: %+v", mode, st)
				}
				if mode == "good" && len(st.Models) != tc.want {
					t.Fatalf("expected %d models, got %+v", tc.want, st.Models)
				}
				if mode != "good" && len(st.Models) != 0 {
					t.Fatalf("expected no models for mode %q, got %+v", mode, st.Models)
				}
			})
		}
	}
}
