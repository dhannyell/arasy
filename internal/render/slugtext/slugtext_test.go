package slugtext_test

import (
	"errors"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	slug "github.com/dhannyell/go-slug"
	"golang.org/x/image/font/gofont/goregular"

	"github.com/dhannyell/arasy/asset/typeface"
	"github.com/dhannyell/arasy/internal/render/gpu/tess"
	"github.com/dhannyell/arasy/internal/render/slugcore"
	"github.com/dhannyell/arasy/internal/render/slugtext"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
)

// A full Pack must keep the frame's entries valid, and recover in the next frame.
func TestFullPackResetsAtEndOfFrame(t *testing.T) {
	face, err := typeface.Parse(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	e := slugtext.New(func(render.FontID) *typeface.Face { return face })
	cmd := render.DrawText{Text: "abc", Size: 16, Font: 1, Color: render.RGBA(1, 1, 1, 1)}
	cam := render.Camera{}
	glyphs, err := e.Append(nil, cmd, cam)
	if err != nil || len(glyphs) != 3 {
		t.Fatalf("Append = %d glyphs, %v", len(glyphs), err)
	}
	generation := e.Pack().Generation()

	e.Pack().MaxBytes = e.Pack().Size()
	cmd.Text = "xyz"
	if _, err = e.Append(nil, cmd, cam); !errors.Is(err, slug.ErrPackFull) {
		t.Fatalf("Append over the limit = %v", err)
	}
	if e.Pack().Generation() != generation {
		t.Fatal("the Pack reset in the frame that still uses its entries")
	}

	e.EndFrame()
	if e.Pack().Generation() == generation {
		t.Fatal("EndFrame did not reset the full Pack")
	}
	if _, err = e.Append(nil, cmd, cam); err != nil {
		t.Fatalf("Append after the reset = %v", err)
	}
}

func TestUnknownFontReportsNoFont(t *testing.T) {
	e := slugtext.New(nil)
	cmd := render.DrawText{Text: "abc", Size: 16, Font: 7, Color: render.RGBA(1, 1, 1, 1)}
	if _, err := e.Append(nil, cmd, render.Camera{}); !errors.Is(err, slugcore.ErrNoFont) {
		t.Fatalf("Append = %v", err)
	}
}

// GlyphAuto can change between the atlas and Slug in each frame, so the text must
// stay in the same place.
func TestAutoKeepsAtlasLayout(t *testing.T) {
	face, err := typeface.Parse(goregular.TTF)
	if err != nil {
		t.Fatal(err)
	}
	e := slugtext.New(func(render.FontID) *typeface.Face { return face })
	screen := math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 2000, Y: 400})
	cam := render.Camera{World: screen, Viewport: screen}
	bounds := func(t *testing.T, label render.TextLabel) math2d.Rect {
		t.Helper()
		plan := tess.PlanTextBatch(e, cam, 2000, 400, []render.TextLabel{label}, func(font render.FontID, px int) *tess.Atlas {
			runes := []rune(label.Text)
			atlas, err := tess.NewAtlasForFace(font, px, face, runes)
			if font == 0 {
				atlas, err = tess.NewDefaultFaceAtlas(px, typeface.DefaultFace(), runes)
			}
			if err != nil {
				t.Fatal(err)
			}
			return atlas
		})
		if want := label.Strategy == render.GlyphAuto; len(plan.Ranges) != 1 || plan.Ranges[0].Slug != want {
			t.Fatalf("ranges = %+v, want one with Slug %v", plan.Ranges, want)
		}
		return plan.Bounds
	}
	base := render.TextLabel{
		Position: math2d.Vec2{X: 1000, Y: 200}, Text: "AVATAR Hamburg", Size: 80, Font: 1, Color: render.RGBA(1, 1, 1, 1),
	}
	cases := map[string]func(*render.TextLabel){
		"font":         func(*render.TextLabel) {},
		"font center":  func(l *render.TextLabel) { l.Align, l.Baseline = render.AlignCenter, render.BaselineMiddle },
		"font missing": func(l *render.TextLabel) { l.Text = "A\U0001F600\nB" },
		"default":      func(l *render.TextLabel) { l.Font = 0 },
		"default end":  func(l *render.TextLabel) { l.Font, l.Align, l.Baseline = 0, render.AlignRight, render.BaselineBottom },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			label := base
			change(&label)
			label.Strategy = render.GlyphAtlas
			want := bounds(t, label)
			label.Strategy = render.GlyphAuto
			got := bounds(t, label)
			const edge = 3 // pixels: the two paths pad the glyph boxes differently
			for _, d := range []float64{want.Min.X - got.Min.X, want.Min.Y - got.Min.Y, want.Max.X - got.Max.X, want.Max.Y - got.Max.Y} {
				if math.Abs(d) > edge {
					t.Fatalf("bounds: atlas %v, slug %v", want, got)
				}
			}
		})
	}
}

// GlyphOutlines exists to keep the text shaper out of a game that does not set it.
func TestHostsDoNotLinkTextShaper(t *testing.T) {
	cases := []struct{ goos, goarch, pkg string }{
		{runtime.GOOS, runtime.GOARCH, "github.com/dhannyell/arasy/platform/native"},
		{runtime.GOOS, runtime.GOARCH, "github.com/dhannyell/arasy/platform/raster"},
		{"js", "wasm", "github.com/dhannyell/arasy/platform/wasm"},
	}
	for _, c := range cases {
		cmd := exec.Command("go", "list", "-deps", c.pkg)
		cmd.Env = append(os.Environ(), "GOOS="+c.goos, "GOARCH="+c.goarch)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list %s: %v\n%s", c.pkg, err, stderr.String())
		}
		if strings.Contains(string(out), "go-slug/text") {
			t.Errorf("%s links go-slug/text", c.pkg)
		}
	}
}
