package raft

import "encoding/binary"

// SnapshotChunk is one part of a snapshot that the leader sends to a follower
// whose next entry is no longer in the log.
type SnapshotChunk struct {
	Term         uint64 // Leader's term
	LeaderID     uint64
	Index        uint64 // The last entry in the snapshot
	SnapshotTerm uint64 // The term of that entry
	Size         uint64 // Size of the whole snapshot
	Offset       uint64 // Position of Data in the snapshot
	Data         []byte
}

// sameSnapshot tells if both chunks are parts of the same snapshot.
func (c *SnapshotChunk) sameSnapshot(other *SnapshotChunk) bool {
	return c.LeaderID == other.LeaderID && c.Index == other.Index &&
		c.SnapshotTerm == other.SnapshotTerm && c.Size == other.Size
}

// Serialize encodes the chunk. The data takes the rest of the message.
func (c *SnapshotChunk) Serialize() []byte {
	buf := make([]byte, 0, 6*8+len(c.Data))
	for _, v := range []uint64{c.Term, c.LeaderID, c.Index, c.SnapshotTerm, c.Size, c.Offset} {
		buf = binary.LittleEndian.AppendUint64(buf, v)
	}
	return append(buf, c.Data...)
}

// DeserializeSnapshotChunk decodes a chunk.
func DeserializeSnapshotChunk(data []byte) (*SnapshotChunk, error) {
	d := decoder{data: data}
	chunk := &SnapshotChunk{
		Term: d.uint64(), LeaderID: d.uint64(), Index: d.uint64(), SnapshotTerm: d.uint64(),
		Size: d.uint64(), Offset: d.uint64(),
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	chunk.Data = d.data
	return chunk, nil
}

// SnapshotChunkReply is the answer to a SnapshotChunk.
type SnapshotChunkReply struct {
	Term      uint64 // Current term, for the leader to update itself
	Next      uint64 // The offset that the follower needs next
	Installed bool   // The follower has the state of the snapshot
}

// Serialize encodes the reply.
func (r *SnapshotChunkReply) Serialize() []byte {
	var e encoder
	e.uint64(r.Term)
	e.uint64(r.Next)
	e.bool(r.Installed)
	return e.buf
}

// DeserializeSnapshotChunkReply decodes the reply. A node of an older version
// answers with an empty message, which is an error.
func DeserializeSnapshotChunkReply(data []byte) (*SnapshotChunkReply, error) {
	d := decoder{data: data}
	reply := &SnapshotChunkReply{Term: d.uint64(), Next: d.uint64(), Installed: d.bool()}
	return reply, d.err()
}
