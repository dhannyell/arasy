// Package meshbench measures frames with many 3D objects. Each object is one
// DrawMesh command, so the results include the command list, the grouping, the
// upload and the 3D pass.
package meshbench

import (
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/dhannyell/arasy/input"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
	"github.com/dhannyell/arasy/runtime"
)

const (
	// DefaultCount is the number of objects at the start.
	DefaultCount = 1000

	minCount  = 10
	maxCount  = 100_000
	countStep = 10

	objectLayer = 0
	hudLayer    = 10

	spacing    = 1.6 // distance between neighbors
	objectSize = 0.9
	spinSpeed  = 1.0 // radians per second
	cameraFOV  = math.Pi / 4
	cameraNear = 0.1

	hudMargin   = 24.0
	hudTextSize = 22.0
	hudLine     = 30.0
)

// Stats holds the measurements of the host for the latest frames.
type Stats struct {
	FPS            float64
	FrameTime, P99 time.Duration
	// CPURender includes Pack, Upload and Encode.
	CPURender, Pack, Upload, Encode time.Duration
	// GPURender is valid only when HasGPU is true.
	GPURender time.Duration
	HasGPU    bool
}

// Game draws a cube of spinning boxes and spheres.
type Game struct {
	count int
	log   *slog.Logger
	stats Stats
}

// NewGame creates the benchmark with count objects. It writes the
// measurements of each host report to log.
func NewGame(count int, log *slog.Logger) *Game {
	return &Game{count: min(max(count, 1), maxCount), log: log}
}

// Setup uses a 2D camera in pixels for the text.
func (*Game) Setup() runtime.Config {
	screen := math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 1920, Y: 1080})
	return runtime.Config{
		Camera: render.Camera{World: screen, Viewport: screen, Aspect: render.AspectExpand},
		Clear:  render.RGBA8(4, 9, 18, 255),
		InputBindings: []input.Binding{
			{Source: input.Keyboard(input.KeyArrowUp), Action: input.ActionConfirm, Scale: 1},
			{Source: input.Keyboard(input.KeyArrowDown), Action: input.ActionCancel, Scale: 1},
		},
		SimulationHz:         60,
		DisableDefaultSplash: true,
	}
}

// Init has nothing to create: the objects are only drawn.
func (*Game) Init(*runtime.UpdateContext) {}

// Update changes the number of objects.
func (g *Game) Update(ctx *runtime.UpdateContext, _ float64) {
	if ctx.Input.JustPressed(input.ActionConfirm) {
		g.count = min(g.count*countStep, maxCount)
	}
	if ctx.Input.JustPressed(input.ActionCancel) {
		g.count = max(g.count/countStep, minCount)
	}
}

// Observe receives one periodic report of the host.
func (g *Game) Observe(stats Stats) {
	g.stats = stats
	g.log.Info("meshbench", "objects", g.count, "stats", g.statsText())
}

// Render emits one command for each object.
func (g *Game) Render(ctx *runtime.RenderContext) []render.Command {
	side := int(math.Ceil(math.Cbrt(float64(g.count))))
	extent := float64(side) * spacing
	ctx.SetCamera3D(render.Camera3D{
		Eye: math3d.Vec3{X: extent, Y: -1.6 * extent, Z: 0.9 * extent}, FOV: cameraFOV, Near: cameraNear,
	})

	commands := make([]render.Command, 0, g.count+2)
	center := float64(side-1) / 2
	spin := math3d.AxisAngle(math3d.Vec3{X: 1, Z: 1}, ctx.Time*spinSpeed)
	for i := range g.count {
		x, y, z := i%side, i/side%side, i/(side*side)
		mesh := render.MeshBox
		if i%2 == 1 {
			mesh = render.MeshSphere
		}
		commands = append(commands, render.DrawMesh{
			LayerValue: objectLayer,
			Mesh:       mesh,
			Position: math3d.Vec3{
				X: float64(x) - center, Y: float64(y) - center, Z: float64(z) - center,
			}.Mul(spacing),
			Rotation: spin,
			Scale:    math3d.Vec3{X: objectSize, Y: objectSize, Z: objectSize},
			Color:    render.RGBA(float64(x+1)/float64(side), float64(y+1)/float64(side), float64(z+1)/float64(side), 1),
		})
	}

	corner := ctx.Camera().Resolve().World.Min.Add(math2d.Vec2{X: hudMargin, Y: hudMargin + hudLine})
	for i, text := range []string{
		fmt.Sprintf("%d objects    UP: x%d    DOWN: /%d", g.count, countStep, countStep),
		g.statsText(),
	} {
		commands = append(commands, render.DrawText{
			BaseCommand: render.BaseCommand{LayerValue: hudLayer},
			Position:    corner.Add(math2d.Vec2{Y: float64(i) * hudLine}),
			Text:        text,
			Color:       render.RGBA8(235, 238, 245, 255),
			Size:        hudTextSize,
		})
	}
	return commands
}

func (g *Game) statsText() string {
	s := g.stats
	gpu := "unavailable"
	if s.HasGPU {
		gpu = fmt.Sprintf("%.2f ms", milliseconds(s.GPURender))
	}
	return fmt.Sprintf("FPS %.0f  frame %.2f ms  P99 %.2f ms  CPU render %.2f ms (pack %.2f, upload %.2f, encode %.2f)  GPU %s",
		s.FPS, milliseconds(s.FrameTime), milliseconds(s.P99), milliseconds(s.CPURender),
		milliseconds(s.Pack), milliseconds(s.Upload), milliseconds(s.Encode), gpu)
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
