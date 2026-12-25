// Package visionmem is visionImagePolicy.ts's ImageRejectionMemory for the
// turns Go runs without Node (G282): the models whose endpoint refused image
// input this session, whatever their capabilities (or a user override)
// claim. A Node-held turn reads Node's own memory; Go's prepare reads this
// one too, so a refusal either side saw keeps the images back.
//
// A refusal that only rests on a status (a 400 on images sent on trust to a
// model no catalog vouches for) is a suspicion, not proof: the image-free
// retry settles it. Editing a model's options forgets its refusal.
package visionmem

import (
	"sync"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Memory is ImageRejectionMemory. The zero value is ready.
type Memory struct {
	mu        sync.Mutex
	rejecting map[string]bool
	suspected map[string]bool
}

// Default is server.ts's imageRejectingModels.
var Default = &Memory{}

func (m *Memory) init() {
	if m.rejecting == nil {
		m.rejecting = map[string]bool{}
		m.suspected = map[string]bool{}
	}
}

// Has: model ("providerId:modelId") refused images this session.
func (m *Memory) Has(model string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rejecting[model]
}

// Reject remembers model's refusal; proven: the provider's error said
// images were the problem.
func (m *Memory) Reject(model string, proven bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.init()
	m.rejecting[model] = true
	if proven {
		delete(m.suspected, model)
	} else {
		m.suspected[model] = true
	}
}

// AttemptFailed is attemptFailed: an attempt on model failed with status
// (0: none). When it sent no images and the refusal is only suspected, a
// malformed-request status again clears it (true): the images were not
// what the endpoint refused.
func (m *Memory) AttemptFailed(model string, sentImages bool, status int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sentImages || !m.suspected[model] || !IsMalformedRequestStatus(status) {
		return false
	}
	delete(m.suspected, model)
	delete(m.rejecting, model)
	return true
}

// AttemptSucceeded: an attempt on model went through without images; the
// suspicion holds.
func (m *Memory) AttemptSucceeded(model string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.suspected, model)
}

// Forget drops model's refusal (its options were edited).
func (m *Memory) Forget(model string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rejecting, model)
	delete(m.suspected, model)
}

// IsMalformedRequestStatus: 400 / 413 / 415 / 422, the endpoint refused the
// request's content, not the caller or the load.
func IsMalformedRequestStatus(status int) bool {
	return status == 400 || status == 413 || status == 415 || status == 422
}

var (
	code1210RE = lazyre.New(`\b1210\b`)
	imageRE    = lazyre.New(`(?i)image|vision|multi-?modal|content\.?type|图片|图像|视觉`)
)

// IsImageInputRejection is isImageInputRejection: a provider error that
// reads as "this endpoint does not take image input" (Z.AI's bare 1210).
func IsImageInputRejection(errorText string) bool {
	if errorText == "" {
		return false
	}
	return code1210RE.MatchString(errorText) || imageRE.MatchString(errorText)
}
