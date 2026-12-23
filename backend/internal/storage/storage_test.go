package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
		ok   bool
	}{
		{"uuid", "3f2b8c1e-9d4a-4e7b-8a1c-0123456789ab", true},
		{"uuid upper", "3F2B8C1E-9D4A-4E7B-8A1C-0123456789AB", true},
		{"with dot and underscore", "a_b.c-d", true},
		{"max length", strings.Repeat("a", 128), true},
		{"empty", "", false},
		{"dot", ".", false},
		{"dotdot", "..", false},
		{"traversal", "../x", false},
		{"absolute", "/etc/passwd", false},
		{"slash", "a/b", false},
		{"backslash", `a\b`, false},
		{"hidden", ".hidden", false},
		{"nul", "a\x00b", false},
		{"invalid utf8", "\xff", false},
		{"too long", strings.Repeat("a", 129), false},
		{"unicode", "café", false},
		{"unicode dots", "a․b", false},
		{"space", "a b", false},
		{"newline", "a\nb", false},
		{"percent", "a%2fb", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateKey(tt.key)
			if tt.ok && err != nil {
				t.Fatalf("want ok, got %v", err)
			}
			if !tt.ok && !errors.Is(err, ErrInvalidKey) {
				t.Fatalf("want ErrInvalidKey, got %v", err)
			}
		})
	}
}
