// Package mesh3d prepares the 3D objects of a frame for the GPU: the shapes,
// one record per object, and the camera and light values. It has no GPU
// dependency, so every platform can test it.
package mesh3d

import (
	"encoding/binary"
	"math"

	"github.com/dhannyell/arasy/math3d"
	"github.com/dhannyell/arasy/render"
)

// VertexStride is the byte size of one vertex: position, then normal.
const VertexStride = 6 * 4

const (
	sphereRings    = 16 // from pole to pole
	sphereSegments = 32 // around the vertical axis
)

// Shape is the index range of one mesh in the buffers of a Library.
type Shape struct {
	FirstIndex, IndexCount uint32
}

// Library holds the built-in meshes in one vertex and one index buffer.
type Library struct {
	// Vertices has VertexStride bytes per vertex.
	Vertices []byte
	// Indices has uint16 values that count counterclockwise triangles.
	Indices []byte

	shapes      map[render.MeshID]Shape
	vertexCount int
}

// NewLibrary builds the engine's meshes.
func NewLibrary() *Library {
	l := &Library{shapes: map[render.MeshID]Shape{}}
	l.add(render.MeshBox, l.box)
	l.add(render.MeshSphere, l.sphere)
	return l
}

// Shape returns the index range of mesh. It reports false for an unknown one.
func (l *Library) Shape(mesh render.MeshID) (Shape, bool) {
	shape, ok := l.shapes[mesh]
	return shape, ok
}

func (l *Library) add(mesh render.MeshID, build func()) {
	first := len(l.Indices) / 2
	build()
	l.shapes[mesh] = Shape{FirstIndex: uint32(first), IndexCount: uint32(len(l.Indices)/2 - first)}
}

func (l *Library) box() {
	axes := [3]math3d.Vec3{{X: 1}, {Y: 1}, {Z: 1}}
	for i := range axes {
		for _, side := range [2]float64{-1, 1} {
			normal := axes[i].Mul(side)
			u := axes[(i+1)%3]
			v := normal.Cross(u) // u, v and normal keep the triangles counterclockwise
			base := l.vertexCount
			for _, corner := range [4][2]float64{{-0.5, -0.5}, {0.5, -0.5}, {0.5, 0.5}, {-0.5, 0.5}} {
				l.vertex(normal.Mul(0.5).Add(u.Mul(corner[0])).Add(v.Mul(corner[1])), normal)
			}
			l.triangle(base, base+1, base+2)
			l.triangle(base, base+2, base+3)
		}
	}
}

func (l *Library) sphere() {
	base := l.vertexCount
	for ring := range sphereRings + 1 {
		polar := math.Pi * float64(ring) / sphereRings
		for segment := range sphereSegments + 1 {
			around := 2 * math.Pi * float64(segment) / sphereSegments
			normal := math3d.Vec3{
				X: math.Sin(polar) * math.Cos(around),
				Y: math.Sin(polar) * math.Sin(around),
				Z: math.Cos(polar),
			}
			l.vertex(normal.Mul(0.5), normal)
		}
	}
	const row = sphereSegments + 1
	for ring := range sphereRings {
		for segment := range sphereSegments {
			top := base + ring*row + segment
			bottom := top + row
			// The rows at the poles are single points, so one of the two
			// triangles has no area there.
			if ring > 0 {
				l.triangle(top, bottom, top+1)
			}
			if ring < sphereRings-1 {
				l.triangle(top+1, bottom, bottom+1)
			}
		}
	}
}

func (l *Library) vertex(position, normal math3d.Vec3) {
	for _, value := range [6]float64{position.X, position.Y, position.Z, normal.X, normal.Y, normal.Z} {
		l.Vertices = binary.LittleEndian.AppendUint32(l.Vertices, math.Float32bits(float32(value)))
	}
	l.vertexCount++
}

func (l *Library) triangle(a, b, c int) {
	for _, index := range [3]int{a, b, c} {
		l.Indices = binary.LittleEndian.AppendUint16(l.Indices, uint16(index))
	}
}
