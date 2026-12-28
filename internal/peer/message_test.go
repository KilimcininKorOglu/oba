package peer

import (
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func fullMessage() consensus.Message {
	return consensus.Message{
		Kind: consensus.MsgAppend, From: 1, To: 2, Term: 1 << 40, Commit: 9,
		Prev: consensus.Position{Index: 7, Term: 6}, Reject: true, Force: true,
		Entries: []consensus.Entry{
			{Index: 8, Term: 6, Kind: consensus.EntryCommand, Data: []byte("a\x00b")},
			{Index: 9, Term: 7, Kind: consensus.EntryStart},
			{Index: 10, Term: 7, Kind: consensus.EntryMembers, Data: []byte("[]")},
		},
	}
}

func TestMessagesKeepTheirContent(t *testing.T) {
	want := fullMessage()
	if got := testutil.Must(decodeMessage(encodeMessage(want)))(t); !reflect.DeepEqual(got, want) {
		t.Errorf("message = %+v, want %+v", got, want)
	}
}

func TestMalformedMessagesAreRefused(t *testing.T) {
	data := encodeMessage(fullMessage())
	for size := range data {
		if m, err := decodeMessage(data[:size]); err == nil {
			t.Errorf("the first %d bytes give %+v", size, m)
		}
	}
	unknownEntry := fullMessage()
	unknownEntry.Entries[0].Kind = consensus.EntryMembers + 1
	for name, bad := range map[string][]byte{
		"more data":     append(encodeMessage(fullMessage()), 0),
		"unknown kind":  encodeMessage(consensus.Message{Kind: consensus.MsgCampaign + 1}),
		"unknown entry": encodeMessage(unknownEntry),
	} {
		if m, err := decodeMessage(bad); err == nil {
			t.Errorf("%s gives %+v", name, m)
		}
	}
}
