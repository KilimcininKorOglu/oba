package wire

import (
	"errors"
	"math"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func sample() []byte {
	var w Writer
	w.Byte(7)
	w.Bool(true)
	w.Uint(math.MaxUint64)
	w.String("çalışan")
	w.Bytes([]byte{0, 1, 2})
	w.Bytes(nil)
	return w.Data()
}

func read(t *testing.T, data []byte, compare bool) error {
	t.Helper()
	r := NewReader(data)
	b, yes, n, s, bs, empty := r.Byte(), r.Bool(), r.Uint(), r.String(), r.Bytes(), r.Bytes()
	if compare {
		testutil.Equal(t, "byte", b, 7)
		testutil.Equal(t, "bool", yes, true)
		testutil.Equal(t, "number", n, uint64(math.MaxUint64))
		testutil.Equal(t, "string", s, "çalışan")
		testutil.Equal(t, "bytes", string(bs), "\x00\x01\x02")
		testutil.Equal(t, "empty bytes are nil", empty == nil, true)
	}
	return r.Done()
}

func TestValuesComeBack(t *testing.T) {
	testutil.NoError(t, read(t, sample(), true))
}

// A peer can send anything, so each incomplete or longer input is an error.
func TestMalformedDataIsRefused(t *testing.T) {
	data := sample()
	for size := range data {
		if err := read(t, data[:size], false); !errors.Is(err, ErrMalformed) {
			t.Errorf("%d of %d bytes: %v, want ErrMalformed", size, len(data), err)
		}
	}
	if err := read(t, append(data, 0), false); !errors.Is(err, ErrMalformed) {
		t.Errorf("data after the end: %v, want ErrMalformed", err)
	}
	// A list that claims to be huge must not make the server allocate it.
	var w Writer
	w.Uint(math.MaxUint64)
	r := NewReader(w.Data())
	testutil.Equal(t, "count", r.Count(), 0)
	if err := r.Done(); !errors.Is(err, ErrMalformed) {
		t.Errorf("huge count: %v, want ErrMalformed", err)
	}
}
