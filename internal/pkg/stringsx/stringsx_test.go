package stringsx_test

import (
	"testing"

	"github.com/hortbot/hortbot/internal/pkg/stringsx"
	"gotest.tools/v3/assert"
)

var splitByteTests = []struct {
	input string
	sep   byte
	a, b  string
}{
	{"", ' ', "", ""},
	{"foo", ' ', "foo", ""},
	{"foo bar", ' ', "foo", "bar"},
	{"foo bar baz", ' ', "foo", "bar baz"},
	{"foo  bar  baz", ' ', "foo", " bar  baz"},
	{"foo/bar baz", '/', "foo", "bar baz"},
}

func TestSplitByte(t *testing.T) {
	t.Parallel()
	for _, test := range splitByteTests {
		t.Run(test.input, func(t *testing.T) {
			t.Parallel()
			gotA, gotB := stringsx.SplitByte(test.input, test.sep)
			assert.Equal(t, test.a, gotA)
			assert.Equal(t, test.b, gotB)
		})
	}
}

func TestSplitOnByte(t *testing.T) {
	t.Parallel()
	for _, test := range splitByteTests {
		t.Run(test.input, func(t *testing.T) {
			t.Parallel()
			gotA, gotB := stringsx.Split(test.input, string(test.sep))
			assert.Equal(t, test.a, gotA)
			assert.Equal(t, test.b, gotB)
		})
	}
}

var splitTests = []struct {
	input string
	sep   string
	a, b  string
}{
	{"", " ", "", ""},
	{"foo", "", "foo", ""},
	{"what", " ", "what", ""},
	{"foo  bar", "  ", "foo", "bar"},
	{"https://something.com", "://", "https", "something.com"},
	{"huh what", ",,", "huh what", ""},
}

func TestSplit(t *testing.T) {
	t.Parallel()
	for _, test := range splitTests {
		t.Run(test.input, func(t *testing.T) {
			t.Parallel()
			gotA, gotB := stringsx.Split(test.input, test.sep)
			assert.Equal(t, test.a, gotA)
			assert.Equal(t, test.b, gotB)
		})
	}
}

func TestTruncateRunes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    string
		maxRunes int
		want     string
	}{
		{name: "empty", input: "", maxRunes: 5, want: ""},
		{name: "zero_max", input: "hello", maxRunes: 0, want: ""},
		{name: "negative_max", input: "hello", maxRunes: -1, want: ""},
		{name: "ascii_shorter", input: "hello", maxRunes: 10, want: "hello"},
		{name: "ascii_exact", input: "hello", maxRunes: 5, want: "hello"},
		{name: "ascii_truncate", input: "hello world", maxRunes: 5, want: "hello"},
		{name: "utf8_shorter_runes_longer_bytes", input: "こんにちは", maxRunes: 5, want: "こんにちは"},
		{name: "utf8_truncate", input: "こんにちは世界", maxRunes: 5, want: "こんにちは"},
		{name: "emoji_boundary", input: "ab😀cd", maxRunes: 3, want: "ab😀"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, stringsx.TruncateRunes(tc.input, tc.maxRunes), tc.want)
		})
	}
}
