package main

import (
	"context"
	"testing"
)

// A new local chat restarts event seqs at 1; its first messages must still be
// picked up for Hark (regression: they were swallowed by the old cursor).
func TestForwardAfterNewConversation(t *testing.T) {
	t.Setenv("HARKMCP_HOME", t.TempDir())
	a := &App{cfg: &Config{}, bridge: NewBridge()}
	for i := 0; i < 3; i++ {
		a.bridge.Add(Event{Role: "user", Text: "old"})
	}
	a.hark = newHarkLink(a)
	if a.hark.notifiedUpTo != 3 {
		t.Fatalf("start cursor = %d, want 3", a.hark.notifiedUpTo)
	}
	a.bridge.NewConversation()
	a.hark.ConversationChanged()
	a.bridge.Add(Event{Role: "user", Text: "first in new chat"})
	a.hark.forward(context.Background()) // no account: records what it would send
	if a.hark.notifiedUpTo != 1 {
		t.Fatalf("new chat's first message not picked up (cursor %d)", a.hark.notifiedUpTo)
	}
}

// Safety net: an epoch change the link wasn't told about still resets the cursor.
func TestForwardEpochSafetyNet(t *testing.T) {
	t.Setenv("HARKMCP_HOME", t.TempDir())
	a := &App{cfg: &Config{}, bridge: NewBridge()}
	a.bridge.Add(Event{Role: "user", Text: "a"})
	a.bridge.Add(Event{Role: "user", Text: "b"})
	a.hark = newHarkLink(a)
	a.bridge.NewConversation()
	a.bridge.Add(Event{Role: "user", Text: "c"})
	a.hark.forward(context.Background())
	if a.hark.notifiedUpTo != 1 {
		t.Fatalf("cursor %d, want 1", a.hark.notifiedUpTo)
	}
}
