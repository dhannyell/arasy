package mesh3d

import (
	"math"
	"slices"
	"unsafe"

	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
)

// instance is one object as the shader reads it. Every field is a little-endian
// 4-byte value on all supported platforms, so its memory is the upload.
type instance struct {
	// rows is the 3x4 matrix from mesh space to the world, relative to the eye.
	rows  [3][4]float32
	color [4]uint8
}

// InstanceStride is the byte size of one object record.
const InstanceStride = int(unsafe.Sizeof(instance{}))

// Draw is one instanced draw call: every object of a layer with the same mesh.
type Draw struct {
	Shape                        Shape
	FirstInstance, InstanceCount uint32
}

// Instances packs the objects of one frame. Its zero value is ready to use.
type Instances struct {
	records []instance
	meshes  []meshCount
	slots   []int
}

type meshCount struct {
	mesh        render.MeshID
	shape       Shape
	count, next int
}

// skipped marks an object that has no slot because its mesh is unknown.
const skipped = -1

// Reset starts a new frame and keeps the memory of the previous one.
func (n *Instances) Reset() { n.records = n.records[:0] }

// Bytes returns the records of all objects added since Reset.
func (n *Instances) Bytes() []byte {
	if len(n.records) == 0 {
		return nil
	}
	return unsafe.Slice((*byte)(unsafe.Pointer(unsafe.SliceData(n.records))), len(n.records)*InstanceStride)
}

// Add packs the objects of one layer as seen from eye and appends one Draw to
// draws for each different mesh. Objects with a mesh that is not in library
// are skipped, and the first of these meshes is returned with ok false.
func (n *Instances) Add(draws []Draw, objects []render.DrawMesh, library *Library, eye math3d.Vec3) (_ []Draw, unknown render.MeshID, ok bool) {
	n.meshes = n.meshes[:0]
	n.slots = slices.Grow(n.slots[:0], len(objects))[:len(objects)]
	ok = true

	last := 0
	for i := range objects {
		mesh := objects[i].Mesh
		// Neighbors often share the mesh, so the previous one is tried first.
		if last >= len(n.meshes) || n.meshes[last].mesh != mesh {
			last = slices.IndexFunc(n.meshes, func(m meshCount) bool { return m.mesh == mesh })
		}
		if last < 0 {
			last = 0
			shape, known := library.Shape(mesh)
			if !known {
				if ok {
					unknown, ok = mesh, false
				}
				n.slots[i] = skipped
				continue
			}
			last = len(n.meshes)
			n.meshes = append(n.meshes, meshCount{mesh: mesh, shape: shape})
		}
		n.meshes[last].count++
		n.slots[i] = last
	}

	next := len(n.records)
	for i := range n.meshes {
		group := &n.meshes[i]
		group.next = next
		draws = append(draws, Draw{Shape: group.shape, FirstInstance: uint32(next), InstanceCount: uint32(group.count)})
		next += group.count
	}
	n.records = slices.Grow(n.records, next-len(n.records))[:next]

	for i := range objects {
		if n.slots[i] == skipped {
			continue
		}
		group := &n.meshes[n.slots[i]]
		n.records[group.next] = pack(&objects[i], eye)
		group.next++
	}
	return draws, unknown, ok
}

func pack(object *render.DrawMesh, eye math3d.Vec3) instance {
	scale := object.Scale
	if scale == (math3d.Vec3{}) {
		scale = math3d.Vec3{X: 1, Y: 1, Z: 1}
	}
	// A negative scale would turn the triangles inside out. The built-in
	// meshes are symmetric, so the mirrored shape is the same shape.
	x := object.Rotation.Rotate(math3d.Vec3{X: math.Abs(scale.X)})
	y := object.Rotation.Rotate(math3d.Vec3{Y: math.Abs(scale.Y)})
	z := object.Rotation.Rotate(math3d.Vec3{Z: math.Abs(scale.Z)})
	// The subtraction happens in float64: far from the origin, float32 would
	// make the objects shake.
	offset := object.Position.Sub(eye)

	color := object.Color
	if color == (render.Color{}) {
		color = render.Color{R: 1, G: 1, B: 1}
	}
	return instance{
		rows: [3][4]float32{
			{float32(x.X), float32(y.X), float32(z.X), float32(offset.X)},
			{float32(x.Y), float32(y.Y), float32(z.Y), float32(offset.Y)},
			{float32(x.Z), float32(y.Z), float32(z.Z), float32(offset.Z)},
		},
		color: [4]uint8{unorm8(color.R), unorm8(color.G), unorm8(color.B), 255},
	}
}

func unorm8(value float64) uint8 {
	return uint8(math.Round(255 * min(max(value, 0), 1)))
}
