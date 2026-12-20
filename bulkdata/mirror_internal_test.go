package bulkdata

import (
	"bytes"
	"runtime"
	"testing"
)

// With nothing sending, the queue holds the newest reports that fit and
// drops the oldest.
func TestTheQueueDropsTheOldestWhenFull(t *testing.T) {
	m := &Mirror{URL: "http://unused.invalid", MaxQueueBytes: 100}
	for i := byte(0); i < 5; i++ {
		m.Offer(bytes.Repeat([]byte{'a' + i}, 40), Device{}, "reflex", "")
	}
	if m.bytes != 80 || len(m.queue) != 2 {
		t.Fatalf("queue %d reports, %d bytes", len(m.queue), m.bytes)
	}
	if m.queue[0].body[0] != 'd' || m.queue[1].body[0] != 'e' {
		t.Errorf("kept %c and %c, want the newest two", m.queue[0].body[0], m.queue[1].body[0])
	}
	// A report bigger than the whole queue is dropped on its own.
	m.Offer(bytes.Repeat([]byte{'z'}, 101), Device{}, "reflex", "")
	if len(m.queue) != 2 {
		t.Errorf("an oversized report changed the queue")
	}
}

// What the mirror costs when its target never answers: the queue, and
// nothing more. 200 MiB offered must leave the heap within the default
// queue bound and some slack.
func TestTheMirrorsMemoryIsBounded(t *testing.T) {
	m := &Mirror{URL: "http://unused.invalid"}
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < 200*16; i++ {
		m.Offer(make([]byte, 64<<10), Device{}, "reflex", "")
	}
	runtime.GC()
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	grew := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("200 MiB offered: queue %d bytes in %d reports, heap grew %d KiB", m.bytes, len(m.queue), grew>>10)
	if m.bytes > DefaultMirrorQueueBytes {
		t.Errorf("queue holds %d bytes, bound is %d", m.bytes, DefaultMirrorQueueBytes)
	}
	if grew > DefaultMirrorQueueBytes+(2<<20) {
		t.Errorf("heap grew %d bytes for a queue bounded at %d", grew, DefaultMirrorQueueBytes)
	}
}
