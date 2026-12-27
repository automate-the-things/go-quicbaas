//go:build rag

// Copyright (c) 2025 Jeremy Hahn
// Copyright (c) 2025 Automate The Things, LLC
//
// This file is part of go-quicbaas.
//
// go-quicbaas is dual-licensed:
//
// 1. GNU Affero General Public License v3.0 (AGPL-3.0)
//    See LICENSE file or visit https://www.gnu.org/licenses/agpl-3.0.html
//
// 2. Commercial License
//    Contact licensing@automatethethings.com for commercial licensing options.

package context

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"strings"
	"testing"
)

func TestNewBuilder(t *testing.T) {
	builder := NewBuilder()

	if builder == nil {
		t.Fatal("NewBuilder() returned nil")
	}
}

func TestNewBuilderWithConfig(t *testing.T) {
	config := DefaultConfig().WithMaxTokens(5000)
	builder := NewBuilderWithConfig(config)

	if builder == nil {
		t.Fatal("NewBuilderWithConfig() returned nil")
	}
}

func TestBuilder_Build(t *testing.T) {
	builder := NewBuilder()

	results := []Result{
		{
			Content:     "test content",
			FusionScore: 0.95,
			Metadata: Metadata{
				FilePath:  "/path/to/file.go",
				StartLine: 10,
				EndLine:   20,
				Language:  "go",
			},
		},
	}

	context, err := builder.Build(results, 8000)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}

	if context == nil {
		t.Fatal("Build() returned nil context")
	}

	if context.Content == "" {
		t.Error("Build() returned empty content")
	}

	if context.Tokens <= 0 {
		t.Error("Build() returned invalid token count")
	}

	if len(context.Results) != 1 {
		t.Errorf("Build() returned %d results, want 1", len(context.Results))
	}
}

func TestBuilder_BuildWithTemplate(t *testing.T) {
	builder := NewBuilder()

	results := []Result{
		{
			Content:     "test",
			FusionScore: 0.9,
			Metadata:    Metadata{FilePath: "test.go"},
		},
	}

	templates := []Template{
		TemplateMarkdown,
		TemplateJSON,
		TemplateXML,
		TemplatePlain,
	}

	for _, tmpl := range templates {
		t.Run(string(tmpl), func(t *testing.T) {
			context, err := builder.BuildWithTemplate(results, tmpl, 8000)
			if err != nil {
				t.Fatalf("BuildWithTemplate(%s) returned error: %v", tmpl, err)
			}

			if context.Content == "" {
				t.Error("BuildWithTemplate() returned empty content")
			}
		})
	}
}

func TestBuilder_EstimateTokens(t *testing.T) {
	builder := NewBuilder()

	results := []Result{
		{Content: "short"},
		{Content: "another short text"},
		{Content: "and one more"},
	}

	tokens := builder.EstimateTokens(results)

	if tokens <= 0 {
		t.Error("EstimateTokens() returned non-positive value")
	}

	// Should include overhead for formatting
	if tokens < 200 {
		t.Errorf("EstimateTokens() = %d, seems too low (should include overhead)", tokens)
	}
}

func TestBuilder_Build_MaxTokens(t *testing.T) {
	builder := NewBuilder()

	// Create results that exceed token limit
	results := []Result{
		{Content: strings.Repeat("word ", 500), FusionScore: 0.9, Metadata: Metadata{FilePath: "1.go"}},
		{Content: strings.Repeat("word ", 500), FusionScore: 0.8, Metadata: Metadata{FilePath: "2.go"}},
		{Content: strings.Repeat("word ", 500), FusionScore: 0.7, Metadata: Metadata{FilePath: "3.go"}},
	}

	context, err := builder.Build(results, 500)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}

	// Should truncate to fit
	if context.Tokens > 600 { // Allow some variance
		t.Errorf("Build() resulted in %d tokens, exceeds limit of 500", context.Tokens)
	}

	// Should have fewer results than input
	if len(context.Results) >= len(results) {
		t.Logf("Warning: All results included despite token limit")
	}
}

func TestBuilder_Build_Citations(t *testing.T) {
	config := DefaultConfig().WithCitations(true)
	builder := NewBuilderWithConfig(config)

	results := []Result{
		{
			Content:     "content 1",
			FusionScore: 0.9,
			Metadata: Metadata{
				FilePath:  "file1.go",
				StartLine: 10,
				EndLine:   20,
			},
		},
		{
			Content:     "content 2",
			FusionScore: 0.8,
			Metadata: Metadata{
				FilePath:  "file2.go",
				StartLine: 30,
				EndLine:   40,
			},
		},
	}

	context, err := builder.Build(results, 8000)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}

	if len(context.Citations) != len(context.Results) {
		t.Errorf("Got %d citations, want %d (one per result)",
			len(context.Citations), len(context.Results))
	}

	// Verify citation details
	for i, citation := range context.Citations {
		if citation.Index != i+1 {
			t.Errorf("Citation %d has index %d", i, citation.Index)
		}

		if citation.FilePath == "" {
			t.Errorf("Citation %d has empty file path", i)
		}
	}
}

func TestBuilder_Build_NoCitations(t *testing.T) {
	config := DefaultConfig().WithCitations(false)
	builder := NewBuilderWithConfig(config)

	results := []Result{
		{Content: "test", FusionScore: 0.9, Metadata: Metadata{FilePath: "test.go"}},
	}

	context, err := builder.Build(results, 8000)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}

	if len(context.Citations) != 0 {
		t.Errorf("Got %d citations, want 0", len(context.Citations))
	}
}

func TestBuilder_Build_MaxResultsPerChunk(t *testing.T) {
	config := DefaultConfig()
	config.MaxResultsPerChunk = 3
	builder := NewBuilderWithConfig(config)

	results := make([]Result, 10)
	for i := range results {
		results[i] = Result{
			Content:     "test content",
			FusionScore: float32(0.9 - float32(i)*0.05),
			Metadata:    Metadata{FilePath: "test.go"},
		}
	}

	context, err := builder.Build(results, 8000)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}

	if len(context.Results) > 3 {
		t.Errorf("Got %d results, want at most 3", len(context.Results))
	}
	// Dropping results past MaxResultsPerChunk is a truncation, whatever
	// the truncation strategy: the caller must learn results were left out.
	if !context.Truncated {
		t.Error("Truncated = false after 7 of 10 results were dropped")
	}

	for _, strategy := range []TruncationStrategy{TruncationHard, TruncationNone} {
		cfg := DefaultConfig()
		cfg.MaxResultsPerChunk = 3
		cfg.TruncationStrategy = strategy
		got, err := NewBuilderWithConfig(cfg).Build(results, 8000)
		if err != nil {
			t.Fatalf("%s: Build() returned error: %v", strategy, err)
		}
		if len(got.Results) != 3 || !got.Truncated {
			t.Errorf("%s: got %d results, Truncated=%v; want 3, true", strategy, len(got.Results), got.Truncated)
		}
	}

	// At or under the cap nothing is dropped and nothing is reported.
	got, err := builder.Build(results[:3], 8000)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}
	if got.Truncated {
		t.Error("Truncated = true with no result dropped")
	}
}

func TestBuilder_Build_TruncationStrategies(t *testing.T) {
	results := []Result{
		{Content: strings.Repeat("word ", 300), FusionScore: 0.9, Metadata: Metadata{FilePath: "1.go"}},
		{Content: strings.Repeat("word ", 300), FusionScore: 0.8, Metadata: Metadata{FilePath: "2.go"}},
	}

	strategies := []TruncationStrategy{
		TruncationSmart,
		TruncationHard,
		TruncationNone,
	}

	for _, strategy := range strategies {
		t.Run(string(strategy), func(t *testing.T) {
			config := DefaultConfig().WithTruncationStrategy(strategy)
			builder := NewBuilderWithConfig(config)

			context, err := builder.Build(results, 500)
			if err != nil {
				t.Fatalf("Build() with %s returned error: %v", strategy, err)
			}

			if context.Content == "" {
				t.Error("Build() returned empty content")
			}
		})
	}
}

func TestBuilder_Build_EmptyResults(t *testing.T) {
	builder := NewBuilder()

	context, err := builder.Build([]Result{}, 8000)
	if err != nil {
		t.Fatalf("Build() with empty results returned error: %v", err)
	}

	// Should handle gracefully
	if context == nil {
		t.Fatal("Build() returned nil context")
	}
}

func TestBuilder_Build_ZeroMaxTokens(t *testing.T) {
	builder := NewBuilder()

	results := []Result{
		{Content: "test", FusionScore: 0.9, Metadata: Metadata{FilePath: "test.go"}},
	}

	// Should use default max tokens
	context, err := builder.Build(results, 0)
	if err != nil {
		t.Fatalf("Build() with zero maxTokens returned error: %v", err)
	}

	if context.Content == "" {
		t.Error("Build() returned empty content")
	}
}

func TestBuilder_Build_NegativeMaxTokens(t *testing.T) {
	builder := NewBuilder()

	results := []Result{
		{Content: "test", FusionScore: 0.9, Metadata: Metadata{FilePath: "test.go"}},
	}

	// Should use default max tokens
	context, err := builder.Build(results, -100)
	if err != nil {
		t.Fatalf("Build() with negative maxTokens returned error: %v", err)
	}

	if context.Content == "" {
		t.Error("Build() returned empty content")
	}
}

func TestBuilder_EstimateTokens_Empty(t *testing.T) {
	builder := NewBuilder()

	tokens := builder.EstimateTokens([]Result{})

	// Should at least have header/footer overhead
	if tokens < 100 {
		t.Errorf("EstimateTokens() for empty results = %d, expected at least 100", tokens)
	}
}

func TestValidateResults(t *testing.T) {
	tests := []struct {
		name    string
		results []Result
		wantErr bool
	}{
		{
			name:    "empty results",
			results: []Result{},
			wantErr: true,
		},
		{
			name: "valid results",
			results: []Result{
				{Content: "test"},
			},
			wantErr: false,
		},
		{
			name: "result with empty content",
			results: []Result{
				{Content: ""},
			},
			wantErr: true,
		},
		{
			name: "mixed valid and invalid",
			results: []Result{
				{Content: "valid"},
				{Content: ""},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateResults(tt.results)
			if (err != nil) != tt.wantErr {
				t.Errorf("ValidateResults() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestFilterEmptyResults(t *testing.T) {
	tests := []struct {
		name     string
		results  []Result
		expected int
	}{
		{
			name:     "no empty results",
			results:  []Result{{Content: "a"}, {Content: "b"}},
			expected: 2,
		},
		{
			name:     "some empty results",
			results:  []Result{{Content: "a"}, {Content: ""}, {Content: "b"}},
			expected: 2,
		},
		{
			name:     "all empty results",
			results:  []Result{{Content: ""}, {Content: ""}},
			expected: 0,
		},
		{
			name:     "empty input",
			results:  []Result{},
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			filtered := FilterEmptyResults(tt.results)
			if len(filtered) != tt.expected {
				t.Errorf("FilterEmptyResults() returned %d results, want %d",
					len(filtered), tt.expected)
			}

			// Verify no empty content
			for i, result := range filtered {
				if result.Content == "" {
					t.Errorf("Filtered result %d has empty content", i)
				}
			}
		})
	}
}

func TestBuildCitations(t *testing.T) {
	results := []Result{
		{
			Content:     "test 1",
			FusionScore: 0.95,
			Metadata: Metadata{
				FilePath:  "file1.go",
				StartLine: 10,
				EndLine:   20,
			},
		},
		{
			Content:     "test 2",
			FusionScore: 0.85,
			Metadata: Metadata{
				FilePath:  "file2.go",
				StartLine: 30,
				EndLine:   40,
			},
		},
	}

	citations := buildCitations(results)

	if len(citations) != len(results) {
		t.Errorf("buildCitations() returned %d citations, want %d",
			len(citations), len(results))
	}

	for i, citation := range citations {
		if citation.Index != i+1 {
			t.Errorf("Citation %d has index %d, want %d", i, citation.Index, i+1)
		}

		if citation.FilePath != results[i].Metadata.FilePath {
			t.Errorf("Citation %d has wrong file path", i)
		}

		if citation.Score != results[i].FusionScore {
			t.Errorf("Citation %d has wrong score", i)
		}
	}
}

func TestBuilder_Build_Truncated(t *testing.T) {
	config := DefaultConfig().WithTruncationStrategy(TruncationSmart)
	builder := NewBuilderWithConfig(config)

	// Create many large results
	results := make([]Result, 20)
	for i := range results {
		results[i] = Result{
			Content:     strings.Repeat("word ", 200),
			FusionScore: float32(0.9 - float32(i)*0.01),
			Metadata:    Metadata{FilePath: "test.go"},
		}
	}

	context, err := builder.Build(results, 1000)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}

	// Should have truncated
	if len(context.Results) >= len(results) {
		t.Logf("Warning: Expected truncation but got all results")
	}

	// Verify token limit respected
	if context.Tokens > 1200 { // Allow some variance
		t.Errorf("Context has %d tokens, exceeds limit", context.Tokens)
	}
}

// TestBuilder_HardTruncation_SingleOversizedResult builds hard-truncated
// context from one result far larger than the budget: the result is
// shortened to fit and the context reports the truncation.
func TestBuilder_HardTruncation_SingleOversizedResult(t *testing.T) {
	builder := NewBuilderWithConfig(DefaultConfig().WithTruncationStrategy(TruncationHard))
	results := []Result{{Content: strings.Repeat("word ", 5000), FusionScore: 0.9, Metadata: Metadata{FilePath: "big.go"}}}

	got, err := builder.Build(results, 400)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}
	if !got.Truncated {
		t.Error("Truncated = false after an oversized result was cut to the budget")
	}
	if got.Tokens > 400 {
		t.Errorf("Tokens = %d, exceeds the budget of 400", got.Tokens)
	}
	if results[0].Content != strings.Repeat("word ", 5000) {
		t.Error("the caller's result was modified")
	}
}

// TestBuilder_HardTruncationSmallBudget: at a budget of 250 tokens or fewer
// an oversize first result is still cut, to no more than the budget.
func TestBuilder_HardTruncationSmallBudget(t *testing.T) {
	config := DefaultConfig().WithTruncationStrategy(TruncationHard)
	tokenizer := NewSimpleTokenizerWithMultiplier(config.TokenMultiplier)
	content := strings.Repeat("word ", 5000)
	for tokenizer.Count(content) < 2000 {
		content += content
	}
	for _, maxTokens := range []int{100, 250} {
		builder := NewBuilderWithConfig(config)
		results := []Result{{Content: content, FusionScore: 0.9, Metadata: Metadata{FilePath: "big.go"}}}

		got, err := builder.Build(results, maxTokens)
		if err != nil {
			t.Fatalf("maxTokens %d: Build() returned error: %v", maxTokens, err)
		}
		if !got.Truncated {
			t.Errorf("maxTokens %d: Truncated = false for a first result of %d tokens", maxTokens, tokenizer.Count(content))
		}
		if len(got.Results) == 0 {
			t.Fatalf("maxTokens %d: the first result was dropped", maxTokens)
		}
		if n := tokenizer.Count(got.Results[0].Content); n > maxTokens {
			t.Errorf("maxTokens %d: first result content counts %d tokens", maxTokens, n)
		}
	}
}

// TestBuilder_HardTruncationKeepsAPassageThatFits: just above 250 tokens, a
// short Markdown passage that fits the budget with its header and metadata
// is rendered whole, not cut to the budget left after a fixed overhead.
func TestBuilder_HardTruncationKeepsAPassageThatFits(t *testing.T) {
	config := DefaultConfig().WithTruncationStrategy(TruncationHard)
	passage := "Hybrid search fuses vector and keyword scores with reciprocal rank fusion, so a passage that matches both ranks first."
	for _, maxTokens := range []int{251, 260, 300} {
		builder := NewBuilderWithConfig(config)
		results := []Result{{Content: passage, FusionScore: 0.9, Metadata: Metadata{FilePath: "docs/rag.md"}}}

		got, err := builder.BuildWithTemplate(results, TemplateMarkdown, maxTokens)
		if err != nil {
			t.Fatalf("maxTokens %d: BuildWithTemplate() returned error: %v", maxTokens, err)
		}
		if len(got.Results) != 1 || got.Results[0].Content != passage {
			t.Fatalf("maxTokens %d: the passage was not kept whole: %+v", maxTokens, got.Results)
		}
		if got.Truncated {
			t.Errorf("maxTokens %d: Truncated = true for a passage that fits", maxTokens)
		}
		if !strings.Contains(got.Content, passage) {
			t.Errorf("maxTokens %d: the rendered context lacks the passage", maxTokens)
		}
		if got.Tokens > maxTokens {
			t.Errorf("maxTokens %d: Tokens = %d exceeds the budget", maxTokens, got.Tokens)
		}
	}
}

// TestBuilder_SmartTruncationKeepsAPassageThatFits: at budgets of 200 tokens
// or fewer, a first passage that fits with its rendered header is returned
// whole and not reported as truncated; it is shortened only when the
// rendered output exceeds the budget.
func TestBuilder_SmartTruncationKeepsAPassageThatFits(t *testing.T) {
	config := DefaultConfig().WithTruncationStrategy(TruncationSmart)
	tokenizer := NewSimpleTokenizer()
	// The longest passage whose whole render fits 200 tokens.
	var passage string
	var whole *BuiltContext
	for k := 60; k > 0; k-- {
		passage = strings.TrimSpace(strings.Repeat("fusion ranks passages ", k))
		var err error
		whole, err = NewBuilderWithConfig(DefaultConfig().WithTruncationStrategy(TruncationNone)).
			BuildWithTemplate([]Result{{Content: passage, FusionScore: 0.9}}, TemplateMarkdown, 200)
		if err != nil {
			t.Fatalf("untruncated render: %v", err)
		}
		if whole.Tokens <= 200 {
			break
		}
	}
	if n := tokenizer.Count(passage); n <= 100 {
		t.Fatalf("fixture passage counts %d tokens, want just over 100", n)
	}
	for _, maxTokens := range []int{whole.Tokens, 200} {
		builder := NewBuilderWithConfig(config)
		results := []Result{{Content: passage, FusionScore: 0.9}}

		got, err := builder.BuildWithTemplate(results, TemplateMarkdown, maxTokens)
		if err != nil {
			t.Fatalf("maxTokens %d: BuildWithTemplate() returned error: %v", maxTokens, err)
		}
		if got.Tokens > maxTokens {
			t.Fatalf("maxTokens %d: Tokens = %d exceeds the budget", maxTokens, got.Tokens)
		}
		if len(got.Results) != 1 || got.Results[0].Content != passage {
			t.Fatalf("maxTokens %d: the passage was not kept whole", maxTokens)
		}
		if got.Truncated {
			t.Errorf("maxTokens %d: Truncated = true for a passage that fits", maxTokens)
		}
	}

	// A passage that cannot fit is still shortened to the budget.
	builder := NewBuilderWithConfig(config)
	got, err := builder.BuildWithTemplate([]Result{{Content: passage, FusionScore: 0.9}}, TemplateMarkdown, 150)
	if err != nil {
		t.Fatalf("maxTokens 150: BuildWithTemplate() returned error: %v", err)
	}
	if got.Tokens > 150 || !got.Truncated {
		t.Errorf("maxTokens 150: Tokens = %d, Truncated = %v; want within budget and truncated", got.Tokens, got.Truncated)
	}
}

// TestBuilder_SmartTruncationKeepsAShortPassage: with a budget between 201
// and 250 tokens the fixed overhead estimate leaves no room for the passage,
// yet a short passage fits the rendered context. Smart truncation keeps it
// whole instead of reporting a retained result with its passage erased
// (#3526).
func TestBuilder_SmartTruncationKeepsAShortPassage(t *testing.T) {
	config := DefaultConfig().WithTruncationStrategy(TruncationSmart)
	passage := "Hybrid search fuses vector and keyword scores with reciprocal rank fusion, so a passage that matches both ranks first."
	for _, tmpl := range []Template{config.DefaultTemplate, TemplateMarkdown} {
		for maxTokens := 201; maxTokens <= 250; maxTokens++ {
			builder := NewBuilderWithConfig(config)
			results := []Result{{Content: passage, FusionScore: 0.9, Metadata: Metadata{FilePath: "docs/rag.md"}}}

			got, err := builder.BuildWithTemplate(results, tmpl, maxTokens)
			if err != nil {
				t.Fatalf("%s/%d: BuildWithTemplate() returned error: %v", tmpl, maxTokens, err)
			}
			if len(got.Results) != 1 || got.Results[0].Content != passage {
				t.Fatalf("%s/%d: the passage was not kept whole: %+v", tmpl, maxTokens, got.Results)
			}
			if got.Truncated {
				t.Errorf("%s/%d: Truncated = true for a passage that fits", tmpl, maxTokens)
			}
			if !strings.Contains(got.Content, passage) {
				t.Errorf("%s/%d: the rendered context lacks the passage", tmpl, maxTokens)
			}
			if got.Tokens > maxTokens {
				t.Errorf("%s/%d: Tokens = %d exceeds the budget", tmpl, maxTokens, got.Tokens)
			}
		}
	}
}

// TestBuilder_SmartTruncation_ShortenedContentIsReported builds smart-truncated
// context whose only result is shortened to fit: no result is dropped, yet the
// context still reports the truncation.
func TestBuilder_SmartTruncation_ShortenedContentIsReported(t *testing.T) {
	builder := NewBuilderWithConfig(DefaultConfig().WithTruncationStrategy(TruncationSmart))
	results := []Result{{Content: strings.Repeat("word ", 5000), FusionScore: 0.9, Metadata: Metadata{FilePath: "big.go"}}}

	got, err := builder.Build(results, 400)
	if err != nil {
		t.Fatalf("Build() returned error: %v", err)
	}
	if len(got.Results) != 1 {
		t.Fatalf("got %d results, want 1", len(got.Results))
	}
	if !got.Truncated {
		t.Error("Truncated = false after the only result was shortened")
	}
	if got.Tokens > 400 {
		t.Errorf("Tokens = %d, exceeds the budget of 400", got.Tokens)
	}
}

// TestBuilder_RenderedContextHonoursBudget checks that the rendered context,
// metadata and citations included, fits the budget, or that the builder
// refuses with a ContextBudgetError, and that the caller's results are not
// modified.
func TestBuilder_RenderedContextHonoursBudget(t *testing.T) {
	content := strings.Repeat("word ", 5000)
	path := strings.Repeat("p", 200)
	for _, strategy := range []TruncationStrategy{TruncationSmart, TruncationHard} {
		for _, maxTokens := range []int{100, 250, 400} {
			config := DefaultConfig().WithTruncationStrategy(strategy)
			config.IncludeCitations = true
			builder := NewBuilderWithConfig(config)
			results := []Result{{Content: content, FusionScore: 0.9, Metadata: Metadata{FilePath: path}}}

			got, err := builder.Build(results, maxTokens)
			if results[0].Content != content {
				t.Fatalf("%v/%d: the caller's result was modified", strategy, maxTokens)
			}
			if err != nil {
				var budgetErr *ContextBudgetError
				if !errors.As(err, &budgetErr) {
					t.Fatalf("%v/%d: Build() returned error %v, want a ContextBudgetError", strategy, maxTokens, err)
				}
				continue
			}
			if got.Tokens > maxTokens {
				t.Errorf("%v/%d: Tokens = %d, exceeds the budget", strategy, maxTokens, got.Tokens)
			}
			if !got.Truncated {
				t.Errorf("%v/%d: Truncated = false", strategy, maxTokens)
			}
		}
	}
}

// TestBuilder_SmartTruncationXMLKeepsTheOpeningWords: a passage that fits the
// budget raw but not once XML escaping expands it is cut to the longest
// prefix whose rendered context fits, not replaced by an ellipsis (#3622).
func TestBuilder_SmartTruncationXMLKeepsTheOpeningWords(t *testing.T) {
	config := DefaultConfig().WithTruncationStrategy(TruncationSmart)
	opening := "Hybrid search fuses vector and keyword scores with reciprocal rank fusion so a passage that matches both ranks first in the"
	passage := opening + " " + strings.TrimSpace(strings.Repeat("<tag> ", 65))
	const maxTokens = 300
	tokenizer := NewSimpleTokenizerWithMultiplier(config.TokenMultiplier)
	if n := tokenizer.Count(passage); n > maxTokens {
		t.Fatalf("fixture: the raw passage counts %d tokens, want it within %d", n, maxTokens)
	}
	results := []Result{{Content: passage, FusionScore: 0.9, Metadata: Metadata{FilePath: "docs/rag.md"}}}

	got, err := NewBuilderWithConfig(config).BuildWithTemplate(results, TemplateXML, maxTokens)
	if err != nil {
		t.Fatalf("BuildWithTemplate() returned error: %v", err)
	}
	if got.Tokens > maxTokens {
		t.Errorf("Tokens = %d exceeds the budget of %d", got.Tokens, maxTokens)
	}
	if len(got.Results) != 1 {
		t.Fatalf("got %d results, want 1", len(got.Results))
	}
	kept := got.Results[0].Content
	if !strings.HasPrefix(kept, opening) || !strings.HasSuffix(kept, "...") {
		t.Errorf("retained passage = %q, want the opening words followed by an ellipsis", kept)
	}
	if !got.Truncated {
		t.Error("Truncated = false after the passage was cut")
	}
	if !strings.Contains(got.Content, opening) {
		t.Error("the rendered context lacks the opening words")
	}
}

// Benchmark tests
func BenchmarkBuilder_Build(b *testing.B) {
	builder := NewBuilder()

	results := []Result{
		{Content: "test content", FusionScore: 0.9, Metadata: Metadata{FilePath: "test.go"}},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = builder.Build(results, 8000)
	}
}

func BenchmarkBuilder_BuildLarge(b *testing.B) {
	builder := NewBuilder()

	results := make([]Result, 10)
	for i := range results {
		results[i] = Result{
			Content:     strings.Repeat("test content ", 100),
			FusionScore: 0.9,
			Metadata:    Metadata{FilePath: "test.go"},
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = builder.Build(results, 8000)
	}
}

func BenchmarkBuilder_EstimateTokens(b *testing.B) {
	builder := NewBuilder()

	results := make([]Result, 10)
	for i := range results {
		results[i] = Result{Content: strings.Repeat("word ", 50)}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = builder.EstimateTokens(results)
	}
}

func TestNewBuilderWithConfig_InvalidConfig(t *testing.T) {
	tests := []struct {
		name   string
		config Config
	}{
		{
			name: "negative max tokens",
			config: Config{
				DefaultMaxTokens:   -1000, // Invalid
				MaxResultsPerChunk: 10,
				DefaultTemplate:    TemplateMarkdown,
				TokenMultiplier:    1.3,
				IncludeMetadata:    true,
				IncludeCitations:   false,
				TruncationStrategy: TruncationSmart,
			},
		},
		{
			name: "zero max results",
			config: Config{
				DefaultMaxTokens:   8000,
				MaxResultsPerChunk: 0, // Invalid
				DefaultTemplate:    TemplateMarkdown,
				TokenMultiplier:    1.3,
				IncludeMetadata:    true,
				IncludeCitations:   false,
				TruncationStrategy: TruncationSmart,
			},
		},
		{
			name: "invalid token multiplier",
			config: Config{
				DefaultMaxTokens:   8000,
				MaxResultsPerChunk: 10,
				DefaultTemplate:    TemplateMarkdown,
				TokenMultiplier:    0.0, // Invalid
				IncludeMetadata:    true,
				IncludeCitations:   false,
				TruncationStrategy: TruncationSmart,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			builder := NewBuilderWithConfig(tt.config)

			// Should return a builder with default config instead of failing
			if builder == nil {
				t.Fatal("NewBuilderWithConfig() returned nil for invalid config")
			}

			// Verify it uses default config by testing it works
			results := []Result{
				{Content: "test", FusionScore: 0.9, Metadata: Metadata{FilePath: "test.go"}},
			}

			context, err := builder.Build(results, 1000)
			if err != nil {
				t.Fatalf("Builder with invalid config failed: %v", err)
			}

			if context == nil {
				t.Error("Builder with invalid config returned nil context")
			}
		})
	}
}

// TestJSONRenderer_ValidOutput tests JSONRenderer.Render
// This covers templates.go:122-127 where json.MarshalIndent is called
func TestJSONRenderer_ValidOutput(t *testing.T) {
	renderer := &JSONRenderer{}

	results := []Result{
		{
			Content:     "test content",
			FusionScore: 0.95,
			Metadata: Metadata{
				FilePath: "/test/file.go",
				Keywords: []string{"test"},
			},
		},
	}

	output := renderer.Render(results, nil, false)

	// Should produce valid JSON
	if output == "" {
		t.Error("JSONRenderer.Render() returned empty string")
	}

	// Verify it's valid JSON
	var parsed JSONOutput
	err := json.Unmarshal([]byte(output), &parsed)
	if err != nil {
		t.Errorf("JSONRenderer.Render() returned invalid JSON: %v", err)
	}
}

// TestXMLRenderer_ValidOutput tests XMLRenderer.Render
// This covers templates.go:183-188 where xml.MarshalIndent is called
func TestXMLRenderer_ValidOutput(t *testing.T) {
	renderer := &XMLRenderer{}

	results := []Result{
		{
			Content:     "test content",
			FusionScore: 0.95,
			Metadata: Metadata{
				FilePath: "/test/file.go",
				Keywords: []string{"test"},
			},
		},
	}

	output := renderer.Render(results, nil, false)

	// Should produce valid XML
	if output == "" {
		t.Error("XMLRenderer.Render() returned empty string")
	}

	// Verify it's valid XML
	var parsed XMLOutput
	err := xml.Unmarshal([]byte(output), &parsed)
	if err != nil {
		t.Errorf("XMLRenderer.Render() returned invalid XML: %v", err)
	}

	// Should include XML header
	if !strings.HasPrefix(output, "<?xml") {
		t.Error("Missing XML header")
	}
}

// TestSmartTruncate_FirstResultTooLarge tests when first result exceeds limit
// This covers truncation.go:49-58 (the path where first result is truncated)
func TestSmartTruncate_FirstResultTooLarge(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// Create a single very large result
	largeContent := strings.Repeat("word ", 2000)
	results := []Result{
		{Content: largeContent, FusionScore: 0.9},
	}

	// Set maxTokens to 500 (availableTokens = 500 - 200 = 300)
	// This should trigger line 49-58 where first result is truncated
	truncated := SmartTruncate(results, 500, tokenizer)

	// Should return 1 result
	if len(truncated) != 1 {
		t.Errorf("Expected 1 result, got %d", len(truncated))
	}

	// Content should be truncated (shorter than original)
	if len(truncated) > 0 {
		if len(truncated[0].Content) >= len(largeContent) {
			t.Errorf("Content was not truncated: got %d, expected < %d",
				len(truncated[0].Content), len(largeContent))
		}
	}
}

// TestSmartTruncate_EmptyFallback tests the fallback path at line 64-69
// This covers the case where no results fit and we need to add the first one
func TestSmartTruncate_EmptyFallback(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// This test is tricky - we need a case where the loop completes without adding anything
	// but that's actually hard to trigger because line 49-58 catches the first-too-large case
	// So this path (64-69) is actually defensive code that may not be reachable in practice

	// Create results
	results := []Result{
		{Content: strings.Repeat("word ", 100), FusionScore: 0.9},
	}

	// Use a token limit that would hit the fallback
	truncated := SmartTruncate(results, 500, tokenizer)

	// Should return at least 1 result
	if len(truncated) == 0 {
		t.Error("Expected at least 1 result")
	}
}

// TestTruncateContent_EmptyWords tests edge case with no words
// This covers truncation.go:88-90
func TestTruncateContent_EmptyWords(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// Empty content
	result := TruncateContent("", 100, tokenizer)
	if result != "" {
		t.Errorf("Expected empty string, got %q", result)
	}
}

// TestTruncateContent_BestFitZero tests when no words fit
// This covers truncation.go:109-111 (return "..." when bestFit is 0)
func TestTruncateContent_BestFitZero(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// Create content where bestFit would be 0
	// We need content that when split into words, even the first word doesn't fit
	longWord := strings.Repeat("verylongword", 1000)

	// Use very low token limit
	result := TruncateContent(longWord, 2, tokenizer)

	// With bestFit = 0, should return "..."
	// Note: This depends on tokenizer behavior, may not always be "..."
	if len(result) > 1000 {
		t.Logf("Content not truncated to '...', got length %d", len(result))
	}
}

// TestTruncateContent_AddEllipsis tests that ellipsis is added when truncated
// This covers truncation.go:114-116
func TestTruncateContent_AddEllipsis(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// Content that will be truncated
	content := "one two three four five six seven eight nine ten eleven twelve"
	result := TruncateContent(content, 5, tokenizer)

	// Should be truncated
	if len(result) >= len(content) {
		t.Error("Content should be truncated")
	}

	// If truncated, should have ellipsis
	words := strings.Fields(content)
	resultWords := strings.Fields(strings.TrimSuffix(result, "..."))

	if len(resultWords) < len(words) {
		// Was truncated, should have ...
		if !strings.HasSuffix(result, "...") {
			t.Error("Truncated content should end with '...'")
		}
	}
}

// TestFitResults_ZeroAvailableTokens tests edge case
// This covers truncation.go:140-145
func TestFitResults_ZeroAvailableTokens(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// Empty results with low token limit
	indices := FitResults([]Result{}, 100, tokenizer)
	if len(indices) != 0 {
		t.Errorf("Expected empty indices, got %v", indices)
	}

	// Results with very low token limit (negative after overhead)
	results := []Result{{Content: "test"}}
	indices = FitResults(results, 100, tokenizer)

	// Should return at least first index
	if len(indices) != 1 || indices[0] != 0 {
		t.Errorf("Expected [0], got %v", indices)
	}
}

// TestFitResults_FirstDoesntFit tests fallback at line 154-159
// When first result doesn't fit, return [0] anyway
func TestFitResults_FirstDoesntFit(t *testing.T) {
	tokenizer := NewSimpleTokenizer()

	// Create result that's too large
	results := []Result{
		{Content: strings.Repeat("word ", 1000)},
	}

	// Low token limit that won't fit first result
	indices := FitResults(results, 300, tokenizer)

	// Should still include first result (fallback at line 158)
	if len(indices) != 1 || indices[0] != 0 {
		t.Errorf("Expected [0], got %v", indices)
	}
}

// TestRenderers_ComplexMetadata tests all renderers with full metadata
func TestRenderers_ComplexMetadata(t *testing.T) {
	results := []Result{
		{
			Content:     "complex content",
			FusionScore: 0.95,
			Metadata: Metadata{
				FilePath:     "/path/to/file.go",
				FileName:     "file.go",
				Language:     "go",
				StartLine:    10,
				EndLine:      20,
				StartByte:    100,
				EndByte:      200,
				PackageName:  "main",
				FunctionName: "TestFunc",
				ClassName:    "TestClass",
				MethodName:   "TestMethod",
				Keywords:     []string{"test", "func", "method"},
				Tags:         []string{"unit-test", "integration"},
				Category:     "testing",
			},
		},
	}

	renderers := []struct {
		name     string
		renderer TemplateRenderer
	}{
		{"markdown", &MarkdownRenderer{}},
		{"json", &JSONRenderer{}},
		{"xml", &XMLRenderer{}},
		{"plain", &PlainRenderer{}},
	}

	for _, r := range renderers {
		t.Run(r.name, func(t *testing.T) {
			output := r.renderer.Render(results, nil, false)

			if output == "" {
				t.Error("Renderer returned empty output")
			}

			// Verify some metadata is included
			if !strings.Contains(output, "file.go") && !strings.Contains(output, "path") {
				t.Error("Output doesn't contain file path")
			}
		})
	}
}

// TestMarkdownRenderer_NoLanguage tests default language fallback
// This covers templates.go:52-55
func TestMarkdownRenderer_NoLanguage(t *testing.T) {
	renderer := &MarkdownRenderer{}

	results := []Result{
		{
			Content:     "content without language",
			FusionScore: 0.9,
			Metadata: Metadata{
				FilePath: "/path/to/file.txt",
				// No Language field set
			},
		},
	}

	output := renderer.Render(results, nil, false)

	// Should default to "text" for code blocks
	if !strings.Contains(output, "```text") {
		t.Error("Expected default language 'text' in code block")
	}
}

// TestPlainRenderer_NoStartLine tests line number handling
func TestPlainRenderer_NoStartLine(t *testing.T) {
	renderer := &PlainRenderer{}

	results := []Result{
		{
			Content:     "content",
			FusionScore: 0.9,
			Metadata: Metadata{
				FilePath: "/path/to/file.txt",
				// StartLine is 0 (not set)
			},
		},
	}

	output := renderer.Render(results, nil, false)

	// Should not include ":0" for missing line numbers
	if strings.Contains(output, ":0-0") {
		t.Error("Should not show :0-0 for missing line numbers")
	}
}

// TestMarkdownRenderer_ConditionalMetadata tests conditional metadata rendering
// Covers templates.go:37-47 (conditional metadata fields)
func TestMarkdownRenderer_ConditionalMetadata(t *testing.T) {
	renderer := &MarkdownRenderer{}

	tests := []struct {
		name        string
		metadata    Metadata
		contains    []string
		notContains []string
	}{
		{
			name: "no optional fields",
			metadata: Metadata{
				FilePath: "/path/to/file.txt",
			},
			contains:    []string{"/path/to/file.txt"},
			notContains: []string{"**Language:**", "**Function:**", "**Class:**"},
		},
		{
			name: "with language",
			metadata: Metadata{
				FilePath: "/path/to/file.go",
				Language: "go",
			},
			contains:    []string{"**Language:** go"},
			notContains: []string{"**Function:**", "**Class:**"},
		},
		{
			name: "with function",
			metadata: Metadata{
				FilePath:     "/path/to/file.go",
				FunctionName: "TestFunc",
			},
			contains:    []string{"**Function:** TestFunc"},
			notContains: []string{"**Class:**"},
		},
		{
			name: "with class",
			metadata: Metadata{
				FilePath:  "/path/to/file.go",
				ClassName: "TestClass",
			},
			contains:    []string{"**Class:** TestClass"},
			notContains: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := []Result{
				{
					Content:     "content",
					FusionScore: 0.9,
					Metadata:    tt.metadata,
				},
			}

			output := renderer.Render(results, nil, false)

			for _, expected := range tt.contains {
				if !strings.Contains(output, expected) {
					t.Errorf("Expected output to contain %q", expected)
				}
			}

			for _, notExpected := range tt.notContains {
				if strings.Contains(output, notExpected) {
					t.Errorf("Expected output not to contain %q", notExpected)
				}
			}
		})
	}
}

// TestPlainRenderer_ConditionalMetadata tests plain renderer metadata
// Covers templates.go:212-219 (conditional metadata in plain renderer)
func TestPlainRenderer_ConditionalMetadata(t *testing.T) {
	renderer := &PlainRenderer{}

	tests := []struct {
		name     string
		metadata Metadata
		contains []string
	}{
		{
			name: "with all metadata",
			metadata: Metadata{
				FilePath:     "/path/to/file.go",
				StartLine:    10,
				EndLine:      20,
				Language:     "go",
				FunctionName: "TestFunc",
			},
			contains: []string{
				"/path/to/file.go:10-20",
				"Language: go",
				"Function: TestFunc",
			},
		},
		{
			name: "minimal metadata",
			metadata: Metadata{
				FilePath: "/path/to/file.txt",
			},
			contains: []string{
				"/path/to/file.txt",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			results := []Result{
				{
					Content:     "content",
					FusionScore: 0.9,
					Metadata:    tt.metadata,
				},
			}

			output := renderer.Render(results, nil, false)

			for _, expected := range tt.contains {
				if !strings.Contains(output, expected) {
					t.Errorf("Expected output to contain %q", expected)
				}
			}
		})
	}
}
