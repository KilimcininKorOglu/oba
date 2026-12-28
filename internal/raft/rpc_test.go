package raft

import (
	"reflect"
	"testing"
)

func TestRequestVoteSerialization(t *testing.T) {
	args := &RequestVoteArgs{
		Term:         5,
		CandidateID:  2,
		LastLogIndex: 100,
		LastLogTerm:  4,
	}

	data := args.Serialize()
	restored, err := DeserializeRequestVoteArgs(data)
	if err != nil {
		t.Fatalf("Deserialize failed: %v", err)
	}

	if restored.Term != args.Term {
		t.Errorf("Term mismatch: got %d, want %d", restored.Term, args.Term)
	}
	if restored.CandidateID != args.CandidateID {
		t.Errorf("CandidateID mismatch: got %d, want %d", restored.CandidateID, args.CandidateID)
	}
	if restored.LastLogIndex != args.LastLogIndex {
		t.Errorf("LastLogIndex mismatch: got %d, want %d", restored.LastLogIndex, args.LastLogIndex)
	}
	if restored.LastLogTerm != args.LastLogTerm {
		t.Errorf("LastLogTerm mismatch: got %d, want %d", restored.LastLogTerm, args.LastLogTerm)
	}
}

func TestRequestVoteReplySerialization(t *testing.T) {
	tests := []struct {
		name        string
		term        uint64
		voteGranted bool
	}{
		{"vote granted", 5, true},
		{"vote denied", 3, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply := &RequestVoteReply{
				Term:        tt.term,
				VoteGranted: tt.voteGranted,
			}

			data := reply.Serialize()
			restored, err := DeserializeRequestVoteReply(data)
			if err != nil {
				t.Fatalf("Deserialize failed: %v", err)
			}

			if restored.Term != reply.Term {
				t.Errorf("Term mismatch")
			}
			if restored.VoteGranted != reply.VoteGranted {
				t.Errorf("VoteGranted mismatch")
			}
		})
	}
}

func TestAppendEntriesSerialization(t *testing.T) {
	args := &AppendEntriesArgs{
		Term:         10,
		LeaderID:     1,
		PrevLogIndex: 50,
		PrevLogTerm:  9,
		LeaderCommit: 45,
		Entries: []*LogEntry{
			{Index: 51, Term: 10, Type: LogEntryCommand, Command: []byte("cmd1")},
			{Index: 52, Term: 10, Type: LogEntryCommand, Command: []byte("cmd2")},
		},
	}

	data := args.Serialize()
	restored, err := DeserializeAppendEntriesArgs(data)
	if err != nil {
		t.Fatalf("Deserialize failed: %v", err)
	}

	if restored.Term != args.Term {
		t.Errorf("Term mismatch")
	}
	if restored.LeaderID != args.LeaderID {
		t.Errorf("LeaderID mismatch")
	}
	if restored.PrevLogIndex != args.PrevLogIndex {
		t.Errorf("PrevLogIndex mismatch")
	}
	if restored.PrevLogTerm != args.PrevLogTerm {
		t.Errorf("PrevLogTerm mismatch")
	}
	if restored.LeaderCommit != args.LeaderCommit {
		t.Errorf("LeaderCommit mismatch")
	}
	if !reflect.DeepEqual(restored.Entries, args.Entries) {
		t.Errorf("restored entries = %+v, want %+v", restored.Entries, args.Entries)
	}
}

func TestAppendEntriesSerializationHeartbeat(t *testing.T) {
	// Heartbeat has no entries
	args := &AppendEntriesArgs{
		Term:         10,
		LeaderID:     1,
		PrevLogIndex: 50,
		PrevLogTerm:  9,
		LeaderCommit: 45,
		Entries:      nil,
	}

	data := args.Serialize()
	restored, err := DeserializeAppendEntriesArgs(data)
	if err != nil {
		t.Fatalf("Deserialize failed: %v", err)
	}

	if len(restored.Entries) != 0 {
		t.Errorf("Heartbeat should have no entries")
	}
}

func TestAppendEntriesReplySerialization(t *testing.T) {
	tests := []struct {
		name          string
		term          uint64
		success       bool
		conflictTerm  uint64
		conflictIndex uint64
	}{
		{"success", 10, true, 0, 0},
		{"conflict", 10, false, 8, 40},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reply := &AppendEntriesReply{
				Term:          tt.term,
				Success:       tt.success,
				ConflictTerm:  tt.conflictTerm,
				ConflictIndex: tt.conflictIndex,
			}

			data := reply.Serialize()
			restored, err := DeserializeAppendEntriesReply(data)
			if err != nil {
				t.Fatalf("Deserialize failed: %v", err)
			}

			if restored.Term != reply.Term {
				t.Errorf("Term mismatch")
			}
			if restored.Success != reply.Success {
				t.Errorf("Success mismatch")
			}
			if restored.ConflictTerm != reply.ConflictTerm {
				t.Errorf("ConflictTerm mismatch")
			}
			if restored.ConflictIndex != reply.ConflictIndex {
				t.Errorf("ConflictIndex mismatch")
			}
		})
	}
}

func TestDeserializeCorruptedData(t *testing.T) {
	shortData := []byte{1, 2, 3}

	_, err := DeserializeRequestVoteArgs(shortData)
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for RequestVoteArgs")
	}

	_, err = DeserializeRequestVoteReply(shortData)
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for RequestVoteReply")
	}

	_, err = DeserializeAppendEntriesArgs(shortData)
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for AppendEntriesArgs")
	}

	_, err = DeserializeAppendEntriesReply(shortData)
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for AppendEntriesReply")
	}

	_, err = DeserializeSnapshotChunk(shortData)
	if err != ErrLogCorrupted {
		t.Errorf("Expected ErrLogCorrupted for SnapshotChunk")
	}

	// A node of an older version answers an unknown message with nothing.
	for _, data := range [][]byte{shortData, nil} {
		if _, err = DeserializeSnapshotChunkReply(data); err != ErrLogCorrupted {
			t.Errorf("Expected ErrLogCorrupted for SnapshotChunkReply of %d bytes", len(data))
		}
	}
}

func TestSnapshotChunkSerialization(t *testing.T) {
	for _, data := range [][]byte{[]byte("part of a snapshot"), {}} {
		chunk := &SnapshotChunk{Term: 15, LeaderID: 1, Index: 100, SnapshotTerm: 14, Size: 4096, Offset: 512, Data: data}
		restored, err := DeserializeSnapshotChunk(chunk.Serialize())
		if err != nil {
			t.Fatalf("Deserialize failed: %v", err)
		}
		if !reflect.DeepEqual(restored, chunk) {
			t.Errorf("restored %+v, want %+v", restored, chunk)
		}
	}

	reply := &SnapshotChunkReply{Term: 15, Next: 512, Installed: true}
	restored, err := DeserializeSnapshotChunkReply(reply.Serialize())
	if err != nil {
		t.Fatalf("Deserialize failed: %v", err)
	}
	if *restored != *reply {
		t.Errorf("restored %+v, want %+v", restored, reply)
	}
}
