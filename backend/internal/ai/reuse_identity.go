package ai

import (
	"context"
	"encoding/json"
)

// Pin routing before cache lookup so a platform model/policy change cannot
// silently reuse a different generator's output. No credentials enter the key.
func (s *Summarizer) ForDefaultReuse(ctx context.Context, content string) (*Summarizer, string, error) {
	s = s.forArticle(ctx, content)
	if err := s.effectiveRoutingErr(); err != nil {
		return nil, "", err
	}
	baseURL, modelName, protocol := s.effectiveIdentity()
	b, _ := json.Marshal([]any{SummaryPolicyVersion, SummaryPromptVersion, systemGuardrail, baseURL, modelName, protocol, s.defaultSummaryReasoning})
	return s, summaryHash(string(b)), nil
}

// ForDefaultClassificationReuse pins small-model routing before shared
// classification cache lookup so platform routing or prompt-bound changes
// invalidate reuse. No credentials enter the key.
func (s *Summarizer) ForDefaultClassificationReuse(ctx context.Context) (*Summarizer, string, error) {
	s = s.forClassification(ctx)
	if err := s.effectiveRoutingErr(); err != nil {
		return nil, "", err
	}
	baseURL, modelName, protocol := s.effectiveIdentity()
	b, _ := json.Marshal([]any{classificationSystemGuardrail, maxClassificationContentRunes, baseURL, modelName, protocol, s.defaultSummaryReasoning})
	return s, summaryHash(string(b)), nil
}
