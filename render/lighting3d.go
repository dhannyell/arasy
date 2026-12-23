package render

import "github.com/dhannyell/arasy/math3d"

// Lighting3D describes the light that DrawMesh objects receive in one frame.
// It is experimental.
type Lighting3D struct {
	// Ambient reaches every surface from all directions.
	Ambient Color
	// Directional lists the distant lights. The renderer uses the first four
	// and warns about the others.
	Directional []DirectionalLight
}

// DirectionalLight is a light so distant that its rays are parallel, such as
// the sun.
type DirectionalLight struct {
	// Direction is where the light goes. A light from above has a negative Z.
	// Its length does not matter. A zero direction turns the light off.
	Direction math3d.Vec3
	// Color is the color and the strength of the light.
	Color Color
}

// DefaultLighting3D returns the light of a frame that does not set one: a
// white light from above and a weak ambient.
func DefaultLighting3D() Lighting3D {
	return Lighting3D{
		Ambient: RGBA(0.45, 0.47, 0.52, 1),
		Directional: []DirectionalLight{
			{Direction: math3d.Vec3{X: -0.4, Y: 0.6, Z: -1}, Color: RGBA(0.95, 0.95, 0.92, 1)},
		},
	}
}
