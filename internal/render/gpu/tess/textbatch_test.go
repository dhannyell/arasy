package tess

import (
	"testing"

	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
)

func customTextAtlas(font render.FontID, px int) *Atlas {
	glyph := Glyph{Advance: 9, Width: 8, Height: 10, OffsetX: 1, OffsetY: -9, index: 0}
	return &Atlas{
		Key:         AtlasKey{Font: font, PX: px},
		Glyphs:      map[rune]Glyph{'A': glyph, '?': glyph},
		asciiGlyphs: indexedASCIIGlyphs(map[rune]Glyph{'A': glyph, '?': glyph}),
		coverage:    map[rune]struct{}{'A': {}},
		metrics:     []textGlyphMetric{metricForGlyph(glyph)},
		Ascent:      9,
		Height:      10,
	}
}

func textBatchLabel(font render.FontID, text string) render.TextLabel {
	return render.TextLabel{
		Position: math2d.Vec2{X: 50, Y: 50}, Text: text, Size: 10, Font: font,
		Color: render.RGBA(1, 1, 1, 1),
	}
}

func TestPlanTextBatchBoundsMatchShaderCorners(t *testing.T) {
	custom := customTextAtlas(1, 10)
	plan := PlanTextBatch(nil, testCamera(), 100, 100, []render.TextLabel{textBatchLabel(1, "A")}, func(render.FontID, int) *Atlas {
		return custom
	})

	if len(plan.Ranges) != 1 || plan.Ranges[0].Key != custom.Key || plan.Ranges[0].Start != 0 || plan.Ranges[0].Count != 1 {
		t.Fatalf("ranges = %+v, want one range covering the single glyph", plan.Ranges)
	}
	if !plan.HasBounds {
		t.Fatal("HasBounds = false, want true for one visible glyph")
	}
	want := math2d.Rect{Min: math2d.Vec2{X: 51, Y: 41}, Max: math2d.Vec2{X: 59, Y: 51}}
	if plan.Bounds != want {
		t.Fatalf("bounds = %+v, want %+v", plan.Bounds, want)
	}
	if len(plan.Glyphs) != TextGlyphStride || len(plan.Labels) != TextLabelStride {
		t.Fatalf("glyphs = %d bytes labels = %d bytes, want one record each", len(plan.Glyphs), len(plan.Labels))
	}
}

func TestPlanTextBatchAnchorUsesWorldToScreenUnderView(t *testing.T) {
	camera := testCamera()
	camera.View = math2d.Affine{A: 1, C: -1, B: 0.5, D: 0.5}
	position := math2d.Vec2{X: 60, Y: 30}
	plan := PlanTextBatch(nil, camera, 100, 100, []render.TextLabel{{
		Position: position,
		Text:     "A",
		Size:     10,
		Font:     1,
		Color:    render.RGBA(1, 1, 1, 1),
	}}, func(render.FontID, int) *Atlas {
		return customTextAtlas(1, 10)
	})

	if len(plan.Labels) != TextLabelStride {
		t.Fatalf("label stream length = %d, want %d", len(plan.Labels), TextLabelStride)
	}
	label := decodeTextLabel(t, plan.Labels, 0)
	want := camera.WorldToScreen(position)
	assertFloat32(t, label.position[0], float32(want.X))
	assertFloat32(t, label.position[1], float32(want.Y))
	if label.transformAB != [2]float32{1, 0} || label.transformCD != [2]float32{0, 1} {
		t.Fatalf("glyph transform = %v/%v, want screen-space billboard", label.transformAB, label.transformCD)
	}
}

func TestPlanTextBatchGroupsOnlyConsecutiveSameAtlas(t *testing.T) {
	builtin := NewAtlas()
	custom := customTextAtlas(1, 10)
	resolve := func(font render.FontID, px int) *Atlas {
		if font == 0 {
			return builtin
		}
		return custom
	}
	labels := []render.TextLabel{
		textBatchLabel(0, "A"),
		textBatchLabel(1, "A"),
		textBatchLabel(0, "A"),
	}
	plan := PlanTextBatch(nil, testCamera(), 100, 100, labels, resolve)

	want := []TextBatchRange{
		{Key: builtin.Key, Start: 0, Count: 1},
		{Key: custom.Key, Start: 1, Count: 1},
		{Key: builtin.Key, Start: 2, Count: 1},
	}
	if len(plan.Ranges) != len(want) {
		t.Fatalf("ranges = %+v, want %+v (builtin/custom/builtin never merge across a different atlas)", plan.Ranges, want)
	}
	for i, w := range want {
		if plan.Ranges[i] != w {
			t.Fatalf("range %d = %+v, want %+v", i, plan.Ranges[i], w)
		}
	}
	if len(plan.Atlases) != 2 || plan.Atlases[builtin.Key] != builtin || plan.Atlases[custom.Key] != custom {
		t.Fatalf("atlases = %+v, want both keys resolved to their exact pointers", plan.Atlases)
	}
}

func TestPlanTextBatchSkippedLabelMergesSurroundingRange(t *testing.T) {
	builtin := NewAtlas()
	resolve := func(font render.FontID, px int) *Atlas {
		if font == 0 {
			return builtin
		}
		return nil // unresolvable font: the label contributes no records
	}
	labels := []render.TextLabel{
		textBatchLabel(0, "A"),
		textBatchLabel(2, "A"), // resolve fails, skipped entirely
		textBatchLabel(0, "A"),
	}
	plan := PlanTextBatch(nil, testCamera(), 100, 100, labels, resolve)

	if len(plan.Ranges) != 1 || plan.Ranges[0].Count != 2 {
		t.Fatalf("ranges = %+v, want one merged range of 2 glyphs (the skipped label leaves no gap)", plan.Ranges)
	}
}

func TestPlanTextBatchEmptyInputs(t *testing.T) {
	if plan := PlanTextBatch(nil, testCamera(), 100, 100, nil, func(render.FontID, int) *Atlas { return NewAtlas() }); plan.HasBounds || len(plan.Ranges) != 0 {
		t.Fatalf("empty labels plan = %+v, want zero content", plan)
	}
	if plan := PlanTextBatch(nil, testCamera(), 100, 100, []render.TextLabel{textBatchLabel(0, "A")}, nil); plan.HasBounds || len(plan.Ranges) != 0 {
		t.Fatalf("nil resolve plan = %+v, want zero content", plan)
	}
}

func TestPlanTextBatchDegeneratePixelSizeSkipsLabel(t *testing.T) {
	degenerate := render.Camera{} // zero World/Viewport: WorldScalarToScreen returns 0
	plan := PlanTextBatch(nil, degenerate, 0, 0, []render.TextLabel{textBatchLabel(0, "A")}, func(render.FontID, int) *Atlas { return NewAtlas() })
	if plan.HasBounds || len(plan.Ranges) != 0 {
		t.Fatalf("degenerate-camera plan = %+v, want zero content (px <= 0 skips the label)", plan)
	}
}

func TestTextBatchCoverageAggregatesRunesPerKey(t *testing.T) {
	labels := []render.TextLabel{
		textBatchLabel(0, "ça"), // font 0 included: the embedded default font grows dynamically
		textBatchLabel(1, "AB"),
		textBatchLabel(1, "BC"),
		textBatchLabel(2, "Z"),
	}
	coverage := TextBatchCoverage(nil, testCamera(), 100, 100, labels)

	if len(coverage) != 3 {
		t.Fatalf("coverage keys = %d, want 3 (fonts 0, 1 and 2)", len(coverage))
	}
	key0 := AtlasKey{Font: 0, PX: 10}
	set0, ok := coverage[key0]
	if !ok || len(set0) != 2 {
		t.Fatalf("coverage[%+v] = %v, want the union {ç,a}", key0, set0)
	}
	for _, r := range []rune{'ç', 'a'} {
		if _, ok := set0[r]; !ok {
			t.Fatalf("coverage[%+v] missing rune %q", key0, r)
		}
	}
	key1 := AtlasKey{Font: 1, PX: 10}
	set1, ok := coverage[key1]
	if !ok || len(set1) != 3 {
		t.Fatalf("coverage[%+v] = %v, want the union {A,B,C}", key1, set1)
	}
	for _, r := range []rune{'A', 'B', 'C'} {
		if _, ok := set1[r]; !ok {
			t.Fatalf("coverage[%+v] missing rune %q", key1, r)
		}
	}
	key2 := AtlasKey{Font: 2, PX: 10}
	if set2, ok := coverage[key2]; !ok || len(set2) != 1 {
		t.Fatalf("coverage[%+v] = %v, want {Z}", key2, set2)
	}
}

func TestTextBatchCoverageEmptyWhenTextless(t *testing.T) {
	labels := []render.TextLabel{{Font: 0, Text: "", Size: 10}, {Font: 1, Text: "", Size: 10}}
	if coverage := TextBatchCoverage(nil, testCamera(), 100, 100, labels); coverage != nil {
		t.Fatalf("coverage = %v, want nil", coverage)
	}
}

func TestTextPixelSizeCapsOversizedAtlases(t *testing.T) {
	camera := render.Camera{
		World:    math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 100, Y: 100}),
		Viewport: math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 10_000, Y: 10_000}),
		Aspect:   render.AspectFit,
	}
	coverage := TextBatchCoverage(nil, camera, 10_000, 10_000, []render.TextLabel{
		{Font: 1, Text: "large", Size: 10},
	})
	key := AtlasKey{Font: 1, PX: maxAtlasPixelSize}
	if _, ok := coverage[key]; !ok {
		t.Fatalf("coverage keys = %v, want capped key %+v", coverage, key)
	}
}

// fakeSlug appends one record for each byte of the text.
type fakeSlug struct{ font render.FontID }

func (f fakeSlug) Has(font render.FontID) bool { return font == f.font }

func (fakeSlug) AppendInstances(dst []byte, cmd render.DrawText, _ render.Camera, _, _ math2d.Vec2) ([]byte, math2d.Rect) {
	dst = append(dst, make([]byte, len(cmd.Text)*SlugInstanceStride)...)
	return dst, math2d.NewRect(cmd.Position, math2d.Vec2{X: 10, Y: 10})
}

// The ranges must keep the painter order of the labels.
func TestPlanTextBatchKeepsSlugAndAtlasOrder(t *testing.T) {
	const slugFont, atlasFont render.FontID = 1, 2
	slugLabel := func(s string) render.TextLabel {
		l := textBatchLabel(slugFont, s)
		l.Strategy = render.GlyphSlug
		return l
	}
	labels := []render.TextLabel{slugLabel("AA"), textBatchLabel(atlasFont, "A"), slugLabel("A"), slugLabel("AAA")}
	cam := testCamera()
	slug := fakeSlug{font: slugFont}

	coverage := TextBatchCoverage(slug, cam, 100, 100, labels)
	if len(coverage) != 1 {
		t.Fatalf("coverage has %d atlases, want only the atlas label", len(coverage))
	}
	plan := PlanTextBatch(slug, cam, 100, 100, labels, customTextAtlas)
	want := []struct {
		slug         bool
		start, count int
	}{{true, 0, 2}, {false, 0, 1}, {true, 2, 4}}
	if len(plan.Ranges) != len(want) {
		t.Fatalf("got %d ranges, want %d: %+v", len(plan.Ranges), len(want), plan.Ranges)
	}
	for i, w := range want {
		r := plan.Ranges[i]
		if r.Slug != w.slug || r.Start != w.start || r.Count != w.count {
			t.Errorf("range %d: got %+v, want %+v", i, r, w)
		}
	}
	if got := len(plan.SlugInstances) / SlugInstanceStride; got != 6 {
		t.Errorf("got %d Slug records, want 6", got)
	}
}

func TestDrawsSlug(t *testing.T) {
	const font render.FontID = 1
	base := render.DrawText{Text: "A", Size: 64, Font: font}
	with := func(change func(*render.DrawText)) render.DrawText {
		c := base
		change(&c)
		return c
	}
	zoomed := testCamera()
	zoomed.World.Max = zoomed.World.Min.Add(zoomed.World.Max.Sub(zoomed.World.Min).Mul(0.5))
	cases := []struct {
		name string
		cam  render.Camera
		cmd  render.DrawText
		want bool
	}{
		{"auto small", testCamera(), base, false},
		{"auto float error", testCamera(), with(func(c *render.DrawText) { c.Size = 64 + 1e-9 }), false},
		{"auto large", testCamera(), with(func(c *render.DrawText) { c.Size = 65 }), true},
		{"auto zoomed", zoomed, base, true},
		{"auto rotated", testCamera(), with(func(c *render.DrawText) { c.Rotation = 0.1 }), true},
		{"auto moved", testCamera(), with(func(c *render.DrawText) { c.Transform = math2d.Affine{A: 1, D: 1, E: 5} }), false},
		{"auto scaled", testCamera(), with(func(c *render.DrawText) { c.Transform = math2d.Affine{A: 2, D: 2} }), true},
		{"auto unknown font", testCamera(), with(func(c *render.DrawText) { c.Size, c.Font = 65, 2 }), false},
		{"atlas large", testCamera(), with(func(c *render.DrawText) { c.Size, c.Strategy = 65, render.GlyphAtlas }), false},
		{"slug small", testCamera(), with(func(c *render.DrawText) { c.Strategy = render.GlyphSlug }), true},
	}
	for _, c := range cases {
		if got := DrawsSlug(fakeSlug{font: font}, c.cam, c.cmd); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
		if DrawsSlug(nil, c.cam, c.cmd) {
			t.Errorf("%s: a host without outlines must use the atlas", c.name)
		}
	}
}

func TestCurrentTextBatchProjKeyChangesWithCameraOrCanvas(t *testing.T) {
	cam := render.Camera{
		World:    math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 100, Y: 100}),
		Viewport: math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 100, Y: 100}),
	}
	base := CurrentTextBatchProjKey(cam, 800, 600)
	if again := CurrentTextBatchProjKey(cam, 800, 600); again != base {
		t.Fatal("identical camera and canvas must produce an identical projection key")
	}
	if resized := CurrentTextBatchProjKey(cam, 801, 600); resized == base {
		t.Fatal("canvas resize must change the projection key")
	}
	zoomed := cam
	zoomed.World = math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 50, Y: 50})
	if changed := CurrentTextBatchProjKey(zoomed, 800, 600); changed == base {
		t.Fatal("camera world change must change the projection key")
	}
}

func TestTextBatchScreenViewNoClipIsCanvasRect(t *testing.T) {
	cam := render.Camera{
		World:    math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 100, Y: 100}),
		Viewport: math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 100, Y: 100}),
	}
	view, ok := TextBatchScreenView(cam, 320, 240, math2d.Rect{})
	if !ok {
		t.Fatal("ok = false, want true for a positive-area canvas")
	}
	want := math2d.Rect{Max: math2d.Vec2{X: 320, Y: 240}}
	if view != want {
		t.Fatalf("view = %+v, want %+v", view, want)
	}
}

func TestTextBatchScreenViewClipTightensCanvasRect(t *testing.T) {
	cam := render.Camera{
		World:    math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 100, Y: 100}),
		Viewport: math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 200, Y: 200}), // 2x world->screen scale
	}
	clip := math2d.NewRect(math2d.Vec2{X: 10, Y: 10}, math2d.Vec2{X: 20, Y: 20}) // world (10,10)-(30,30)
	view, ok := TextBatchScreenView(cam, 400, 400, clip)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	want := math2d.Rect{Min: math2d.Vec2{X: 20, Y: 20}, Max: math2d.Vec2{X: 60, Y: 60}}
	if view != want {
		t.Fatalf("view = %+v, want %+v (clip projected to screen and clamped to the canvas)", view, want)
	}
}

func TestTextBatchScreenViewDegenerateCanvas(t *testing.T) {
	if _, ok := TextBatchScreenView(render.Camera{}, 0, 0, math2d.Rect{}); ok {
		t.Fatal("ok = true, want false for a zero-size canvas")
	}
}

func drawTextBatchCmd(id render.TextBatchID) render.DrawTextBatch {
	return render.DrawTextBatch{Batch: id}
}

func TestCollectTextBatchIDsDedupesInFirstAppearanceOrder(t *testing.T) {
	commands := []render.Command{
		drawTextBatchCmd(3),
		render.DrawRect{},
		drawTextBatchCmd(1),
		drawTextBatchCmd(3),
		drawTextBatchCmd(2),
	}
	got := CollectTextBatchIDs(nil, commands)
	want := []render.TextBatchID{3, 1, 2}
	if len(got) != len(want) {
		t.Fatalf("ids = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ids = %v, want %v", got, want)
		}
	}
}

func TestCollectTextBatchIDsEmptyWhenNoneReferenced(t *testing.T) {
	if ids := CollectTextBatchIDs(nil, []render.Command{render.DrawRect{}}); ids != nil {
		t.Fatalf("ids = %v, want nil", ids)
	}
}
