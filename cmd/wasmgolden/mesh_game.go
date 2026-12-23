package wasmgolden

import (
	"math"

	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
	"github.com/dhannyell/arasy/runtime"
)

// meshGame is the 3D fixture. It shows depth between crossing objects, the
// normals of stretched objects, and 2D commands behind, between and in front
// of the objects.
type meshGame struct {
	post bool
}

// NewMeshGolden builds the 3D fixture. With post, a post-effect chain changes
// every layer below the last mesh.
func NewMeshGolden(post bool) (runtime.Game, error) {
	return &meshGame{post: post}, nil
}

func (*meshGame) Setup() runtime.Config {
	return runtime.Config{
		SimulationHz: 60,
		Camera: render.Camera{
			World:    math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 320, Y: 240}),
			Viewport: math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: 320, Y: 240}),
			Aspect:   render.AspectStretch,
		},
		DisableDefaultSplash: true,
		Clear:                render.RGBA8(14, 18, 27, 255),
	}
}

func (*meshGame) Init(*runtime.UpdateContext) {}

func (*meshGame) Update(ctx *runtime.UpdateContext, _ float64) { ctx.HoldSimulation() }

func (g *meshGame) Render(ctx *runtime.RenderContext) []render.Command {
	ctx.SetCamera3D(render.Camera3D{
		Eye:    math3d.Vec3{X: 3, Y: -7, Z: 4.5},
		Target: math3d.Vec3{Z: 0.6},
		FOV:    math.Pi / 4,
		Near:   0.1,
	})
	const objects = 10
	up := math3d.Vec3{Z: 1}
	bar := func(layer int, x, y, w, h float64, color render.Color) render.DrawRect {
		return render.DrawRect{
			BaseCommand: render.BaseCommand{LayerValue: layer},
			Rect:        math2d.NewRect(math2d.Vec2{X: x, Y: y}, math2d.Vec2{X: w, Y: h}),
			Fill:        color,
		}
	}
	commands := []render.Command{
		bar(0, 0, 0, 320, 110, render.RGBA8(52, 84, 130, 255)),
		// The next commands share one layer: the first bar stays behind all of
		// its meshes, and the second one covers them.
		bar(objects, 0, 60, 320, 12, render.RGBA8(240, 200, 90, 255)),
		render.DrawMesh{
			LayerValue: objects, Mesh: render.MeshBox, Position: math3d.Vec3{Z: -0.1},
			Scale: math3d.Vec3{X: 6, Y: 6, Z: 0.2}, Color: render.RGBA8(120, 130, 140, 255),
		},
		render.DrawMesh{
			LayerValue: objects, Mesh: render.MeshBox, Position: math3d.Vec3{X: -1, Z: 0.75},
			Rotation: math3d.AxisAngle(up, 0.5), Scale: math3d.Vec3{X: 2.6, Y: 0.5, Z: 1.5},
			Color: render.RGBA8(220, 70, 60, 255),
		},
		bar(objects, 150, 20, 14, 200, render.RGBA8(70, 200, 160, 255)),
		render.DrawMesh{
			LayerValue: objects, Mesh: render.MeshBox, Position: math3d.Vec3{X: -1, Z: 0.75},
			Rotation: math3d.AxisAngle(up, -0.9), Scale: math3d.Vec3{X: 2.6, Y: 0.5, Z: 1.2},
			Color: render.RGBA8(70, 120, 220, 255),
		},
		render.DrawMesh{
			LayerValue: objects, Mesh: render.MeshSphere, Position: math3d.Vec3{X: 1.6, Y: -0.4, Z: 0.7},
			Scale: math3d.Vec3{X: 1.4, Y: 1.4, Z: 1.4},
		},
		render.DrawMesh{
			LayerValue: objects, Mesh: render.MeshSphere, Position: math3d.Vec3{X: 1.4, Y: 1.8, Z: 1.2},
			Rotation: math3d.AxisAngle(math3d.Vec3{X: 1}, 0.6), Scale: math3d.Vec3{X: 0.6, Y: 0.6, Z: 2.6},
			Color: render.RGBA8(230, 160, 60, 255),
		},
		bar(20, 200, 190, 100, 30, render.RGBA8(30, 34, 48, 255)),
		render.DrawMesh{
			LayerValue: 30, Mesh: render.MeshBox, Position: math3d.Vec3{X: 1.6, Y: -2.2, Z: 0.4},
			Rotation: math3d.AxisAngle(up, 0.3), Scale: math3d.Vec3{X: 0.7, Y: 0.7, Z: 0.7},
			Color: render.RGBA8(190, 110, 220, 255),
		},
	}
	if g.post {
		commands = append(commands, render.PostChain{
			BaseCommand: render.BaseCommand{LayerValue: 99},
			Effects:     []render.PostEffect{render.ColorGrade{Saturation: -1}},
			BelowLayer:  30,
		})
	}
	return commands
}
