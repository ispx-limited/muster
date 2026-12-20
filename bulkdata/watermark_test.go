package bulkdata_test

import (
	"testing"
	"time"

	"github.com/ispx-limited/muster/bulkdata"
)

func TestWatermarkResetsPastItsBound(t *testing.T) {
	resets := 0
	w := &bulkdata.Watermark{MaxKeys: 2, ResetLog: func(int) { resets++ }}
	if !w.Advance("a", time.Unix(1, 0)) || !w.Advance("b", time.Unix(1, 0)) {
		t.Fatal("first sightings must advance")
	}
	if w.Advance("a", time.Unix(1, 0)) {
		t.Fatal("an equal time is a repeat")
	}
	if !w.Advance("c", time.Unix(1, 0)) || resets != 1 {
		t.Fatalf("a third key past the bound must reset the map once, resets=%d", resets)
	}
	if !w.Advance("a", time.Unix(1, 0)) {
		t.Fatal("after a reset the old key is new again")
	}
}

func TestAdvanceAllRewindsWhenNothingMovedSince(t *testing.T) {
	var w bulkdata.Watermark
	t1, t2, t3 := time.Unix(10, 0), time.Unix(20, 0), time.Unix(30, 0)
	w.Advance("k", t1)
	fresh, rewind := w.AdvanceAll("k", []time.Time{t2})
	if !fresh[0] {
		t.Fatal("t2 not fresh")
	}
	rewind()
	if !w.Advance("k", t2) {
		t.Fatal("after rewind t2 should be new again")
	}
	// A rewind after a newer report moved the mark does nothing.
	_, rewind = w.AdvanceAll("k", []time.Time{t3})
	w.Advance("k", time.Unix(40, 0))
	rewind()
	if w.Advance("k", t3) {
		t.Fatal("a stale rewind moved the mark back")
	}
	// A first-ever mark rewinds to none.
	_, rewind = w.AdvanceAll("new", []time.Time{t1})
	rewind()
	if !w.Advance("new", t1) {
		t.Fatal("first mark was not removed")
	}
}
