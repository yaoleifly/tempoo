package providers

import (
	"context"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Magpie's /v1/models is its chat models (and, asked with
// MagpieDrawersHeader, the ones that draw). The models that embed are there
// too, and /v1/embeddings runs them, but only a client that asks for
// ?kind=embedding hears of them. Alma never asked, so memory had no
// embedding model to pick through Magpie (X: @OoopsHh).

// embeds is gateway-model-hints.ts embeds: Magpie's "kind": "embedding".
func embeds(m *jsonx.Object) bool { return m != nil && m.Val("kind") == "embedding" }

// embeddingListURL is gateway-model-hints.ts embeddingListUrl.
func embeddingListURL(listURL string) string { return listURL + "?kind=embedding" }

// embeddingItems is gateway-model-hints.ts embeddingItems: the items that
// embed. A Magpie from before ?kind= answers with its chat models, and with
// MagpieDrawersHeader the ones that draw come along: neither is one.
func embeddingItems(items []any) []any {
	var out []any
	for _, it := range items {
		if m, ok := jsonx.AsObject(it); ok && embeds(m) {
			if id, _ := m.Val("id").(string); id != "" {
				out = append(out, it)
			}
		}
	}
	return out
}

// storedEmbeds is gateway-model-hints.ts storedEmbeds: a stored model known
// to embed, by the gateway's word or the user's.
func storedEmbeds(model *jsonx.Object) bool {
	for _, k := range []string{"capabilityOverrides", "capabilities"} {
		if caps, ok := jsonx.AsObject(model.Val(k)); ok {
			if v, ok := caps.Val("embedding").(bool); ok {
				return v
			}
		}
	}
	return false
}

// EmbedderOf is magpie-embedders.ts embedderOf: the name model goes by at the
// provider whose stored list is given. Memory saved OpenAI's own names for a
// Magpie ("text-embedding-3-small"), which runs it as
// "openai/text-embedding-3-small".
func EmbedderOf(stored any, model string) string {
	list, _ := stored.([]any)
	found := ""
	for _, e := range list {
		m, ok := jsonx.AsObject(e)
		if !ok {
			continue
		}
		id, _ := m.Val("id").(string)
		if id == model {
			return model
		}
		if found == "" && model != "" && strings.HasSuffix(id, "/"+model) && storedEmbeds(m) {
			found = id
		}
	}
	if found == "" {
		return model
	}
	return found
}

// hasMagpieItem: the list came from a Magpie, wherever it runs.
func hasMagpieItem(items []any) bool {
	for _, it := range items {
		if m, ok := jsonx.AsObject(it); ok && isMagpieItem(m) {
			return true
		}
	}
	return false
}

// withEmbedders adds the models a Magpie embeds with to the ones just read
// from listURL. They stay out of the chat menu until someone switches them
// on, like every model fetched. When Magpie does not say (an older one, or
// it stopped answering), the ones known from before stay.
func (s *Service) withEmbedders(ctx context.Context, row *jsonx.Object, list []fetched, chat []*jsonx.Object, listURL string, h []header, typ string, magpie bool) ([]fetched, error) {
	for _, m := range chat {
		magpie = magpie || isMagpieItem(m)
	}
	if !magpie {
		return list, nil
	}
	var items []*jsonx.Object
	if res, err := s.get(ctx, embeddingListURL(listURL), h); err == nil && res.ok() {
		if data, ok := res.json(); ok {
			if o, ok := jsonx.AsObject(data); ok {
				all, _ := o.Val("data").([]any)
				for _, it := range embeddingItems(all) {
					m, _ := jsonx.AsObject(it)
					items = append(items, m)
				}
			}
		}
	}
	if len(items) > 0 {
		more, err := s.gatewayModels(ctx, items, typ, magpie)
		if err != nil {
			return nil, err
		}
		for i := range more {
			more[i].apiFormat = "" // embeddings have one endpoint
		}
		return append(list, more...), nil
	}
	stored, _ := row.Val("availableModels").([]any)
	for _, e := range stored {
		m, ok := jsonx.AsObject(e)
		if !ok || !storedEmbeds(m) || m.Val("isManual") == true {
			continue
		}
		id, _ := m.Val("id").(string)
		if id == "" {
			continue
		}
		name, _ := m.Val("name").(string)
		if name == "" {
			name = id
		}
		caps, ok := jsonx.AsObject(m.Val("capabilities"))
		if !ok {
			caps = jsonx.NewObject()
			caps.Set("embedding", true)
		}
		list = append(list, fetched{id: id, name: name, caps: caps})
	}
	return list, nil
}

// addEmbedders is gateway-limits-refresh.ts addMagpieEmbedders: stored with
// the models Magpie embeds with, or nil when it already says of some model
// whether it embeds. A list read before Alma asked for them says so of none,
// and nobody would think to fetch it again; past that the list is Magpie's
// to keep (it writes Alma's own card itself) and the user's.
func addEmbedders(stored []any, embedding []any) []any {
	if len(embedding) == 0 {
		return nil
	}
	at := map[string]int{}
	for i, e := range stored {
		m, ok := jsonx.AsObject(e)
		if !ok {
			continue
		}
		for _, k := range []string{"capabilityOverrides", "capabilities"} {
			if caps, ok := jsonx.AsObject(m.Val(k)); ok {
				if _, said := caps.Val("embedding").(bool); said {
					return nil
				}
			}
		}
		if id, ok := m.Val("id").(string); ok {
			at[id] = i
		}
	}
	next := append(make([]any, 0, len(stored)+len(embedding)), stored...)
	for _, it := range embedding {
		item, _ := jsonx.AsObject(it)
		id := item.Val("id").(string)
		i, have := at[id]
		var model *jsonx.Object
		if have {
			model, _ = jsonx.AsObject(next[i])
			model = model.Clone()
		} else {
			model = jsonx.NewObject()
			model.Set("id", id)
			model.Set("name", gatewayModelName(item, id))
		}
		caps, ok := jsonx.AsObject(model.Val("capabilities"))
		if ok {
			caps = caps.Clone()
		} else {
			caps = jsonx.NewObject()
		}
		caps.Set("embedding", true)
		if cw, ok := positive(item.Val("context_window")); ok {
			caps.Set("contextWindow", cw)
		}
		model.Set("capabilities", caps)
		if have {
			next[i] = model
		} else {
			at[id] = len(next)
			next = append(next, model)
		}
	}
	return next
}
