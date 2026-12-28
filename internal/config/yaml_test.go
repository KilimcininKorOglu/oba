package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// fill gives every field below v a value of its own that is no default.
func fill(t *testing.T, v reflect.Value, next *int) {
	t.Helper()
	*next++
	switch v.Kind() {
	case reflect.Struct:
		for _, field := range v.Fields() {
			fill(t, field, next)
		}
	case reflect.Slice:
		v.Set(reflect.MakeSlice(v.Type(), 2, 2))
		fill(t, v.Index(0), next)
		fill(t, v.Index(1), next)
	case reflect.String:
		v.SetString("https://value" + strconv.Itoa(*next) + `.example.com/a"b\n'c #d`)
	case reflect.Bool:
		v.SetBool(!v.Bool())
	case reflect.Int, reflect.Int64:
		v.SetInt(int64(*next) * int64(time.Second))
	case reflect.Uint64:
		v.SetUint(uint64(*next))
	default:
		t.Fatalf("no value for the kind %s", v.Kind())
	}
}

// A setting that the saved file does not hold is lost at the next start.
func TestSaveToFileKeepsEverySetting(t *testing.T) {
	want := DefaultConfig()
	next := 0
	fill(t, reflect.ValueOf(want).Elem(), &next)
	path := filepath.Join(t.TempDir(), "config.yaml")

	testutil.NoError(t, NewConfigManager(want, path).SaveToFile())

	if got := testutil.Must(LoadConfig(path))(t); !reflect.DeepEqual(got, want) {
		t.Errorf("config after save and load = %+v\nwant %+v\nfile:\n%s", got, want, testutil.Must(os.ReadFile(path))(t))
	}
}

// An empty list must stay empty: the default of corsOrigins allows every origin.
func TestSaveToFileKeepsEmptyOrigins(t *testing.T) {
	config := DefaultConfig()
	config.REST.CORSOrigins = nil
	path := filepath.Join(t.TempDir(), "config.yaml")

	testutil.NoError(t, NewConfigManager(config, path).SaveToFile())

	testutil.Equal(t, "origins", len(testutil.Must(LoadConfig(path))(t).REST.CORSOrigins), 0)
}

// YAML removes the quotes of a list item, and a colon only separates a key when
// a space follows it.
func TestParseConfigReadsListItemsAsYAML(t *testing.T) {
	data := []byte("rest:\n  corsOrigins:\n    - \"*\"\n    - \"https://a.example.com\"\n    - https://b.example.com\n    - 'c: d'\n")

	got := testutil.Must(ParseConfig(data))(t).REST.CORSOrigins

	if want := []string{"*", "https://a.example.com", "https://b.example.com", "c: d"}; !slices.Equal(got, want) {
		t.Errorf("corsOrigins = %q, want %q", got, want)
	}
}
