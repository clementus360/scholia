package handlers

import (
	"strings"
	"testing"
)

func TestNormalizeDisplayName(t *testing.T) {
	if got, err := normalizeDisplayName("  Grace   Mukamana \n"); err != nil || got != "Grace Mukamana" {
		t.Errorf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("é", maxDisplayNameLength+1)} {
		if _, err := normalizeDisplayName(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestConfirmsDeletion(t *testing.T) {
	cases := []struct {
		email, typed string
		want         bool
	}{
		{"grace@example.org", "grace@example.org", true},
		{"grace@example.org", " Grace@Example.org ", true},
		{"grace@example.org", "grace@example.com", false},
		{"grace@example.org", "", false},
		{"grace@example.org", "DELETE", false},
		{"", "DELETE", true},
		{"", "delete", false},
	}
	for _, c := range cases {
		if got := confirmsDeletion(c.email, c.typed); got != c.want {
			t.Errorf("confirmsDeletion(%q, %q) = %v", c.email, c.typed, got)
		}
	}
}
