package meshes

import (
	"math"

	"github.com/dhannyell/arasy/input"
	"github.com/dhannyell/arasy/math2d"
	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
	"github.com/dhannyell/arasy/runtime"
)

const (
	screenWidth  = 1280.0
	screenHeight = 720.0

	// The higher layer is in front. The 3D objects share one layer, so they
	// hide each other by distance.
	skyLayer    = 0
	objectLayer = 10
	labelLayer  = 20

	cameraFOV      = math.Pi / 4
	cameraNear     = 0.1
	cameraDistance = 11.0
	cameraHeight   = 5.0
	minZoom        = 0.5
	maxZoom        = 2.0

	idleTurnSpeed = 0.2 // radians per second
	turnSpeed     = 1.8
	zoomSpeed     = 1.0

	floorSize      = 9.0
	floorThickness = 0.3
	boxSize        = 1.6
	pillarHeight   = 2.8
	pillarWidth    = 0.6
	pillarDistance = 3.4
	pillarCount    = 6

	ballSize      = 0.9
	ballDistance  = 2.2
	ballHeight    = 1.4
	ballTurnSpeed = 1.1

	labelGap    = 0.4
	labelSize   = 24.0
	helpSize    = 18.0
	helpMargin  = 28.0
	moonRadius  = 60.0
	moonOffsetX = 220.0
	moonOffsetY = 150.0
)

var (
	skyColor    = render.RGBA8(18, 26, 46, 255)
	moonColor   = render.RGBA8(228, 226, 206, 255)
	floorColor  = render.RGBA8(92, 104, 122, 255)
	boxColor    = render.RGBA8(222, 84, 66, 255)
	pillarColor = render.RGBA8(84, 146, 214, 255)
	ballColor   = render.RGBA8(240, 188, 78, 255)
	labelColor  = render.RGBA8(255, 255, 255, 255)
	helpColor   = render.RGBA8(168, 178, 196, 255)

	up        = math3d.Vec3{Z: 1}
	lookingAt = math3d.Vec3{Z: 1}

	nightLight = render.Lighting3D{
		Ambient: render.RGBA(0.30, 0.34, 0.46, 1),
		Directional: []render.DirectionalLight{
			{Direction: math3d.Vec3{X: -0.5, Y: 0.8, Z: -1}, Color: render.RGBA(0.9, 0.88, 0.8, 1)},
			{Direction: math3d.Vec3{X: 1, Y: -0.4, Z: -0.3}, Color: render.RGBA(0.12, 0.18, 0.4, 1)},
		},
	}
)

// Game shows a small 3D scene under a camera that turns around it.
type Game struct {
	turn float64
	zoom float64
}

// NewGame creates the 3D demo.
func NewGame() (*Game, error) {
	return &Game{zoom: 1}, nil
}

// Setup defines a 2D camera in pixels and the controls.
func (g *Game) Setup() runtime.Config {
	screen := math2d.NewRect(math2d.Vec2{}, math2d.Vec2{X: screenWidth, Y: screenHeight})
	return runtime.Config{
		Camera: render.Camera{World: screen, Viewport: screen, Aspect: render.AspectExpand},
		Clear:  skyColor,
		InputBindings: []input.Binding{
			{Source: input.Keyboard(input.KeyA), Action: input.ActionMoveX, Scale: -1},
			{Source: input.Keyboard(input.KeyD), Action: input.ActionMoveX, Scale: 1},
			{Source: input.Keyboard(input.KeyArrowLeft), Action: input.ActionMoveX, Scale: -1},
			{Source: input.Keyboard(input.KeyArrowRight), Action: input.ActionMoveX, Scale: 1},
			{Source: input.Keyboard(input.KeyW), Action: input.ActionMoveY, Scale: -1},
			{Source: input.Keyboard(input.KeyS), Action: input.ActionMoveY, Scale: 1},
			{Source: input.Keyboard(input.KeyArrowUp), Action: input.ActionMoveY, Scale: -1},
			{Source: input.Keyboard(input.KeyArrowDown), Action: input.ActionMoveY, Scale: 1},
		},
		SimulationHz:         60,
		DisableDefaultSplash: true,
	}
}

// Init has nothing to create: the scene is only drawn.
func (*Game) Init(*runtime.UpdateContext) {}

// Update turns and zooms the camera.
func (g *Game) Update(ctx *runtime.UpdateContext, dt float64) {
	g.turn += ctx.Input.Value(input.ActionMoveX) * turnSpeed * dt
	g.zoom = math2d.Clamp(g.zoom+ctx.Input.Value(input.ActionMoveY)*zoomSpeed*dt, minZoom, maxZoom)
}

// Render draws the sky, the 3D objects and the text, from back to front.
func (g *Game) Render(ctx *runtime.RenderContext) []render.Command {
	camera := g.orbitCamera(ctx.Time)
	ctx.SetCamera3D(camera)
	ctx.SetLighting3D(nightLight)

	view := ctx.Camera().Resolve()
	commands := []render.Command{
		render.DrawCircle{
			BaseCommand: render.BaseCommand{LayerValue: skyLayer},
			Center:      math2d.Vec2{X: view.World.Max.X - moonOffsetX, Y: view.World.Min.Y + moonOffsetY},
			Radius:      moonRadius,
			Fill:        moonColor,
		},
		render.DrawText{
			BaseCommand: render.BaseCommand{LayerValue: labelLayer},
			Position:    math2d.Vec2{X: view.World.Center().X, Y: view.World.Max.Y - helpMargin},
			Text:        "A/D: turn    W/S: zoom",
			Color:       helpColor,
			Size:        helpSize,
			Align:       render.AlignCenter,
		},
	}
	commands = appendObjects(commands, ctx.Time)
	return appendBoxLabel(commands, ctx.Camera(), camera)
}

func (g *Game) orbitCamera(time float64) render.Camera3D {
	turn := math3d.AxisAngle(up, g.turn+time*idleTurnSpeed)
	fromTarget := math3d.Vec3{Y: -cameraDistance, Z: cameraHeight}.Mul(g.zoom)
	return render.Camera3D{
		Eye:    lookingAt.Add(turn.Rotate(fromTarget)),
		Target: lookingAt,
		FOV:    cameraFOV,
		Near:   cameraNear,
	}
}

func appendObjects(commands []render.Command, time float64) []render.Command {
	commands = append(commands,
		render.DrawMesh{
			LayerValue: objectLayer,
			Mesh:       render.MeshBox,
			Position:   math3d.Vec3{Z: -floorThickness / 2},
			Scale:      math3d.Vec3{X: floorSize, Y: floorSize, Z: floorThickness},
			Color:      floorColor,
		},
		render.DrawMesh{
			LayerValue: objectLayer,
			Mesh:       render.MeshBox,
			Position:   math3d.Vec3{Z: boxSize / 2},
			Scale:      math3d.Vec3{X: boxSize, Y: boxSize, Z: boxSize},
			Color:      boxColor,
		},
	)
	for i := range pillarCount {
		turn := math3d.AxisAngle(up, 2*math.Pi*float64(i)/pillarCount)
		commands = append(commands, render.DrawMesh{
			LayerValue: objectLayer,
			Mesh:       render.MeshBox,
			Position:   turn.Rotate(math3d.Vec3{X: pillarDistance, Z: pillarHeight / 2}),
			Rotation:   turn,
			Scale:      math3d.Vec3{X: pillarWidth, Y: pillarWidth, Z: pillarHeight},
			Color:      pillarColor,
		})
	}
	ballTurn := math3d.AxisAngle(up, time*ballTurnSpeed)
	return append(commands, render.DrawMesh{
		LayerValue: objectLayer,
		Mesh:       render.MeshSphere,
		Position:   ballTurn.Rotate(math3d.Vec3{X: ballDistance, Z: ballHeight}),
		Scale:      math3d.Vec3{X: ballSize, Y: ballSize, Z: ballSize},
		Color:      ballColor,
	})
}

// appendBoxLabel keeps a 2D text above the box. The text is in front of every
// 3D object, because its layer is higher.
func appendBoxLabel(commands []render.Command, camera2D render.Camera, camera3D render.Camera3D) []render.Command {
	aboveBox := math3d.Vec3{Z: boxSize + labelGap}
	screen, _, visible := camera3D.ProjectPoint(aboveBox, camera2D.Resolve().Viewport)
	if !visible {
		return commands
	}
	return append(commands, render.DrawText{
		BaseCommand: render.BaseCommand{LayerValue: labelLayer},
		// ProjectPoint gives screen pixels, and 2D commands use the units of
		// the 2D camera.
		Position: camera2D.ScreenToWorld(screen),
		Text:     "Box",
		Color:    labelColor,
		Size:     labelSize,
		Align:    render.AlignCenter,
	})
}
