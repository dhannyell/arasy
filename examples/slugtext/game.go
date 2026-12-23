// Package slugtext compares the glyph strategies of DrawText, one in each column.
// The last line shows the difference: a Transform stretches the bitmap of the glyph
// atlas, but outlines stay sharp. GlyphAuto uses outlines for that line.
package slugtext

import (
	"github.com/dhannyell/arasy/dmath"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/render"
	"github.com/dhannyell/arasy/runtime"
)

const (
	worldWidth, worldHeight = 1280.0, 720.0

	zoomTextSize     = 12.0
	minZoom, maxZoom = 1.0, 6.0

	retainedLabels render.TextBatchID = 1
)

// columns holds the X and the title of the scene of each strategy.
var columns = []struct {
	x        float64
	title    string
	strategy render.GlyphStrategy
}{
	{30, "GlyphAtlas", render.GlyphAtlas},
	{445, "GlyphAuto", render.GlyphAuto},
	{860, "GlyphSlug", render.GlyphSlug},
}

// Game draws one scene for each glyph strategy.
type Game struct{}

// Setup returns the camera of the scene.
func (*Game) Setup() runtime.Config {
	screen := math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: worldWidth, Y: worldHeight})
	return runtime.Config{
		Camera:               render.Camera{World: screen, Viewport: screen},
		Clear:                render.RGBA(0.1, 0.16, 0.28, 1),
		SimulationHz:         60,
		DisableDefaultSplash: true,
	}
}

// Init publishes the labels of the retained batch once. The renderer packs them
// again only if the content, the camera, or the glyph storage changes.
func (*Game) Init(ctx *runtime.UpdateContext) {
	labels := make([]render.TextLabel, len(columns))
	for i, c := range columns {
		labels[i] = render.TextLabel{
			Position: math2d.Vec2{X: c.x, Y: 520},
			Text:     "A retained batch",
			Size:     36,
			Color:    render.RGBA(0.5, 0.9, 1, 1),
			Strategy: c.strategy,
		}
	}
	ctx.Batches.UpdateText(retainedLabels, labels)
}

// Update has no state to change.
func (*Game) Update(*runtime.UpdateContext, float64) {}

// Render draws the columns.
func (*Game) Render(ctx *runtime.RenderContext) []render.Command {
	var commands []render.Command
	for _, c := range columns {
		commands = column(c.x, c.title, c.strategy, ctx.Time, commands)
	}
	commands = append(commands, render.DrawTextBatch{Batch: retainedLabels})
	return append(commands, render.PostChain{Effects: []render.PostEffect{
		render.Vignette{Color: render.RGBA(0, 0, 0, 1), Strength: 0.35, Softness: 0.7},
	}})
}

// column appends the scene of one strategy at x.
func column(x float64, title string, strategy render.GlyphStrategy, time float64, dst []render.Command) []render.Command {
	draw := func(text string, y, size float64, color render.Color) render.DrawText {
		return render.DrawText{
			Position: math2d.Vec2{X: x, Y: y}, Text: text, Size: size, Color: color, Strategy: strategy,
		}
	}
	white := render.RGBA(1, 1, 1, 1)

	additive := draw("Additive over a rect", 280, 30, render.RGBA(0.9, 0.5, 0.2, 0.9))
	additive.BlendMode = render.BlendAdditive

	clipped := draw("A clip cuts this line", 360, 30, white)
	clipped.Clip = math2d.NewRect(math2d.Vec2{X: x + 60, Y: 338}, math2d.Vec2{X: 260, Y: 15})

	rotated := draw("Rotation", 440, 36, white)
	rotated.Rotation = 0.12

	zoomed := draw("Zoom text", 640, zoomTextSize, white)
	zoom := minZoom + (maxZoom-minZoom)*(1-dmath.Cos(time))/2
	zoomed.Transform = math2d.Scale(math2d.Vec2{X: zoom, Y: zoom}).About(zoomed.Position)

	return append(dst,
		draw(title, 60, 28, render.RGBA(1, 0.8, 0.3, 1)),
		draw("Small text at 14 units: sphinx of black quartz", 100, 14, white),
		draw("Half alpha", 170, 48, render.RGBA(1, 1, 1, 0.5)),
		render.DrawRect{
			Rect: math2d.NewRect(math2d.Vec2{X: x, Y: 245}, math2d.Vec2{X: 300, Y: 50}),
			Fill: render.RGBA(0.25, 0.3, 0.45, 1),
		},
		additive,
		clipped,
		rotated,
		zoomed,
	)
}
