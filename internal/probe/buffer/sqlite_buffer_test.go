package buffer

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"smoker/internal/protocol"
)

func TestSQLiteBufferStoreAndForward(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "buffer.db")

	buf, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer buf.Close()

	rtt1 := int32(12400)
	rtt2 := int32(15800)
	now := time.Now().UTC()

	samples := []protocol.SampleRecord{
		{TimestampNs: now.Add(-3 * time.Second).UnixNano(), TargetID: "t1", RTTUs: &rtt1, JitterUs: 100, IsLoss: false},
		{TimestampNs: now.Add(-2 * time.Second).UnixNano(), TargetID: "t1", RTTUs: nil, JitterUs: 0, IsLoss: true},
		{TimestampNs: now.Add(-1 * time.Second).UnixNano(), TargetID: "t1", RTTUs: &rtt2, JitterUs: 3400, IsLoss: false},
	}

	if err := buf.EnqueueSamples(ctx, samples); err != nil {
		t.Fatalf("EnqueueSamples() failed: %v", err)
	}

	cnt, err := buf.CountSamples(ctx)
	if err != nil || cnt != 3 || buf.CachedSampleCount() != 3 {
		t.Fatalf("CountSamples() = %d (cached=%d), %v; want 3", cnt, buf.CachedSampleCount(), err)
	}

	maxID, peeked, err := buf.PeekSamples(ctx, 2)
	if err != nil {
		t.Fatalf("PeekSamples() failed: %v", err)
	}
	if len(peeked) != 2 {
		t.Fatalf("len(peeked) = %d, want 2", len(peeked))
	}
	if !peeked[1].IsLoss || peeked[1].RTTUs != nil {
		t.Fatalf("expected second sample to be loss with nil RTT")
	}

	if err := buf.AckSamplesUpTo(ctx, maxID); err != nil {
		t.Fatalf("AckSamplesUpTo() failed: %v", err)
	}

	if buf.CachedSampleCount() != 1 {
		t.Fatalf("CachedSampleCount() after partial ack = %d; want 1", buf.CachedSampleCount())
	}
	cnt, err = buf.CountSamples(ctx)
	if err != nil || cnt != 1 {
		t.Fatalf("CountSamples() after partial ack = %d, %v; want 1", cnt, err)
	}

	// EnforceRetention removes samples older than maxHours
	old := now.Add(-48 * time.Hour)
	if err := buf.EnqueueSamples(ctx, []protocol.SampleRecord{
		{TimestampNs: old.UnixNano(), TargetID: "t1", RTTUs: &rtt1, IsLoss: false},
	}); err != nil {
		t.Fatalf("Enqueue old sample failed: %v", err)
	}
	if buf.CachedSampleCount() != 2 {
		t.Fatalf("CachedSampleCount() after enqueue old = %d; want 2", buf.CachedSampleCount())
	}
	if err := buf.EnforceRetention(ctx, 24, 100, now); err != nil {
		t.Fatalf("EnforceRetention() failed: %v", err)
	}
	if buf.CachedSampleCount() != 1 {
		t.Fatalf("CachedSampleCount() after retention = %d; want 1", buf.CachedSampleCount())
	}
	cnt, err = buf.CountSamples(ctx)
	if err != nil || cnt != 1 {
		t.Fatalf("CountSamples() after retention = %d, %v; want 1", cnt, err)
	}
}

func TestSQLiteBufferRetentionPreservesLiveRowsWhenFreelistExists(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ringbuffer.db")

	buf, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() failed: %v", err)
	}
	defer buf.Close()

	// Verify PRAGMA auto_vacuum is INCREMENTAL (2).
	var autoVac int
	if err := buf.db.QueryRowContext(ctx, `PRAGMA auto_vacuum;`).Scan(&autoVac); err != nil || autoVac != 2 {
		t.Fatalf("PRAGMA auto_vacuum = %d (err=%v), want 2 (INCREMENTAL)", autoVac, err)
	}

	// Grow the database file well over 1 MB (> 15,000 rows), then ack almost all rows leaving 25 live rows.
	now := time.Now().UTC()
	rtt := int32(9500)
	batch := make([]protocol.SampleRecord, 500)
	for round := 0; round < 35; round++ {
		for i := range batch {
			batch[i] = protocol.SampleRecord{
				TimestampNs: now.Add(-time.Duration(35-round) * time.Second).UnixNano(),
				TargetID:    "11111111-1111-1111-1111-111111111111",
				RTTUs:       &rtt,
				JitterUs:    250,
				IsLoss:      false,
			}
		}
		if err := buf.EnqueueSamples(ctx, batch); err != nil {
			t.Fatalf("EnqueueSamples round %d failed: %v", round, err)
		}
	}

	// Ack all but the newest 25 rows.
	total, err := buf.CountSamples(ctx)
	if err != nil || total != 17500 {
		t.Fatalf("CountSamples = %d (err=%v), want 17500", total, err)
	}
	maxID, _, err := buf.PeekSamples(ctx, 17475)
	if err != nil {
		t.Fatalf("PeekSamples failed: %v", err)
	}
	if err := buf.AckSamplesUpTo(ctx, maxID); err != nil {
		t.Fatalf("AckSamplesUpTo failed: %v", err)
	}

	// Repeated EnforceRetention(maxMB=1) calls must NOT keep deleting the remaining 25 live rows
	// even though the file previously exceeded 1 MB.
	for i := 0; i < 10; i++ {
		if err := buf.EnforceRetention(ctx, 24, 1, now); err != nil {
			t.Fatalf("EnforceRetention iter %d failed: %v", i, err)
		}
	}
	remaining, err := buf.CountSamples(ctx)
	if err != nil || remaining != 25 {
		t.Fatalf("remaining live samples after 10 EnforceRetention cycles = %d (err=%v), want 25", remaining, err)
	}
}
