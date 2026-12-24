package fuzzfill_test

import (
	"bytes"
	"encoding/json/v2"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.jacobcolvin.com/x/jsonschema/internal/fuzzfill"
	"go.jacobcolvin.com/x/jsonschema/internal/fuzzgen"
	"go.jacobcolvin.com/x/jsonschema/internal/fuzzshape"
)

// containers is the fill target: one slice, one map, one byte slice, and a
// trailing scalar that moves whenever a draw ahead of it changes. Its fields
// sit one level below the struct, well inside the recursion cap, so these tests
// read the nil-container draw rather than the zeroing atDepthLimit does at the
// cap.
type containers struct {
	Words []string       `json:"words"`
	Table map[string]int `json:"table"`
	Blob  []byte         `json:"blob"`
	Tail  int            `json:"tail"`
}

// blobs is the entropy population these tests draw from. It spans an exhausted
// cursor, an all-zero draw whose every bit reads false, a saturated draw whose
// every bit reads true, and three patterns between them.
func blobs() map[string][]byte {
	return map[string][]byte{
		"exhausted": {},
		"zeros":     make([]byte, 64),
		"ones":      bytes.Repeat([]byte{0x01}, 96),
		"sevens":    bytes.Repeat([]byte{0x07}, 128),
		"saturated": bytes.Repeat([]byte{0xff}, 80),
		"ramp":      rampBlob(),
	}
}

// rampBlob is long enough to fill every field of containers from real entropy
// rather than from the cursor's zero extension.
func rampBlob() []byte {
	blob := make([]byte, 256)
	for i := range blob {
		blob[i] = byte(i*7 + 3)
	}

	return blob
}

func fillContainers(t *testing.T, data []byte, opts ...fuzzfill.Option) containers {
	t.Helper()

	var val containers

	fuzzfill.Fill(reflect.ValueOf(&val), data, opts...)

	return val
}

// TestFillAllocatesEveryContainer pins the default draw. A slice, a map, and a
// byte slice all arrive allocated, empty at worst, whatever the blob says, so a
// rig that wants the null a nil container marshals to has to ask for it.
func TestFillAllocatesEveryContainer(t *testing.T) {
	t.Parallel()

	for name, blob := range blobs() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			val := fillContainers(t, blob)

			assert.NotNil(t, val.Words, "the slice must be allocated")
			assert.NotNil(t, val.Table, "the map must be allocated")
			assert.NotNil(t, val.Blob, "the byte slice must be allocated")
		})
	}
}

// TestFillWithNilContainersDrawsBothSides pins that the option reaches every
// container kind and draws each of them both ways over blobs(). An option that
// only ever drew one side would leave a rig comparing nothing new.
func TestFillWithNilContainersDrawsBothSides(t *testing.T) {
	t.Parallel()

	for name, isNil := range map[string]func(containers) bool{
		"slice":      func(val containers) bool { return val.Words == nil },
		"map":        func(val containers) bool { return val.Table == nil },
		"byte slice": func(val containers) bool { return val.Blob == nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var drewNil, drewSet int

			for _, blob := range blobs() {
				if isNil(fillContainers(t, blob, fuzzfill.WithNilContainers())) {
					drewNil++
				} else {
					drewSet++
				}
			}

			assert.Positive(t, drewNil, "the option never drew a nil %s", name)
			assert.Positive(t, drewSet, "the option always drew a nil %s", name)
		})
	}
}

// TestFillWithFullAllocatesEverything pins that the option leaves no pointer
// nil and no slice or map empty, over every blob, the saturated one included.
// A saturated blob draws a zero length for every collection on the default
// path, which is the blind spot the option exists to close. The pointer
// chain is six levels, one past the default draw's depth cap, so a fill that
// still honored the cap would leave the leaf behind a nil.
func TestFillWithFullAllocatesEverything(t *testing.T) {
	t.Parallel()

	type leaf struct {
		Words []string
		Table map[string]int
		Chain ******int
	}

	for name, blob := range blobs() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var val leaf

			fuzzfill.Fill(reflect.ValueOf(&val), blob, fuzzfill.WithFull())

			assert.NotEmpty(t, val.Words, "the slice must be non-empty")
			assert.NotEmpty(t, val.Table, "the map must be non-empty")

			chain := reflect.ValueOf(val.Chain)
			for depth := 1; chain.Kind() == reflect.Pointer; depth++ {
				require.Falsef(t, chain.IsNil(), "the pointer at depth %d must be allocated", depth)

				chain = chain.Elem()
			}
		})
	}
}

// TestFillWithFullStopsWhereATypeRecurs pins the guard that replaces the
// depth cap under the option. A pointer or slice whose element type is
// already being filled higher on the path stays nil or empty, and the
// recursion ends there rather than at a fixed depth. A map whose value type
// is on the path still holds entries with filled keys and zero values, since
// an empty map hid the key type from the probe, which once accepted a
// map[bool]M for M the map's own type while refusing map[bool]int. A map
// whose key type is on the path stays empty. A sibling of another type on
// the same path still fills.
func TestFillWithFullStopsWhereATypeRecurs(t *testing.T) {
	t.Parallel()

	type node struct {
		Next     *node
		Children []node
		Index    map[string]node
		Label    *string
	}

	var val node

	fuzzfill.Fill(reflect.ValueOf(&val), rampBlob(), fuzzfill.WithFull())

	assert.Nil(t, val.Next, "the self-referential pointer must stay nil")
	assert.Empty(t, val.Children, "the self-referential slice must stay empty")
	assert.NotEmpty(t, val.Index, "a map whose value type recurs must still hold a key")
	assert.NotNil(t, val.Label, "a pointer to another type on the same path must fill")

	for key, child := range val.Index {
		assert.Zero(t, child, "the value under %q must stay zero", key)
	}

	// A key type on the path is the one case that leaves a map empty. The
	// map sits behind a pointer, since a struct holding a map by value is
	// not comparable and so cannot key one.
	type keyed struct{ Self *map[keyed]int }

	var k keyed

	fuzzfill.Fill(reflect.ValueOf(&k), rampBlob(), fuzzfill.WithFull())

	require.NotNil(t, k.Self, "the pointer to the map must fill")
	assert.Empty(t, *k.Self, "a map whose key type recurs must stay empty")
}

// TestFillWithFullKeysASelfRecursiveMap pins the map guard on a map whose
// value type is the map itself: the root map holds entries with filled keys
// and nil values.
func TestFillWithFullKeysASelfRecursiveMap(t *testing.T) {
	t.Parallel()

	type selfMap map[bool]selfMap

	var val selfMap

	fuzzfill.Fill(reflect.ValueOf(&val), rampBlob(), fuzzfill.WithFull())

	require.NotEmpty(t, val, "the root map must hold a key to expose")

	for key, child := range val {
		assert.Nil(t, child, "the value under %t must stay nil", key)
	}
}

// detourX and detourY re-enter detourX by value through a pointer detour:
// detourX holds *detourY, and detourY holds detourX by value, so the fill
// reaches an inner detourX while the outer one is still on the path.
type detourX struct {
	P *detourY
	Q *detourX
}

type detourY struct{ V detourX }

// TestFillWithFullOwnsThePathMark pins which frame clears a type's path mark
// under the option: the one that set it. A by-value re-entry of detourX
// (through P, then V) must leave the outer frame's mark in place, so the
// outer Q, a pointer to the same type, stays nil. A re-entry that cleared
// the mark once let Q expand into a fresh detourX, and the fill recursed
// through P and Q one level deeper each time until the stack overflowed,
// which no recover catches.
func TestFillWithFullOwnsThePathMark(t *testing.T) {
	t.Parallel()

	var val detourX

	fuzzfill.Fill(reflect.ValueOf(&val), rampBlob(), fuzzfill.WithFull())

	require.NotNil(t, val.P, "a pointer to a type not yet on the path must fill")
	assert.Nil(t, val.P.V.P, "the inner detourX sees detourY on the path")
	assert.Nil(t, val.P.V.Q, "the inner detourX sees detourX on the path")
	assert.Nil(t, val.Q, "the outer detourX must still see itself on the path after the re-entry")
}

// TestFillDefaultDrawIsGolden pins what the default path fills from a fixed
// blob. Fill reads the nil-container bit only under WithNilContainers, which
// keeps every committed fuzz corpus entry decoding to one stable value; this
// assertion is where a draw that read that bit unconditionally would show up.
func TestFillDefaultDrawIsGolden(t *testing.T) {
	t.Parallel()

	// Compared as text rather than as JSON, since a decode would round every
	// integer here through a float64 and stop pinning its low-order digits.
	want := `{"words":[],"table":{"":-4121404043104227081," @\\|,":6223240672740737159},` +
		`"blob":"Zw==","tail":7959404820854577311}`

	// Deterministic map ordering: encoding/json/v2 randomizes member order by
	// default, and this assertion pins exact bytes.
	doc, err := json.Marshal(fillContainers(t, rampBlob()), json.Deterministic(true))
	require.NoError(t, err)
	assert.Equal(t, want, string(doc))
}

// FuzzFillNeverPanics runs Fill under every option set over the tagged shape
// draw, whose pool holds the types that re-enter themselves by value through a
// slice and through a pointer chain, so a fill that followed such a type
// forever fails here before it fails a rig that only wanted a value. The
// marshal after it may refuse a drawn declaration, and must not panic either.
func FuzzFillNeverPanics(f *testing.F) {
	for i, blob := range fuzzshape.Blobs(16) {
		values := bytes.Repeat([]byte{0xff}, 64)
		if i%2 == 0 {
			values = make([]byte, 64)
		}

		f.Add(blob, values)
	}

	f.Fuzz(func(_ *testing.T, shape, values []byte) {
		rt := fuzzgen.TaggedType(shape)

		for _, opts := range [][]fuzzfill.Option{
			nil,
			{fuzzfill.WithFull()},
			{fuzzfill.WithNilContainers()},
		} {
			val := reflect.New(rt)
			fuzzfill.Fill(val, values, append(fuzzshape.FillOptions(), opts...)...)

			//nolint:errcheck,errchkjson // A refused declaration is a legal draw; only a panic is a fault.
			_, _ = json.Marshal(val.Interface())
		}
	})
}
