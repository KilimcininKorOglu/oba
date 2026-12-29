package replica

import (
	"errors"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func sampleOperations() []Operation {
	entry := storage.NewEntry("uid=a,ou=users,dc=example,dc=com")
	entry.Attributes = map[string][][]byte{"uid": {[]byte("a")}, "mail": {[]byte("1"), []byte("2")}, "none": {}}
	return []Operation{
		Add{Entry: entry, Top: true},
		Modify{Entry: entry},
		Delete{DN: "uid=a"},
		Move{DN: "uid=b", Entry: entry},
		Set{Name: "acl", Value: []byte("rules")},
		Set{Name: "acl", Value: []byte{}},
		Set{Name: "acl"},
		SetLogin{Key: "uid=a", State: []byte("3 failures")},
		Batch{Delete{DN: "uid=a"}, Set{Name: "acl", Value: []byte("rules")}},
		Answered{Operation: Modify{Entry: entry}, Reply: []byte("copy")},
		Answered{Operation: Batch{Delete{DN: "uid=a"}}, Reply: []byte("copy")},
	}
}

func TestCommandsKeepTheirContent(t *testing.T) {
	for _, operation := range sampleOperations() {
		command := Command{ID: RequestID{1, 2, 3}, Operation: operation}
		got, err := DecodeCommand(command.Encode())
		testutil.NoError(t, err)
		if !reflect.DeepEqual(got, command) {
			t.Errorf("read %+v, want %+v", got, command)
		}
	}
}

// A server that cannot read a command completely must not apply a part of it.
func TestDamagedCommandIsNotRead(t *testing.T) {
	for _, operation := range sampleOperations() {
		data := Command{ID: RequestID{1}, Operation: operation}.Encode()
		for size := range data {
			if _, err := DecodeCommand(data[:size]); !errors.Is(err, ErrUnknownCommand) {
				t.Errorf("%T cut at %d: %v, want ErrUnknownCommand", operation, size, err)
			}
		}
		if _, err := DecodeCommand(append(data, 0)); !errors.Is(err, ErrUnknownCommand) {
			t.Errorf("%T with a byte too many: %v, want ErrUnknownCommand", operation, err)
		}
	}
	if _, err := DecodeCommand([]byte{200, 0}); !errors.Is(err, ErrUnknownCommand) {
		t.Errorf("unknown kind: %v, want ErrUnknownCommand", err)
	}
}
