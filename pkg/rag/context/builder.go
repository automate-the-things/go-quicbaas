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
	"errors"
	"fmt"
	"strings"
)

// Validation errors for context building.
var (
	// ErrNoResults is returned when no results are provided to the builder.
	ErrNoResults = errors.New("no results provided")
)

// EmptyContentError is returned when a result at a specific index has empty content.
type EmptyContentError struct {
	Index int
}

// Error implements the error interface.
func (e *EmptyContentError) Error() string {
	return fmt.Sprintf("result %d has empty content", e.Index)
}

// Builder builds context from search results for LLM consumption.
type Builder interface {
	// Build creates formatted context from results. with default options
	Build(results []Result, maxTokens int) (*BuiltContext, error)

	// BuildWithTemplate creates context using a specific template.
	BuildWithTemplate(results []Result, template Template, maxTokens int) (*BuiltContext, error)

	// EstimateTokens estimates token count for results
	EstimateTokens(results []Result) int
}

// builder implements the Builder interface.
type builder struct {
	tokenizer Tokenizer
	config    Config
}

// NewBuilder creates a new context builder with default config.
func NewBuilder() Builder {
	config := DefaultConfig()
	return NewBuilderWithConfig(config)
}

// NewBuilderWithConfig creates a builder with custom config.
func NewBuilderWithConfig(config Config) Builder {
	if err := config.Validate(); err != nil {
		config = DefaultConfig()
	}

	return &builder{
		tokenizer: NewSimpleTokenizerWithMultiplier(config.TokenMultiplier),
		config:    config,
	}
}

// Build creates formatted context from results.
func (b *builder) Build(results []Result, maxTokens int) (*BuiltContext, error) {
	return b.BuildWithTemplate(results, b.config.DefaultTemplate, maxTokens)
}

// ContextBudgetError reports that the rendered context cannot fit its token
// budget even with a single result cut to an ellipsis: the formatting and
// metadata alone exceed MaxTokens.
type ContextBudgetError struct {
	MaxTokens int
	Tokens    int
}

func (e *ContextBudgetError) Error() string {
	return fmt.Sprintf("rag context: rendered context needs %d tokens, over the budget of %d", e.Tokens, e.MaxTokens)
}

// BuildWithTemplate creates context using a specific template. With the
// smart and hard strategies the rendered context fits maxTokens, or a
// *ContextBudgetError is returned.
func (b *builder) BuildWithTemplate(results []Result, template Template, maxTokens int) (*BuiltContext, error) {
	if maxTokens <= 0 {
		maxTokens = b.config.DefaultMaxTokens
	}

	// Limit results to max per chunk. Results dropped here are a
	// truncation too, whatever the strategy, so the caller learns of them.
	truncated := false
	if len(results) > b.config.MaxResultsPerChunk {
		results = results[:b.config.MaxResultsPerChunk]
		truncated = true
	}

	// Apply truncation strategy
	originalCount := len(results)

	switch b.config.TruncationStrategy {
	case TruncationSmart:
		kept := SmartTruncate(results, maxTokens, b.tokenizer)
		truncated = truncated || len(kept) < originalCount
		// SmartTruncate keeps a prefix; a kept result whose content was
		// shortened is a truncation even when none was dropped.
		for i := range kept {
			if kept[i].Content != results[i].Content {
				truncated = true
				break
			}
		}
		results = kept

	case TruncationHard:
		// Calculate how many results fit
		fitted := FitResults(results, maxTokens, b.tokenizer)
		if len(fitted) < len(results) {
			truncated = true
			// Keep only fitted results
			fitResults := make([]Result, len(fitted))
			for i, idx := range fitted {
				fitResults[i] = results[idx]
			}
			results = fitResults
		}
		// A first result whose content alone is larger than the whole
		// budget is kept, cut to the budget; the rendered-size check below
		// then trims it to what fits with its header and metadata. Content
		// that fits the budget is rendered whole first and shortened only
		// when the rendered output exceeds the budget.
		if len(results) > 0 && maxTokens > 0 && b.tokenizer.Count(results[0].Content) > maxTokens {
			if cut := TruncateContent(results[0].Content, maxTokens, b.tokenizer); cut != results[0].Content {
				results = append([]Result(nil), results...)
				results[0].Content = cut
				truncated = true
			}
		}

	case TruncationNone:
		// No truncation
	}

	// Build citations if enabled
	var citations []Citation
	if b.config.IncludeCitations {
		citations = buildCitations(results)
	}

	// Get renderer for template
	renderer := GetRenderer(template)

	// Render content
	content := renderer.Render(results, citations, truncated)

	// Count actual tokens
	actualTokens := b.tokenizer.Count(content)

	// The truncating strategies estimate the formatting overhead; the
	// rendered output is what must fit. While it does not, drop the last
	// result, or shorten the only one, and render again.
	if b.config.TruncationStrategy == TruncationSmart || b.config.TruncationStrategy == TruncationHard {
		for actualTokens > maxTokens {
			if len(results) > 1 {
				results = results[:len(results)-1]
			} else {
				if len(results) == 0 || results[0].Content == "..." {
					return nil, &ContextBudgetError{MaxTokens: maxTokens, Tokens: actualTokens}
				}
				// The rendered size is what must fit, and rendering can
				// expand the passage (XML escaping), so the prefix is
				// fitted against the rendered output, not a token target.
				cut := b.fitRendered(renderer, results[0], maxTokens)
				results = append([]Result(nil), results[0])
				results[0].Content = cut
			}
			truncated = true
			citations = nil
			if b.config.IncludeCitations {
				citations = buildCitations(results)
			}
			content = renderer.Render(results, citations, truncated)
			actualTokens = b.tokenizer.Count(content)
		}
	}

	return &BuiltContext{
		Content:   content,
		Tokens:    actualTokens,
		Results:   results,
		Truncated: truncated,
		Citations: citations,
	}, nil
}


// fitRendered returns the longest word-boundary prefix of r's passage, with
// an ellipsis, whose rendered context fits maxTokens; "..." when no prefix
// does. The prefix is always shorter than the passage, so each call shrinks
// it.
func (b *builder) fitRendered(renderer TemplateRenderer, r Result, maxTokens int) string {
	words := strings.Fields(r.Content)
	fits := func(content string) bool {
		c := r
		c.Content = content
		rs := []Result{c}
		var citations []Citation
		if b.config.IncludeCitations {
			citations = buildCitations(rs)
		}
		return b.tokenizer.Count(renderer.Render(rs, citations, true)) <= maxTokens
	}
	left, right, best := 1, len(words)-1, 0
	for left <= right {
		mid := (left + right) / 2
		if fits(strings.Join(words[:mid], " ") + "...") {
			best = mid
			left = mid + 1
		} else {
			right = mid - 1
		}
	}
	if best == 0 {
		return "..."
	}
	return strings.Join(words[:best], " ") + "..."
}

// EstimateTokens estimates token count for results.
func (b *builder) EstimateTokens(results []Result) int {
	const metadataOverhead = 50 // Tokens per result for formatting
	const headerFooter = 200    // Tokens for header and footer

	totalTokens := headerFooter

	for _, result := range results {
		contentTokens := b.tokenizer.Count(result.Content)
		totalTokens += contentTokens + metadataOverhead
	}

	return totalTokens
}

// buildCitations creates citation list from results.
func buildCitations(results []Result) []Citation {
	citations := make([]Citation, len(results))

	for i, result := range results {
		citations[i] = Citation{
			Index:     i + 1,
			FilePath:  result.Metadata.FilePath,
			StartLine: result.Metadata.StartLine,
			EndLine:   result.Metadata.EndLine,
			Score:     result.FusionScore,
		}
	}

	return citations
}

// ValidateResults checks if results are valid.
func ValidateResults(results []Result) error {
	if len(results) == 0 {
		return ErrNoResults
	}

	for i, result := range results {
		if result.Content == "" {
			return &EmptyContentError{Index: i}
		}
	}

	return nil
}

// FilterEmptyResults removes results with empty content.
func FilterEmptyResults(results []Result) []Result {
	filtered := make([]Result, 0, len(results))

	for _, result := range results {
		if result.Content != "" {
			filtered = append(filtered, result)
		}
	}

	return filtered
}
