package auth

import (
	"errors"
	"testing"
)

func TestCheckBearer(t *testing.T) {
	tests := []struct {
		name, header, secret string
		want                 error
	}{
		{"valid", "Bearer s3cret", "s3cret", nil},
		{"scheme is case-insensitive", "bearer s3cret", "s3cret", nil},
		{"missing", "", "s3cret", ErrMissing},
		{"no scheme", "s3cret", "s3cret", ErrFormat},
		{"other scheme", "Basic s3cret", "s3cret", ErrFormat},
		{"empty token", "Bearer ", "", ErrFormat},
		{"wrong token", "Bearer nope", "s3cret", ErrInvalid},
		{"empty secret never matches", "Bearer x", "", ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CheckBearer(tt.header, tt.secret); !errors.Is(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}
