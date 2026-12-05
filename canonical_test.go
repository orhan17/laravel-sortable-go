package sortable

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"
)

type named int16

// pointerValuer has a Value method only on its pointer.
type pointerValuer struct{ n int }

func (p *pointerValuer) Value() (driver.Value, error) { return int64(p.n * 10), nil }

type failingValuer struct{}

func (failingValuer) Value() (driver.Value, error) { return nil, errors.New("no value") }

type nestedValuer struct{}

func (nestedValuer) Value() (driver.Value, error) { return nestedValuer{}, nil }

type failingText struct{}

func (failingText) MarshalText() ([]byte, error) { return nil, errors.New("no text") }

func TestCanonicalValues(t *testing.T) {
	seven, sevenAgain := int64(7), int64(7)
	var nilPointer *int64
	day := time.Date(2026, 12, 5, 10, 0, 0, 123456789, time.UTC)
	baku := time.FixedZone("Baku", 4*60*60)
	for _, same := range [][]any{
		{nil, nilPointer, (*pointerValuer)(nil), sql.NullInt64{}, sql.NullTime{}},
		{int64(7), 7, &seven, &sevenAgain, named(7), int8(7), sql.NullInt64{Int64: 7, Valid: true}},
		{"x", sql.NullString{String: "x", Valid: true}},
		{day, day.In(baku), &day, sql.NullTime{Time: day, Valid: true}, day.Add(200 * time.Nanosecond)},
		{&pointerValuer{3}, int64(30)},
		{[]byte("x"), []byte("x")},
	} {
		want, err := canonical(time.Microsecond, same[0])
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range same[1:] {
			if got, err := canonical(time.Microsecond, value); err != nil || got != want {
				t.Errorf("canonical(%#v) = %q, %v, want %q like %#v", value, got, err, want, same[0])
			}
		}
	}
	for _, different := range [][2]any{
		{int64(7), "7"},
		{nil, int64(0)},
		{day, day.Add(time.Microsecond)},
		{[]byte("x"), "x"},
		{true, int64(1)},
	} {
		a, errA := canonical(time.Microsecond, different[0])
		b, errB := canonical(time.Microsecond, different[1])
		if errA != nil || errB != nil || a == b {
			t.Errorf("canonical(%#v) = canonical(%#v) = %q, %v, %v", different[0], different[1], a, errA, errB)
		}
	}
	// The connection's precision decides which times are equal.
	if a, _ := canonical(time.Second, day); a != "time 2026-12-05T10:00:00Z" {
		t.Errorf("canonical() at a precision of a second = %q", a)
	}

	for value, want := range map[any]string{
		failingValuer{}:   "no value",
		nestedValuer{}:    "sortable: the group value sortable.nestedValuer is a driver.Valuer whose value is one too",
		failingText{}:     "no text",
		struct{ n int }{}: "sortable: a group can't bind a struct { n int } value",
	} {
		if _, err := canonical(time.Microsecond, value); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("canonical(%#v) = %v, want an error %q", value, err, want)
		}
	}
}
