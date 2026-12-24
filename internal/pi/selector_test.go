package pi

import "testing"

// A selector splits at its first slash. The id is never inspected, so it may
// hold slashes, colons or spaces, and a provider with a slash has no selector.
func TestModelSelectorShapeRoundTrips(t *testing.T) {
	tests := []struct {
		provider, id string
		want         string // "" when the pair has no selector
	}{
		{"acme", "model", "acme/model"},
		{"acme", "upstream/model", "acme/upstream/model"},
		{"acme", "a/b/model", "acme/a/b/model"},
		{"acme", "model:thinking", "acme/model:thinking"},
		{"acme", "up/mo del", "acme/up/mo del"},
		{"ac/me", "model", ""},
		{"ac/me", "up/model", ""},
	}
	for _, tt := range tests {
		got, ok := ExactModelSelector(tt.provider, tt.id)
		if got != tt.want || ok != (tt.want != "") {
			t.Errorf("ExactModelSelector(%q, %q) = (%q, %v), want %q", tt.provider, tt.id, got, ok, tt.want)
		}
		if tt.want == "" {
			continue
		}
		if provider, id, ok := SplitModelSelector(tt.want); !ok || provider != tt.provider || id != tt.id {
			t.Errorf("SplitModelSelector(%q) = (%q, %q, %v), want (%q, %q)", tt.want, provider, id, ok, tt.provider, tt.id)
		}
	}
}
