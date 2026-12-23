package runtime

import (
	"testing"

	"github.com/dhannyell/arasy/scene"
)

func TestRecorderCapturesOnlyKeyframeTicks(t *testing.T) {
	rec := newRecorder(12, 3)

	for tick := uint64(0); tick < 10; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	if got, want := rec.Len(), 4; got != want {
		t.Fatalf("len = %d, want %d", got, want)
	}
	start, end, ok := rec.Range()
	if !ok || start != 0 || end != 9 {
		t.Fatalf("range = %d-%d ok=%v, want 0-9 ok=true", start, end, ok)
	}
	if snap, ok := rec.KeyframeAtOrBefore(8); !ok || snap.tick != 6 {
		t.Fatalf("keyframe before 8 = tick %d ok=%v, want 6 ok=true", snap.tick, ok)
	}
	if _, ok := rec.KeyframeAt(8); ok {
		t.Fatal("unexpected exact keyframe at tick 8")
	}
	if snap, ok := rec.KeyframeAt(9); !ok || snap.tick != 9 {
		t.Fatalf("keyframe at 9 = tick %d ok=%v, want 9 ok=true", snap.tick, ok)
	}
}

func TestRecorderRetainsHistoryWindowByKeyframeCount(t *testing.T) {
	rec := newRecorder(6, 2)

	for tick := uint64(0); tick <= 8; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	if got, want := rec.Len(), 3; got != want {
		t.Fatalf("len = %d, want %d", got, want)
	}
	start, end, ok := rec.Range()
	if !ok || start != 4 || end != 8 {
		t.Fatalf("range = %d-%d ok=%v, want 4-8 ok=true", start, end, ok)
	}
	if snap, ok := rec.KeyframeAtOrBefore(3); !ok || snap.tick != 2 {
		t.Fatalf("keyframe before dense window = tick %d ok=%v, want 2 true", snap.tick, ok)
	}
}

func TestRecorderDropAfterRemovesAbandonedFuture(t *testing.T) {
	rec := newRecorder(12, 2)
	for tick := uint64(0); tick <= 10; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	rec.DropAfter(5)

	start, end, ok := rec.Range()
	if !ok || start != 0 || end != 4 {
		t.Fatalf("range after drop = %d-%d ok=%v, want 0-4 ok=true", start, end, ok)
	}
	if _, ok := rec.KeyframeAtOrBefore(10); !ok {
		t.Fatal("expected retained keyframe at or before 10")
	}
	if snap, _ := rec.KeyframeAtOrBefore(10); snap.tick != 4 {
		t.Fatalf("keyframe before 10 after drop = %d, want 4", snap.tick)
	}
}

func TestRecorderIntervalOneKeepsDenseHistory(t *testing.T) {
	rec := newRecorder(4, 1)
	for tick := uint64(0); tick < 6; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	if got, want := rec.Len(), 4; got != want {
		t.Fatalf("len = %d, want %d", got, want)
	}
	start, end, ok := rec.Range()
	if !ok || start != 2 || end != 5 {
		t.Fatalf("range = %d-%d ok=%v, want 2-5 ok=true", start, end, ok)
	}
}

func TestRecorderEvictionMovesOldestDenseKeyframeToArchive(t *testing.T) {
	rec := newRecorderWithArchiveBudget(4, 1, 16)
	for tick := uint64(0); tick <= 4; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	if got, want := keyframeTicks(rec.keyframes), []uint64{1, 2, 3, 4}; !equalTicks(got, want) {
		t.Fatalf("dense keyframes = %v, want %v", got, want)
	}
	if got, want := keyframeTicks(rec.archive), []uint64{0}; !equalTicks(got, want) {
		t.Fatalf("archive keyframes = %v, want %v", got, want)
	}
}

// The archive must cover the whole session. When it thinned only its older
// half, one hour of play had no keyframe between tick 0 and the last minute.
func TestRecorderArchiveCoversALongSession(t *testing.T) {
	const budget = 8
	for _, forkAt := range []uint64{0, 300} {
		rec := newRecorderWithArchiveBudget(1, 1, budget)
		capture := func(first, last uint64) {
			for tick := first; tick <= last; tick++ {
				rec.Capture(testSnapshot(tick))
			}
		}
		capture(0, 1000)
		if forkAt > 0 {
			rec.DropAfter(forkAt)
			capture(forkAt+1, 1000)
		}

		ticks := append(keyframeTicks(rec.archive), 1000)
		if len(rec.archive) > budget || ticks[0] != 0 {
			t.Fatalf("fork at %d: archive = %v, want at most %d keyframes from tick 0", forkAt, ticks, budget)
		}
		const widest = 2 * 1000 / budget
		for i := range len(ticks) - 1 {
			if gap := ticks[i+1] - ticks[i]; gap > widest {
				t.Errorf("fork at %d: no keyframe for %d ticks in %v, want at most %d", forkAt, gap, ticks, widest)
			}
		}
	}
}

func TestRecorderFindsArchivedKeyframes(t *testing.T) {
	rec := newRecorderWithArchiveBudget(2, 1, 16)
	for tick := uint64(2); tick <= 5; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	if snap, ok := rec.KeyframeAtOrBefore(3); !ok || snap.tick != 3 {
		t.Fatalf("archived keyframe before 3 = tick %d ok=%v, want 3 true", snap.tick, ok)
	}
	if snap, ok := rec.KeyframeAt(2); !ok || snap.tick != 2 {
		t.Fatalf("archived exact keyframe = tick %d ok=%v, want 2 true", snap.tick, ok)
	}
	if _, ok := rec.KeyframeAtOrBefore(1); ok {
		t.Fatal("unexpected keyframe before archive start")
	}
}

func TestRecorderDropAfterTruncatesArchive(t *testing.T) {
	rec := newRecorderWithArchiveBudget(2, 1, 16)
	for tick := uint64(0); tick <= 5; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	rec.DropAfter(2)
	if got, want := keyframeTicks(rec.archive), []uint64{0, 1, 2}; !equalTicks(got, want) {
		t.Fatalf("archive after drop = %v, want %v", got, want)
	}
	if got := len(rec.keyframes); got != 0 {
		t.Fatalf("dense keyframes after archive drop = %d, want 0", got)
	}
}

func TestRecorderNegativeArchiveBudgetDisablesArchive(t *testing.T) {
	rec := newRecorderWithArchiveBudget(2, 1, -1)
	for tick := uint64(0); tick <= 5; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	if got := len(rec.archive); got != 0 {
		t.Fatalf("archive length = %d, want 0", got)
	}
	if _, ok := rec.KeyframeAtOrBefore(3); ok {
		t.Fatal("unexpected keyframe before dense window with archive disabled")
	}
}

func TestRecorderClearClearsDenseAndArchivedKeyframes(t *testing.T) {
	rec := newRecorderWithArchiveBudget(2, 1, 16)
	for tick := uint64(0); tick <= 5; tick++ {
		rec.Capture(testSnapshot(tick))
	}

	rec.Clear()
	if got := len(rec.keyframes); got != 0 {
		t.Fatalf("dense keyframe length after clear = %d, want 0", got)
	}
	if got := len(rec.archive); got != 0 {
		t.Fatalf("archive keyframe length after clear = %d, want 0", got)
	}
}

func keyframeTicks(keyframes []driverSnapshot) []uint64 {
	ticks := make([]uint64, len(keyframes))
	for i, keyframe := range keyframes {
		ticks[i] = keyframe.tick
	}
	return ticks
}

func equalTicks(got, want []uint64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func testSnapshot(tick uint64) driverSnapshot {
	return driverSnapshot{
		world: scene.NewWorld(),
		input: newDriverInput(nil).Snapshot(),
		tick:  tick,
	}
}
