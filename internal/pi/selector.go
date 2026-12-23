package pi

import (
	"slices"
	"strings"
)

// ExactModelSelector joins a catalog pair into provider/model, if it can be
// split back at its first slash. So a provider cannot contain a slash, and an id
// can contain anything. Whether the model exists is the catalog's answer.
func ExactModelSelector(provider, id string) (string, bool) {
	if provider == "" || id == "" || strings.Contains(provider, "/") {
		return "", false
	}
	return provider + "/" + id, true
}

// SplitModelSelector is the inverse of ExactModelSelector.
func SplitModelSelector(selector string) (provider, id string, ok bool) {
	provider, id, found := strings.Cut(selector, "/")
	if !found {
		return "", "", false
	}
	if _, ruleOK := ExactModelSelector(provider, id); !ruleOK {
		return "", "", false
	}
	return provider, id, true
}

// CatalogContains reports whether models offers the exact selector.
func CatalogContains(models []ModelProjection, selector string) bool {
	return slices.ContainsFunc(models, func(model ModelProjection) bool {
		offered, ok := ExactModelSelector(model.Provider, model.ID)
		return ok && offered == selector
	})
}
