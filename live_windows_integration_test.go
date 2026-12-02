//go:build windows

package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestLiveSelectionIntegration(t *testing.T) {
	if os.Getenv("FLM_LIVE_TEST") == "" {
		t.Skip("set FLM_LIVE_TEST=1 with FL Studio and loopMIDI running")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	reply, err := receiveSelection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if reply.session == nil || reply.session.End <= reply.session.Start || !reply.done || len(reply.records) != 2 {
		t.Fatalf("invalid selection reply: session=%+v complete=%t records=%d", reply.session, reply.done, len(reply.records))
	}
	t.Logf("selection=%d..%d ppq=%d records=%d", reply.session.Start, reply.session.End, reply.session.PPQ, len(reply.records))
}
