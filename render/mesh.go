package render

import "github.com/dhannyell/arasy/math3d"

// MeshID names a 3D shape that the renderer keeps on the GPU. The zero value
// names no mesh.
type MeshID uint32

const (
	// MeshBox is a cube with edges of 1 unit, centered on its position.
	MeshBox MeshID = iota + 1
	// MeshSphere is a sphere with a diameter of 1 unit, centered on its
	// position.
	MeshSphere
)

// DrawMesh draws one opaque 3D object. It is experimental.
//
// The object appears through the camera set by RenderContext.SetCamera3D and
// is lit by RenderContext.SetLighting3D.
//
// Meshes in the same layer hide each other by distance. The renderer draws
// them together, at the place of the first one in the command list. Between
// layers, the higher layer is always in front. Give the 3D objects a layer of
// their own when the frame also has 2D commands.
//
// Meshes appear only in the main command list. AddPass, AddTargetPass and the
// raster renderer skip them with a warning.
type DrawMesh struct {
	// LayerValue is the painter layer of the object.
	LayerValue int
	// Mesh is the shape to draw.
	Mesh MeshID
	// Position is the center of the object in the 3D world.
	Position math3d.Vec3
	// Rotation turns the object around its center. Zero means no rotation.
	Rotation math3d.Quat
	// Scale multiplies the size along each axis of the mesh, before the
	// rotation. Zero means the original size.
	Scale math3d.Vec3
	// Color is the color of the surface under white light. Zero means white.
	// The alpha is ignored.
	Color Color
}

// Layer returns the painter layer of the object.
func (c DrawMesh) Layer() int { return c.LayerValue }
