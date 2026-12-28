package providers

import (
	"context"
	"log"
	"strings"

	"github.com/yetone/alma/server-go/internal/acpsession"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// RecordACPEffortLevels is recordAcpEffortLevels (G279): the thinking-depth
// levels an ACP agent advertises for a model, and its Fast switch (nil: the
// reporter did not look), stored on the provider's model and broadcast,
// only when they changed. false: no database here, the hook is Node's.
func (s *Service) RecordACPEffortLevels(ctx context.Context, providerID, modelID string, values []string, fast *bool, ultra bool) bool {
	db, err := s.db()
	if err != nil {
		return false
	}
	warn := func(err error) bool {
		log.Printf("[ACP] Could not record effort levels for %q: %v", modelID, err)
		return true
	}
	cur, err := providerByID(ctx, db, providerID)
	if err != nil {
		return warn(err)
	}
	if cur == nil {
		return true
	}
	models, _ := cur.Val("availableModels").([]any)
	index := -1
	for i, m := range models {
		if o, ok := jsonx.AsObject(m); ok && o.Val("id") == modelID {
			index = i
			break
		}
	}
	if index < 0 {
		return true
	}
	stored, _ := jsonx.AsObject(models[index])
	storedCaps, _ := jsonx.AsObject(stored.Val("capabilities"))
	var capVal func(string) any = func(string) any { return nil }
	if storedCaps != nil {
		capVal = storedCaps.Val
	}
	// acpEffortCapabilities
	var next []string
	var alma []string
	if levels := acpsession.AlmaEffortLevels(values); len(levels) > 0 {
		next = values
		alma = levels
	}
	fastSame := fast == nil || (jsonx.Truthy(capVal("acpFastMode")) == *fast && jsonx.Truthy(capVal("acpUltrafast")) == ultra)
	effortSame := sameEffortLevels(capVal("acpEffortLevels"), next) && (next == nil || sameEffortLevels(capVal("reasoningLevels"), alma))
	if effortSame && fastSame {
		return true
	}
	caps := jsonx.NewObject()
	if storedCaps != nil {
		caps = storedCaps.Clone()
	}
	if !effortSame {
		caps.Delete("acpEffortLevels")
		if jsonx.Truthy(capVal("acpEffortLevels")) {
			caps.Delete("reasoningLevels")
		}
		if next != nil {
			caps.Set("reasoning", true)
			caps.Set("reasoningLevels", strs(acpsession.AlmaEffortLevels(next)))
			caps.Set("acpEffortLevels", strs(next))
		}
	}
	if fast != nil {
		if *fast {
			caps.Set("acpFastMode", true)
		} else {
			caps.Delete("acpFastMode")
		}
		if ultra {
			caps.Set("acpUltrafast", true)
		} else if caps.Has("acpUltrafast") {
			caps.Set("acpUltrafast", false) // the catalog's word doesn't bring it back
		}
	}
	updated := make([]any, len(models))
	copy(updated, models)
	m := stored.Clone()
	m.Set("capabilities", caps)
	updated[index] = m
	row, err := s.storeAvailable(ctx, db, providerID, validModels(updated))
	if err != nil {
		return warn(err)
	}
	if row != nil {
		s.broadcast("provider_updated", row)
	}
	shown := "none"
	if next != nil {
		shown = strings.Join(next, ", ")
	}
	log.Printf("[ACP] Model %q effort levels: %s; Fast: %v; Ultrafast: %v", modelID, shown, jsonx.Truthy(caps.Val("acpFastMode")), jsonx.Truthy(caps.Val("acpUltrafast")))
	return true
}

// sameEffortLevels is sameAcpEffortLevels.
func sameEffortLevels(stored any, values []string) bool {
	a, _ := stored.([]any)
	if len(a) != len(values) {
		return false
	}
	for i, v := range a {
		if v != any(values[i]) {
			return false
		}
	}
	return true
}

func strs(l []string) []any {
	out := make([]any, len(l))
	for i, v := range l {
		out[i] = v
	}
	return out
}
