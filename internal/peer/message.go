package peer

import (
	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

func encodeMessage(m consensus.Message) []byte {
	var w wire.Writer
	w.Byte(byte(m.Kind))
	w.Uint(m.From)
	w.Uint(m.To)
	w.Uint(m.Term)
	w.Uint(m.Prev.Index)
	w.Uint(m.Prev.Term)
	w.Uint(m.Commit)
	w.Bool(m.Reject)
	w.Bool(m.Force)
	w.Count(len(m.Entries))
	for _, entry := range m.Entries {
		w.Uint(entry.Index)
		w.Uint(entry.Term)
		w.Byte(byte(entry.Kind))
		w.Bytes(entry.Data)
	}
	return w.Data()
}

func decodeMessage(data []byte) (consensus.Message, error) {
	r := wire.NewReader(data)
	m := consensus.Message{
		Kind:   consensus.MessageKind(r.Byte()),
		From:   r.Uint(),
		To:     r.Uint(),
		Term:   r.Uint(),
		Prev:   consensus.Position{Index: r.Uint(), Term: r.Uint()},
		Commit: r.Uint(),
		Reject: r.Bool(),
		Force:  r.Bool(),
	}
	for range r.Count() {
		m.Entries = append(m.Entries, consensus.Entry{
			Index: r.Uint(),
			Term:  r.Uint(),
			Kind:  consensus.EntryKind(r.Byte()),
			Data:  r.Bytes(),
		})
	}
	if err := r.Done(); err != nil {
		return consensus.Message{}, err
	}
	return m, checkKinds(m)
}

// checkKinds refuses what a later version could send.
func checkKinds(m consensus.Message) error {
	if m.Kind > consensus.MsgCampaign {
		return wire.ErrMalformed
	}
	for _, entry := range m.Entries {
		if entry.Kind > consensus.EntryMembers {
			return wire.ErrMalformed
		}
	}
	return nil
}
