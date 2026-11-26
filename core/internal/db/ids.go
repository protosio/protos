package db

import (
	"fmt"
	"strings"

	"github.com/bokwoon95/sq"
	"github.com/google/uuid"
)

// UUIDs are stored as canonical lower-case 36-character strings. Swarmion
// primary keys must be INT, BIGINT or VARCHAR(n), so the schema uses
// VARCHAR(36) rather than raw 16-byte values.

func NewUUIDv7() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", fmt.Errorf("generate uuid v7: %w", err)
	}
	return id.String(), nil
}

func MustNewUUIDv7() string {
	id, err := NewUUIDv7()
	if err != nil {
		panic(err)
	}
	return id
}

// CanonicalUUID parses id and returns its canonical stored form.
func CanonicalUUID(id string) (string, error) {
	parsed, err := uuid.Parse(strings.TrimSpace(id))
	if err != nil {
		return "", fmt.Errorf("parse uuid %q: %w", id, err)
	}
	return parsed.String(), nil
}

func MustCanonicalUUID(id string) string {
	canonical, err := CanonicalUUID(id)
	if err != nil {
		panic(err)
	}
	return canonical
}

// UUIDEq matches a UUID column against id, matching nothing when id is not a
// valid UUID.
func UUIDEq(field sq.StringField, id string) sq.Predicate {
	canonical, err := CanonicalUUID(id)
	if err != nil {
		return sq.Expr("1 = 0")
	}
	return field.EqString(canonical)
}

// UUIDString returns the canonical UUID held in a scanned text column, or ""
// when raw is not a UUID.
func UUIDString(raw []byte) string {
	canonical, err := CanonicalUUID(string(raw))
	if err != nil {
		return ""
	}
	return canonical
}
