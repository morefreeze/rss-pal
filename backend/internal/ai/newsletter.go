package ai

import (
	"context"
	"errors"
)

func (s *Summarizer) NewsletterJSON(ctx context.Context, prompt string, small bool) (string, error) {
	if s == nil {
		return "", errors.New("平台 AI 未配置")
	}
	if small {
		s = s.forClassification(ctx)
	} else {
		s = s.forArticle(ctx, prompt)
	}
	if s.effectiveRoutingErr() != nil || (!s.adaptionActive() && !s.hasNonAdaptionChannel()) {
		return "", errors.New("平台 AI 未配置或路由不可用")
	}
	v, e := s.callJSON(ctx, prompt, 2048)
	if e != nil {
		return "", errors.New("平台 AI 请求失败")
	}
	return v, nil
}
