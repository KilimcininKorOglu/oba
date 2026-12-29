package replica

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/cluster-design.md, "A transaction of a client": the trial sees its own
// changes, nobody else does, and nothing of it stays.
func TestTrialLeavesNothing(t *testing.T) {
	s := newDirectory(t)
	before, changes := s.content(), len(s.changes)
	batch := Batch{
		Add{Entry: newEntry("ou=team," + users)},
		Add{Entry: newEntry("uid=bob,ou=team,"+users, "uid", "bob")},
		Delete{DN: alice},
		Add{Entry: newEntry("uid=alice,ou=team,"+users, "uid", "alice")},
		Move{DN: "ou=team," + users, Entry: newEntry("ou=staff," + users)},
	}
	bob := keyOf("uid=bob,ou=staff," + users)
	testutil.NoError(t, s.Try(func(tx any, do func(Operation) error) error {
		for _, operation := range batch {
			testutil.NoError(t, do(operation))
		}
		testutil.Must(s.db.GetKey(tx, bob))(t)
		if _, err := s.db.GetKey(tx, keyOf(alice)); !errors.Is(err, engine.ErrEntryNotFound) {
			t.Errorf("deleted entry in the trial: %v, want ErrEntryNotFound", err)
		}
		if during := s.content(); !maps.Equal(during, before) {
			t.Errorf("others see %v during the trial, want %v", during, before)
		}
		return nil
	}))
	if after := s.content(); !maps.Equal(after, before) {
		t.Errorf("content after the trial = %v, want %v", after, before)
	}
	testutil.Equal(t, "reported changes", len(s.changes), changes)
	s.refuse(HasChildren, Delete{DN: users})
	s.refuse(UIDTaken, Add{Entry: newEntry("cn=other,"+users, "uid", "alice")})
	s.accept(batch)
	testutil.Must(s.db.GetKey(nil, bob))(t)
}

func TestTrialGivesTheAnswerOfTheCommand(t *testing.T) {
	s := newDirectory(t)
	before := s.content()
	for want, operation := range map[Refusal]Operation{
		Exists:      Add{Entry: user("alice")},
		HasChildren: Delete{DN: users},
		NoParent:    Add{Entry: newEntry("cn=x,ou=none," + base)},
	} {
		err := s.Try(func(_ any, do func(Operation) error) error {
			testutil.NoError(t, do(Add{Entry: user("bob")}))
			return do(operation)
		})
		if !errors.Is(err, want) {
			t.Errorf("trial of %+v = %v, want %v", operation, err, want)
		}
		s.refuse(want, Batch{Add{Entry: user("bob")}, operation})
	}
	if after := s.content(); !maps.Equal(after, before) {
		t.Errorf("content after the trials = %v, want %v", after, before)
	}
}

// All entries of one command have one limit, because they go into one transaction.
func TestBatchOfTooManyBytes(t *testing.T) {
	s := newDirectory(t)
	photo := strings.Repeat("x", engine.MaxEntrySize/2)
	first, second := newEntry("cn=1,"+groups, "photo", photo), newEntry("cn=2,"+groups, "photo", photo)
	s.refuse(TooLarge, Batch{Add{Entry: first}, Add{Entry: second}})
	s.accept(Add{Entry: first}, Add{Entry: second})
}

// The client of every server must learn which update failed.
func TestStepOfAnErrorReachesTheOtherServer(t *testing.T) {
	known := []error{NoParent}
	_, err := decodeAnswer(encodeAnswer(outcome{}, &StepError{Step: 7, Err: NoParent}, known), known)
	failed, ok := errors.AsType[*StepError](err)
	if !ok || failed.Step != 7 || !errors.Is(err, NoParent) {
		t.Errorf("error = %#v, want step 7 with NoParent", err)
	}
	_, err = decodeAnswer(encodeAnswer(outcome{}, NoParent, known), known)
	if _, ok := errors.AsType[*StepError](err); ok || !errors.Is(err, NoParent) {
		t.Errorf("error = %#v, want NoParent without a step", err)
	}
}
